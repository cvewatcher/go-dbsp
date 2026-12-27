package dbsp

import (
	"cmp"
	"fmt"
	"hash/maphash"
	"iter"
	"math"
	"math/bits"
	"slices"
	"sort"
)

// trace is the memory of an operator: records with their weights by iteration,
// found by key. Past steps are summed: the next one only compares with what holds
// now. The iteration has to stay, since a record that loses its derivation of
// iteration 2 may have another one at iteration 5.
//
// As in the arrangements of Differential Dataflow (McSherry et al., Shared
// Arrangements, PVLDB, 2020), entries are sorted and each field has its column.
// Theirs never change, for others to read them at past times. Here nobody does,
// so that pages are small and change in place.
//
// Records have no order of their own, thus entries follow a hash: first of the
// key, then of the record. Different records may have the same: whoever looks for
// one compares it.
//
// It notes what a step adds, so that a step that fails can be undone.
type trace[K, T comparable] struct {
	key     func(T) K
	hash    func(K, T) uint64 // the high half depends on the key only
	pages   []*page[T]
	entries int
	added   []addition[T]
}

type addition[T comparable] struct {
	record    T
	iteration int32
	weight    int64
}

// moment is the weight that a record has at an iteration. It is never 0.
type moment struct {
	iteration int32
	weight    int64
}

// lastIteration is the last one that a loop may reach.
const lastIteration = math.MaxInt32

// place orders the entries.
type place struct {
	hash      uint64
	iteration int32
}

func (a place) before(b place) bool {
	return a.hash < b.hash || a.hash == b.hash && a.iteration < b.iteration
}

func newTrace[K, T comparable](n *node, key func(T) K) *trace[K, T] {
	seed := n.circuit.seed
	t := &trace[K, T]{
		key: key,
		hash: func(k K, r T) uint64 {
			return hashOf(seed, k)&^math.MaxUint32 | hashOf(seed, r)&math.MaxUint32
		},
	}
	n.traces = append(n.traces, t)
	return t
}

func hashOf[T comparable](seed maphash.Seed, v T) uint64 {
	return maphash.Comparable(seed, v)
}

func itself[T comparable](r T) T {
	return r
}

// position is that of an entry, or the end of a page.
type position struct {
	page, entry int
}

// pageOf returns the last page that starts before p, or the first one.
func (t *trace[K, T]) pageOf(p place) int {
	low, up := 0, len(t.pages)
	for up-low > 1 {
		if middle := (low + up) / 2; t.pages[middle].from.before(p) {
			low = middle
		} else {
			up = middle
		}
	}
	return low
}

// seek returns the position of the first entry that is not before p.
func (t *trace[K, T]) seek(p place) position {
	if len(t.pages) == 0 {
		return position{}
	}
	n := t.pageOf(p)
	return position{n, t.seekIn(t.pages[n], 0, p)}
}

// seekIn is seek in a page, from an entry that is known not to be after p.
func (t *trace[K, T]) seekIn(page *page[T], from int, p place) int {
	high := uint32(p.hash >> 32) // #nosec G115 -- the half that is left
	first := page.search(from, high)
	if first == len(page.high) || page.high[first] != high {
		return first
	}
	last := len(page.high)
	if high < math.MaxUint32 {
		last = page.search(first, high+1)
	}
	return first + sort.Search(last-first, func(i int) bool {
		r := page.records[first+i]
		return !place{t.hash(t.key(r), r), page.at(first + i).iteration}.before(p)
	})
}

// entry returns the page and the index of a position, which it moves to the next
// page when it is at an end.
func (t *trace[K, T]) entry(p *position) (*page[T], int) {
	for p.page < len(t.pages) {
		if page := t.pages[p.page]; p.entry < len(page.records) {
			return page, p.entry
		}
		*p = position{page: p.page + 1}
	}
	return nil, 0
}

// group gives the entries of a key. The trace must not change meanwhile.
func (t *trace[K, T]) group(k K) iter.Seq2[T, moment] {
	return func(yield func(T, moment) bool) {
		if t.entries == 0 {
			return
		}
		var none T
		from := t.hash(k, none) &^ math.MaxUint32
		high := uint32(from >> 32) // #nosec G115 -- the half that is left
		p := t.seek(place{hash: from})
		for page, i := t.entry(&p); page != nil && page.high[i] == high; page, i = t.entry(&p) {
			if r := page.records[i]; t.key(r) == k && !yield(r, page.at(i)) {
				return
			}
			p.entry++
		}
	}
}

// history sums the weights of r after an iteration and up to another. It also
// tells the next iteration at which r has a weight, or -1.
func (t *trace[K, T]) history(r T, after, upTo int32) (sum int64, next int32, err error) {
	h := t.hash(t.key(r), r)
	p := t.seek(place{h, after + 1})
	for page, i := t.entry(&p); page != nil && page.high[i] == uint32(h>>32); page, i = t.entry(&p) { // #nosec G115 -- the half that is left
		p.entry++
		if other := page.records[i]; other != r {
			if t.hash(t.key(other), other) != h {
				break
			}
			continue
		}
		m := page.at(i)
		if m.iteration > upTo {
			return sum, m.iteration, nil
		}
		if sum, err = add(sum, m.weight); err != nil {
			return 0, 0, err
		}
	}
	return sum, -1, nil
}

func (t *trace[K, T]) has(r T) bool {
	for other := range t.group(t.key(r)) {
		if other == r {
			return true
		}
	}
	return false
}

func (t *trace[K, T]) all() iter.Seq2[T, moment] {
	return func(yield func(T, moment) bool) {
		for _, page := range t.pages {
			for i, r := range page.records {
				if !yield(r, page.at(i)) {
					return
				}
			}
		}
	}
}

// add adds w to the weight that r has at iteration i, and returns the sum.
func (t *trace[K, T]) add(r T, i int, w int64) (int64, error) {
	was := t.change(r, int32(i), w)                        // #nosec G115 -- up to lastIteration
	t.added = append(t.added, addition[T]{r, int32(i), w}) // #nosec G115 -- the same
	return add(was, w)                                     // the step that gets an error ends, and takes this back
}

// change also returns the weight that was there. It wraps on overflow: see add.
func (t *trace[K, T]) change(r T, i int32, w int64) (was int64) {
	at := place{t.hash(t.key(r), r), i}
	first := t.seek(at)
	p := first
	for page, n := t.entry(&p); page != nil; page, n = t.entry(&p) {
		m, other := page.at(n), page.records[n]
		if other == r && m.iteration == i {
			if m.weight+w == 0 {
				t.remove(p)
			} else {
				page.setWeight(n, m.weight+w)
			}
			return m.weight
		}
		if m.iteration != i || t.hash(t.key(other), other) != at.hash {
			break
		}
		p.entry++
	}
	t.insert(first, at, r, w)
	return 0
}

func (t *trace[K, T]) insert(p position, at place, r T, w int64) {
	if len(t.pages) == 0 {
		t.pages = append(t.pages, &page[T]{})
	}
	t.pages[p.page].insert(p.entry, uint32(at.hash>>32), r, moment{at.iteration, w}) // #nosec G115 -- the half that is left
	t.entries++
	t.tidy(p.page, largestPage/2)
}

func (t *trace[K, T]) remove(p position) {
	t.pages[p.page].remove(p.entry)
	t.entries--
	t.tidy(p.page, largestPage/2)
}

// tidy cuts a page that is full in pages of about a size, drops it when it is
// empty, and joins it to the next one when both are small.
func (t *trace[K, T]) tidy(n, size int) {
	page := t.pages[n]
	switch entries := len(page.records); {
	case entries >= largestPage:
		parts := page.cut((entries + size - 1) / size)
		for _, part := range parts[1:] {
			first := part.records[0]
			part.from = place{t.hash(t.key(first), first), part.at(0).iteration}
		}
		t.pages = slices.Replace(t.pages, n, n+1, parts...)

	case entries == 0:
		t.pages = slices.Delete(t.pages, n, n+1)

	case n+1 < len(t.pages):
		if next := t.pages[n+1]; entries+len(next.records) <= largestPage/4 {
			page.join(next)
			t.pages = slices.Delete(t.pages, n+1, n+2)
		}
	}
}

// few is the number of changes under which sorting them is not worth it: the pages
// that they need often are in the caches already.
const few = 256

// placed is a change with its hash.
type placed[T comparable] struct {
	hash   uint64
	record T
	weight int64
	sum    int64 // what the record weighs after it
}

// addAll adds the changes of an iteration. If asked to, it tells what each record
// then weighs, once the change is in the trace.
//
// Changes come in any order, and most need a page that is not in the caches of the
// processor. Once they are sorted, those of a page come together, and its entries
// move once for all of them.
func (t *trace[K, T]) addAll(changes ZSet[T], i int, tell func(r T, w, sum int64) error) error {
	if len(changes) < few {
		for r, w := range changes {
			if err := t.addOne(r, i, w, tell); err != nil {
				return err
			}
		}
		return nil
	}
	list := t.sorted(changes)
	t.added = slices.Grow(t.added, len(list))
	if len(t.pages) == 0 {
		t.pages = append(t.pages, &page[T]{})
	}
	now := int32(i) // #nosec G115 -- up to lastIteration
	for len(list) > 0 {
		n, here := t.pageOf(place{list[0].hash, now}), len(list)
		if n+1 < len(t.pages) {
			next := t.pages[n+1].from
			here = sort.Search(here, func(j int) bool { return !place{list[j].hash, now}.before(next) })
		}
		var err error
		if here < 2 { // none when the entry may be in the next page
			here = 1
			err = t.addOne(list[0].record, i, list[0].weight, tell)
		} else {
			err = t.fill(n, list[:here], now, tell)
		}
		if err != nil {
			return err
		}
		list = list[here:]
	}
	return nil
}

// sorted gives changes in the order of their hashes. These are spread evenly: the
// first bits put each change close to its place, and little is left to sort.
func (t *trace[K, T]) sorted(changes ZSet[T]) []placed[T] {
	list := make([]placed[T], 0, len(changes))
	shift := 64 - max(1, bits.Len(uint(len(changes)))-2) // for 2 to 4 changes by bucket
	starts := make([]int, 1<<(64-shift)+1)
	for r, w := range changes {
		x := placed[T]{hash: t.hash(t.key(r), r), record: r, weight: w}
		list = append(list, x)
		starts[x.hash>>shift+1]++
	}
	for i := range len(starts) - 1 {
		starts[i+1] += starts[i]
	}
	out, next := make([]placed[T], len(list)), slices.Clone(starts)
	for _, x := range list {
		bucket := x.hash >> shift
		out[next[bucket]] = x
		next[bucket]++
	}
	for i := range len(starts) - 1 {
		slices.SortFunc(out[starts[i]:starts[i+1]], func(a, b placed[T]) int { return cmp.Compare(a.hash, b.hash) })
	}
	return out
}

func (t *trace[K, T]) addOne(r T, i int, w int64, tell func(r T, w, sum int64) error) error {
	sum, err := t.add(r, i, w)
	if err != nil || tell == nil {
		return err
	}
	return tell(r, w, sum)
}

// fill adds sorted changes that all have their place in a page. After an error, it
// has added those that it has noted. Whoever is told looks at the page again, and
// finds it in the caches.
func (t *trace[K, T]) fill(n int, list []placed[T], now int32, tell func(r T, w, sum int64) error) (err error) {
	page := t.pages[n]
	fresh := make([]placed[T], 0, len(list))
	where := make([]int, 0, len(list)) // each goes, before the others are there
	from := 0
	for j := 0; j < len(list) && err == nil; j++ {
		x := list[j]
		var was int64
		from = t.seekIn(page, from, place{x.hash, now})
		if at := t.find(page, from, x, now); at >= 0 {
			was = page.at(at).weight
			if was+x.weight == 0 {
				page.remove(at)
				t.entries--
			} else {
				page.setWeight(at, was+x.weight)
			}
		} else {
			fresh = append(fresh, x)
			where = append(where, from)
		}
		t.added = append(t.added, addition[T]{x.record, now, x.weight})
		list[j].sum, err = add(was, x.weight)
	}
	page.insertAll(where, fresh, now)
	t.entries += len(fresh)
	t.tidy(n, largestPage*3/4)
	if tell == nil {
		return err
	}
	for j := 0; j < len(list) && err == nil; j++ {
		err = tell(list[j].record, list[j].weight, list[j].sum)
	}
	return err
}

// find returns the entry of a record among those of its place, or -1.
func (t *trace[K, T]) find(page *page[T], from int, x placed[T], now int32) int {
	for at := from; at < len(page.records) && page.high[at] == uint32(x.hash>>32); at++ { // #nosec G115 -- the half that is left
		if r := page.records[at]; page.at(at).iteration != now {
			break
		} else if r == x.record {
			return at
		} else if t.hash(t.key(r), r) != x.hash {
			break
		}
	}
	return -1
}

// memory is what a circuit asks of a trace, whatever its records are.
type memory interface {
	commit()
	undo()
	size() int
	save(func(record any, iteration int, weight int64) error) error
	load(record any, iteration int, weight int64) error
	empty() (restore func())
}

func (t *trace[K, T]) size() int { return t.entries }

// commit keeps the space of the additions for the next step, unless this one had
// little use for it: a large first step must not hold memory for ever.
func (t *trace[K, T]) commit() {
	clear(t.added)
	if cap(t.added) > 4*len(t.added)+64 {
		t.added = nil
	}
	t.added = t.added[:0]
}

// undo adds the opposites. A sum may overflow on the way, and comes back all the
// same, since weights that wrap are still a group.
func (t *trace[K, T]) undo() {
	for _, a := range t.added {
		t.change(a.record, a.iteration, -a.weight)
	}
	t.added = nil
}

func (t *trace[K, T]) save(each func(any, int, int64) error) error {
	for r, m := range t.all() {
		if err := each(r, int(m.iteration), m.weight); err != nil {
			return err
		}
	}
	return nil
}

func (t *trace[K, T]) load(record any, i int, w int64) error {
	r, ok := record.(T)
	if !ok {
		return fmt.Errorf("%w: record of type %T instead of %s", ErrState, record, typeName[T]())
	}
	if err := valid(r); err != nil {
		return err
	}
	if err := valid(t.key(r)); err != nil {
		return err
	}
	if i > lastIteration {
		return fmt.Errorf("%w: iteration %d", ErrState, i)
	}
	if w == 0 || w == math.MinInt64 {
		return fmt.Errorf("%w: weight %d", ErrState, w)
	}
	if was := t.change(r, int32(i), w); was != 0 { // #nosec G115 -- checked above
		return fmt.Errorf("%w: a record comes twice at iteration %d", ErrState, i)
	}
	return nil
}

func (t *trace[K, T]) empty() func() {
	pages, entries := t.pages, t.entries
	t.pages, t.entries = nil, 0
	return func() { t.pages, t.entries = pages, entries }
}
