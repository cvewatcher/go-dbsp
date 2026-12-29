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
	circuit *Circuit
	key     func(T) K
	hash    func(T) uint64         // of a record, as everywhere in the circuit
	high    func(K, uint64) uint64 // whose high half comes first in the order: see newTrace
	pages   []*page[T]
	entries int
	added   []addition[T]
	lists   [][]addition[T]   // the same, when many come at once
	latest  []addition[T]     // the last of them
	loading map[int]*batch[T] // by iteration: see load
	room    work[T]
	few     batch[T] // changes that are summed
}

// addition is a change with its place in a trace.
type addition[T comparable] struct {
	hash      uint64
	record    T
	weight    int64
	iteration int32
}

func (x addition[T]) place() place { return place{x.hash, x.iteration} }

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

// newTrace places entries by the high half of the hash of the key, for the records of a
// key to follow each other, then by the low half of the hash of the record.
func newTrace[K, T comparable](n *node, key func(T) K) *trace[K, T] {
	seed := n.circuit.seed
	t := &trace[K, T]{
		circuit: n.circuit,
		key:     key,
		hash:    func(r T) uint64 { return hashOf(seed, r) },
		high:    func(k K, _ uint64) uint64 { return hashOf(seed, k) },
	}
	n.traces = append(n.traces, t)
	return t
}

// newSet is newTrace for records that are their own key, whose hash is known.
func newSet[T comparable](n *node) *trace[T, T] {
	t := newTrace(n, itself[T])
	t.high = func(_ T, h uint64) uint64 { return h }
	return t
}

// place gives the hash by which the trace has r, from the hash of r.
func (t *trace[K, T]) place(h uint64, r T) uint64 {
	return t.high(t.key(r), h)&^math.MaxUint32 | h&math.MaxUint32
}

// placed tells whether an entry, which has the high half of h, has its low half too.
func (t *trace[K, T]) placed(r T, h uint64) bool {
	return uint32(t.hash(r)) == uint32(h) // #nosec G115 -- halves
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
	if p == (place{hash: p.hash &^ math.MaxUint32}) {
		return first // where a key starts
	}
	last := len(page.high)
	if high < math.MaxUint32 {
		last = page.search(first, high+1)
	}
	return first + sort.Search(last-first, func(i int) bool {
		r := page.records[first+i]
		return !place{p.hash&^math.MaxUint32 | t.hash(r)&math.MaxUint32, page.at(first + i).iteration}.before(p)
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
		from := t.high(k, 0) &^ math.MaxUint32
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
// tells the next iteration at which r has a weight, or -1. h is the hash of r.
func (t *trace[K, T]) history(h uint64, r T, after, upTo int32) (sum int64, next int32, err error) {
	h = t.place(h, r)
	p := t.seek(place{h, after + 1})
	for page, i := t.entry(&p); page != nil && page.high[i] == uint32(h>>32); page, i = t.entry(&p) { // #nosec G115 -- the half that is left
		p.entry++
		if other := page.records[i]; other != r {
			if !t.placed(other, h) {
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

// has tells whether r, of hash h, has a weight at an iteration.
func (t *trace[K, T]) has(h uint64, r T) bool {
	h = t.place(h, r)
	p := t.seek(place{hash: h})
	for page, i := t.entry(&p); page != nil && page.high[i] == uint32(h>>32); page, i = t.entry(&p) { // #nosec G115 -- the half that is left
		if other := page.records[i]; other == r {
			return true
		} else if !t.placed(other, h) {
			return false
		}
		p.entry++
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

// add adds w to the weight that r, of hash h, has at iteration i, and returns the sum.
func (t *trace[K, T]) add(h uint64, r T, i int, w int64) (int64, error) {
	x := addition[T]{t.place(h, r), r, w, int32(i)} // #nosec G115 -- up to lastIteration
	t.added = append(t.added, x)
	return add(t.change(x), w) // the step that gets an error ends, and takes this back
}

// change also returns the weight that was there. It wraps on overflow: see add.
func (t *trace[K, T]) change(x addition[T]) (was int64) {
	at, r, i, w := place{x.hash, x.iteration}, x.record, x.iteration, x.weight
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
		if m.iteration != i || page.high[n] != uint32(at.hash>>32) || !t.placed(other, at.hash) {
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
			part.from = place{t.place(t.hash(first), first), part.at(0).iteration}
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

// work is what fill needs for a page, and uses again for the next one.
type work[T comparable] struct {
	fresh []addition[T] // the records that the page does not have
	where []int         // each goes, before the others are there
	gone  []int         // the entries that leave
	sums  []int64       // what each record weighs after its change
}

// addAll adds the changes of an iteration. If asked to, it tells what each record
// then weighs, once the change is in the trace.
//
// Changes come in any order, and most need a page that is not in the caches of the
// processor. Once they are sorted, those of a page come together, and its entries
// move once for all of them.
func (t *trace[K, T]) addAll(changes *batch[T], i int, tell func(x addition[T], sum int64) error) error {
	now := int32(i) // #nosec G115 -- up to lastIteration
	if changes.len() < few && t.circuit.pieces(changes.len()) == 1 {
		changes, err := changes.summed(&t.few)
		if err != nil {
			return err
		}
		for x := range changes.all() {
			a := addition[T]{t.place(x.hash, x.record), x.record, x.value, now}
			t.added = append(t.added, a)
			if err := t.addOne(a, tell); err != nil {
				return err
			}
		}
		return nil
	}
	list := t.sorted(changes, now)
	if changes.list {
		var err error
		if list, err = summed(list); err != nil {
			return err
		}
	}
	t.latest = list
	if n := t.circuit.pieces(len(list)); n > 1 {
		return t.addPieces(list, n, tell)
	}
	return t.addSorted(list, tell)
}

// addSorted adds changes that are in the order of the entries.
func (t *trace[K, T]) addSorted(list []addition[T], tell func(x addition[T], sum int64) error) error {
	if len(t.pages) == 0 {
		t.pages = append(t.pages, &page[T]{})
	}
	all, last := list, len(t.lists)
	t.lists = append(t.lists, nil)
	for len(list) > 0 {
		n, here := t.pageOf(list[0].place()), min(len(list), largestPage)
		if n+1 < len(t.pages) {
			next := t.pages[n+1].from
			here = sort.Search(here, func(j int) bool { return !list[j].place().before(next) })
		}
		here = max(here, 1) // none when the entry may be in the next page
		t.lists[last] = all[:len(all)-len(list)+here]
		var err error
		if here == 1 {
			err = t.addOne(list[0], tell)
		} else {
			err = t.fill(n, list[:here], tell)
		}
		if err != nil {
			return err
		}
		list = list[here:]
	}
	return nil
}

// addPieces is addSorted by several goroutines: a range of pages is a trace by itself.
func (t *trace[K, T]) addPieces(list []addition[T], n int, tell func(x addition[T], sum int64) error) error {
	pieces, told := t.cut(list, n), tell != nil
	err := t.gather(pieces, func(p *piece[K, T]) error {
		if !told {
			return p.addSorted(p.list, nil)
		}
		p.sums = make([]int64, 0, len(p.list))
		return p.addSorted(p.list, func(_ addition[T], sum int64) error {
			p.sums = append(p.sums, sum)
			return nil
		})
	})
	if err != nil || !told {
		return err
	}
	for _, p := range pieces {
		for j, x := range p.list {
			if err := tell(x, p.sums[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

// piece is a range of the pages of a trace, with the changes that go there.
type piece[K, T comparable] struct {
	trace[K, T]
	list []addition[T]
	sums []int64
}

// cut returns the pages and the changes in at most n pieces. Entries of the same hash
// stay together.
func (t *trace[K, T]) cut(list []addition[T], n int) []*piece[K, T] {
	var pieces []*piece[K, T]
	pages, change := 0, 0 // that have their piece
	until := func(nextPage, next int) {
		p := &piece[K, T]{list: list[change:next]}
		p.trace = trace[K, T]{circuit: t.circuit, key: t.key, hash: t.hash, high: t.high}
		p.pages = slices.Clone(t.pages[pages:nextPage])
		for _, page := range p.pages {
			p.entries += len(page.records)
		}
		if len(p.pages) == 0 {
			p.pages = append(p.pages, &page[T]{from: place{hash: p.list[0].hash}})
		}
		pieces = append(pieces, p)
		pages, change = nextPage, next
	}
	for k := 1; k < n; k++ {
		at := list[k*len(list)/n].hash
		nextPage := 0
		if len(t.pages) > 0 {
			nextPage = t.pageOf(place{hash: at})
			for nextPage < len(t.pages) && !t.apart(nextPage) {
				nextPage++
			}
			if nextPage == len(t.pages) {
				break
			}
			at = t.pages[nextPage].from.hash
		}
		next := sort.Search(len(list), func(j int) bool { return list[j].hash >= at })
		if next > change && next < len(list) {
			until(nextPage, next)
		}
	}
	until(len(t.pages), len(list))
	return pieces
}

// apart tells whether no entry of a page has the hash of one of the page before.
func (t *trace[K, T]) apart(n int) bool {
	if n == 0 {
		return false
	}
	before := t.pages[n-1].records
	last := before[len(before)-1]
	return t.place(t.hash(last), last) < t.pages[n].from.hash
}

// gather works on pieces, then puts them back, even after an error or a panic: their
// pages have changed, and undo needs them all.
func (t *trace[K, T]) gather(pieces []*piece[K, T], work func(*piece[K, T]) error) error {
	defer func() {
		t.pages, t.entries = nil, 0
		for _, p := range pieces {
			for _, page := range p.pages {
				if len(page.records) > 0 {
					t.pages = append(t.pages, page)
				}
			}
			t.entries += p.entries
			t.lists = append(t.lists, p.lists...)
		}
		if len(t.pages) > 0 {
			t.pages[0].from = place{}
		}
	}()
	return t.circuit.share(len(pieces), func(k int) error { return work(pieces[k]) })
}

// sorted gives changes in the order of their hashes. These are spread evenly: the
// first bits put each change close to its place, and little is left to sort.
func (t *trace[K, T]) sorted(changes *batch[T], now int32) []addition[T] {
	size := changes.len()
	shift := 64 - max(1, bits.Len(uint(size))-2) // for 2 to 4 changes by bucket
	next := make([]int32, 1<<(64-shift)+1)
	hashes := make([]uint64, changes.size)
	parts := t.circuit.pieces(changes.size)
	_ = t.circuit.share(parts, func(k int) error {
		n := k * changes.size / parts
		for x := range changes.between(n, (k+1)*changes.size/parts) {
			hashes[n] = t.place(x.hash, x.record)
			n++
		}
		return nil
	})
	n := 0
	for x := range changes.table.all() {
		if x.value != 0 {
			next[hashes[n]>>shift+1]++
		}
		n++
	}
	for i := range len(next) - 1 {
		next[i+1] += next[i]
	}
	list := make([]addition[T], size)
	n = 0
	for x := range changes.table.all() {
		h := hashes[n]
		if n++; x.value == 0 {
			continue
		}
		list[next[h>>shift]] = addition[T]{h, x.record, x.value, now}
		next[h>>shift]++
	}
	// Each now tells where the bucket that follows starts
	ends := next[:len(next)-1]
	buckets := t.circuit.pieces(size)
	_ = t.circuit.share(buckets, func(k int) error {
		first := k * len(ends) / buckets
		from := int32(0)
		if first > 0 {
			from = ends[first-1]
		}
		for _, to := range ends[first : (k+1)*len(ends)/buckets] {
			if to-from > 1 {
				slices.SortFunc(list[from:to], func(a, b addition[T]) int { return cmp.Compare(a.hash, b.hash) })
			}
			from = to
		}
		return nil
	})
	return list
}

// summed puts together the changes of the same record, which are close: they have the
// same hash.
func summed[T comparable](list []addition[T]) (_ []addition[T], err error) {
	n := 0
next:
	for _, x := range list {
		for j := n - 1; j >= 0 && list[j].hash == x.hash; j-- {
			if list[j].record == x.record {
				if list[j].weight, err = add(list[j].weight, x.weight); err != nil {
					return nil, err
				}
				continue next
			}
		}
		list[n] = x
		n++
	}
	return slices.DeleteFunc(list[:n], func(x addition[T]) bool { return x.weight == 0 }), nil
}

func (t *trace[K, T]) addOne(x addition[T], tell func(x addition[T], sum int64) error) error {
	sum, err := add(t.change(x), x.weight)
	if err != nil || tell == nil {
		return err
	}
	return tell(x, sum)
}

// fill adds sorted changes that all have their place in a page. An error stops it once
// they all are there. Whoever is told looks at the page again, and finds it in the
// caches.
func (t *trace[K, T]) fill(n int, list []addition[T], tell func(x addition[T], sum int64) error) (err error) {
	page, size := t.pages[n], len(list)
	fresh := slices.Grow(t.room.fresh[:0], size)
	where := slices.Grow(t.room.where[:0], size)
	sums := slices.Grow(t.room.sums[:0], size)
	gone := t.room.gone[:0]
	from := 0
	for _, x := range list {
		var was int64
		from = t.seekIn(page, from, x.place())
		if at := t.find(page, from, x); at >= 0 {
			was = page.at(at).weight
			if was+x.weight == 0 {
				gone = append(gone, at)
			} else {
				page.setWeight(at, was+x.weight)
			}
		} else {
			fresh = append(fresh, x)
			where = append(where, from)
		}
		sum, wrong := add(was, x.weight)
		if err == nil {
			err = wrong
		}
		sums = append(sums, sum)
	}
	if len(gone) > 0 {
		slices.Sort(gone) // they are, unless two records have the same hash
		n := 0
		for j, at := range where {
			for n < len(gone) && gone[n] < at {
				n++
			}
			where[j] = at - n
		}
		page.removeAll(gone)
	}
	page.insertAll(where, fresh)
	t.entries += len(fresh) - len(gone)
	t.tidy(n, largestPage*3/4)
	t.room = work[T]{fresh, where, gone, sums}
	if tell == nil {
		return err
	}
	for j := 0; j < len(list) && err == nil; j++ {
		err = tell(list[j], sums[j])
	}
	return err
}

// find returns the entry of a record among those of its place, or -1.
func (t *trace[K, T]) find(page *page[T], from int, x addition[T]) int {
	for at := from; at < len(page.records) && page.high[at] == uint32(x.hash>>32); at++ { // #nosec G115 -- the half that is left
		if r := page.records[at]; page.at(at).iteration != x.iteration {
			break
		} else if r == x.record {
			return at
		} else if !t.placed(r, x.hash) {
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
	loaded() error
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
	t.added, t.lists, t.latest, t.room = t.added[:0], nil, nil, work[T]{}
	t.settle()
}

// settle forgets what was summed, and its space if there was a lot.
func (t *trace[K, T]) settle() {
	if t.few.size > unindexed {
		t.few = batch[T]{}
	} else {
		t.few.clear()
	}
}

// undo adds the opposites. A sum may overflow on the way, and comes back all the
// same, since weights that wrap are still a group.
func (t *trace[K, T]) undo() {
	for _, list := range append(t.lists, t.added) {
		for _, x := range list {
			x.weight = -x.weight
			t.change(x)
		}
	}
	t.added, t.lists, t.room = nil, nil, work[T]{}
	t.settle()
}

func (t *trace[K, T]) save(each func(any, int, int64) error) error {
	for r, m := range t.all() {
		if err := each(r, int(m.iteration), m.weight); err != nil {
			return err
		}
	}
	return nil
}

// load only checks an entry, and leaves it for loaded.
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
	if t.loading[i] == nil {
		if t.loading == nil {
			t.loading = map[int]*batch[T]{}
		}
		t.loading[i] = &batch[T]{}
	}
	t.loading[i].push(t.hash(r), r, w)
	return nil
}

// loaded puts the entries in their places. Many at once take less time than one by one,
// since they come in any order.
func (t *trace[K, T]) loaded() error {
	defer func() { t.loading = nil; t.commit() }()
	for i, entries := range t.loading {
		twice := fmt.Errorf("%w: a record comes twice at iteration %d", ErrState, i)
		err := t.addAll(entries, i, func(x addition[T], sum int64) error {
			if sum != x.weight {
				return twice
			}
			return nil
		})
		if err != nil {
			return err
		}
		for j, x := range t.latest {
			for k := j - 1; k >= 0 && t.latest[k].hash == x.hash; k-- {
				if t.latest[k].record == x.record {
					return twice
				}
			}
		}
		t.commit()
	}
	return nil
}

func (t *trace[K, T]) empty() func() {
	pages, entries := t.pages, t.entries
	t.pages, t.entries = nil, 0
	return func() { t.pages, t.entries, t.loading = pages, entries, nil }
}
