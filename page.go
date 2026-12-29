package dbsp

import "slices"

// largestPage is the number of entries at which a page is split. Adding an entry
// moves half of a page, and finding the page takes longer when they are small.
const largestPage = 512

// page holds entries of a trace that follow each other. Without pointers in the
// records there are none in its columns, and the garbage collector skips them.
//
// Most relations are sets, and most are outside of loops: a column that would only
// have the usual value is left out.
type page[T comparable] struct {
	from       place    // no entry is before
	high       []uint32 // high half of the hashes
	records    []T
	iterations []int32 // nil when all are 0
	weights    []int64 // nil when all are 1
}

func (p *page[T]) at(n int) moment {
	m := moment{0, 1}
	if p.iterations != nil {
		m.iteration = p.iterations[n]
	}
	if p.weights != nil {
		m.weight = p.weights[n]
	}
	return m
}

// search returns the first entry, after one that is before it, whose hash has a high half of at least h.
func (p *page[T]) search(from int, h uint32) int {
	low, up := from, len(p.high)
	for low < up {
		if middle := int(uint(low+up) >> 1); p.high[middle] < h { // #nosec G115 -- as sort.Search does
			low = middle + 1
		} else {
			up = middle
		}
	}
	return low
}

func (p *page[T]) setWeight(n int, w int64) {
	if p.weights == nil {
		if w == 1 {
			return
		}
		p.weights = slices.Repeat([]int64{1}, len(p.records))
	}
	p.weights[n] = w
}

func (p *page[T]) insert(n int, high uint32, r T, m moment) {
	p.high = insert(p.high, n, high)
	p.records = insert(p.records, n, r)
	if p.iterations != nil {
		p.iterations = insert(p.iterations, n, m.iteration)
	} else if m.iteration != 0 {
		p.iterations = make([]int32, len(p.records))
		p.iterations[n] = m.iteration
	}
	if p.weights != nil {
		p.weights = insert(p.weights, n, m.weight)
	} else {
		p.setWeight(n, m.weight)
	}
}

// insert grows by an eighth, where append would double: there are many pages.
func insert[S any](s []S, n int, v S) []S {
	if len(s) == cap(s) {
		s = append(make([]S, 0, len(s)+len(s)/8+4), s...)
	}
	return slices.Insert(s, n, v)
}

// insertAll inserts records, each before the entry that where tells.
func (p *page[T]) insertAll(where []int, list []addition[T]) {
	if len(where) == 0 {
		return
	}
	p.high = insertAll(p.high, where, func(j int) uint32 { return uint32(list[j].hash >> 32) }) // #nosec G115 -- the half that is left
	p.records = insertAll(p.records, where, func(j int) T { return list[j].record })
	if p.iterations == nil && slices.ContainsFunc(list, func(x addition[T]) bool { return x.iteration != 0 }) {
		p.iterations = make([]int32, len(p.records)-len(where))
	}
	if p.iterations != nil {
		p.iterations = insertAll(p.iterations, where, func(j int) int32 { return list[j].iteration })
	}
	if p.weights == nil && slices.ContainsFunc(list, func(x addition[T]) bool { return x.weight != 1 }) {
		p.weights = slices.Repeat([]int64{1}, len(p.records)-len(where))
	}
	if p.weights != nil {
		p.weights = insertAll(p.weights, where, func(j int) int64 { return list[j].weight })
	}
}

// insertAll starts from the end, for each entry to move once.
func insertAll[S any](s []S, where []int, value func(j int) S) []S {
	end := len(s)
	if n := end + len(where); n > cap(s) {
		s = append(make([]S, 0, n+n/8), s...)
	}
	s = s[:end+len(where)]
	for j := len(where) - 1; j >= 0; j-- {
		copy(s[where[j]+j+1:], s[where[j]:end])
		end = where[j]
		s[end+j] = value(j)
	}
	return s
}

func (p *page[T]) remove(n int) {
	p.high = slices.Delete(p.high, n, n+1)
	p.records = slices.Delete(p.records, n, n+1)
	if p.iterations != nil {
		p.iterations = slices.Delete(p.iterations, n, n+1)
	}
	if p.weights != nil {
		p.weights = slices.Delete(p.weights, n, n+1)
	}
}

// removeAll removes entries, given in order, for the others to move once.
func (p *page[T]) removeAll(gone []int) {
	p.high = removeAll(p.high, gone)
	p.records = removeAll(p.records, gone)
	if p.iterations != nil {
		p.iterations = removeAll(p.iterations, gone)
	}
	if p.weights != nil {
		p.weights = removeAll(p.weights, gone)
	}
}

func removeAll[S any](s []S, gone []int) []S {
	end := gone[0]
	for j, at := range gone {
		next := len(s)
		if j+1 < len(gone) {
			next = gone[j+1]
		}
		end += copy(s[end:], s[at+1:next])
	}
	clear(s[end:])
	return s[:end]
}

// cut returns the entries in several pages.
func (p *page[T]) cut(parts int) []*page[T] {
	pages, entries := make([]*page[T], parts), len(p.records)
	for i := range pages {
		from, to := i*entries/parts, (i+1)*entries/parts
		pages[i] = &page[T]{high: slices.Clone(p.high[from:to]), records: slices.Clone(p.records[from:to])}
		if p.iterations != nil {
			pages[i].iterations = column(p.iterations[from:to], 0)
		}
		if p.weights != nil {
			pages[i].weights = column(p.weights[from:to], 1)
		}
	}
	pages[0].from = p.from
	return pages
}

// column copies a column, or leaves it out.
func column[S comparable](s []S, usual S) []S {
	if !slices.ContainsFunc(s, func(v S) bool { return v != usual }) {
		return nil
	}
	return slices.Clone(s)
}

// join takes the entries of the page that follows.
func (p *page[T]) join(next *page[T]) {
	for n, r := range next.records {
		p.insert(len(p.records), next.high[n], r, next.at(n))
	}
}
