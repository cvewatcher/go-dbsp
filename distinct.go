package dbsp

import (
	"math/bits"
	"sort"
)

// Distinct brings positive weights to 1, and drops the other records: a fact
// that has several derivations is present once, and leaves with the last one.
func Distinct[T comparable](s *Stream[T]) *Stream[T] {
	out := newStream[T](s.node.circuit, "distinct", s.node)
	runDistinct(out.node, s, out.emitOnce)
	return out
}

// distinct remembers the weights that it received, and not what it gave: this
// is known from them, since a record was present at iteration i when the sum of
// its weights up to i was positive.
//
// Only a record whose weight changes may appear or leave, thus the others are not
// looked at. This is Proposition 11 of the paper on DBSP,
// https://doi.org/10.1007/s00778-025-00922-y.
type distinct[T comparable] struct {
	node   *node
	in     *trace[T, T]
	give   func(i int, h uint64, r T, w int64) error
	shares []*examined[T] // by the first bits of the hash
}

// examined is what a step knows of some of the records of a loop: one goroutine at a
// time looks after them.
type examined[T comparable] struct {
	in      *trace[T, T]
	later   map[int]*table[T, struct{}] // records to examine again
	reached table[T, progress]
	again   []int // iterations at which there is something new in later
	seen    int
	given   []addition[T] // what waits to be given
}

// progress is where a step is with a record. A record with a history of n
// iterations may be examined at each: summing it from the start each time would
// cost the square of n.
type progress struct {
	sum       int64 // of the weights up to this iteration
	moved     int64 // part of this sum that comes from this step
	iteration int32
	given     int32 // sum of what this step gave: -1, 0 or 1
}

func runDistinct[T comparable](n *node, s *Stream[T], give func(i int, h uint64, r T, w int64) error) {
	d := &distinct[T]{node: n, in: newSet[T](n), give: give}
	n.sums = true
	n.run = func(i int) error {
		changes, err := s.read(n, i)
		if err != nil {
			return err
		}
		if n.loop == nil {
			return d.in.addAll(changes, 0, func(x addition[T], sum int64) error {
				if gives := present(sum) - present(sum-x.weight); gives != 0 {
					return give(0, x.hash, x.record, gives)
				}
				return nil
			})
		}
		return d.runInLoop(changes, i)
	}
	forget := n.forget
	n.forget = func() {
		forget()
		for _, e := range d.shares {
			e.forget()
		}
		if len(d.shares) != d.wanted() {
			d.shares = nil
		}
	}
}

func (d *distinct[T]) runInLoop(changes *batch[T], i int) error {
	c := d.node.circuit
	if d.shares == nil {
		for range d.wanted() {
			d.shares = append(d.shares, &examined[T]{in: d.in, later: map[int]*table[T, struct{}]{}})
		}
	}
	if len(d.shares) > 1 && c.pieces(changes.len()) > 1 {
		return d.runTogether(changes, i)
	}
	err := d.in.addAll(changes, i, func(x addition[T], _ int64) error {
		gives, err := d.shares[d.share(x.hash)].examine(i, x.hash, x.record, x.weight)
		if err != nil || gives == 0 {
			return err
		}
		return d.give(i, x.hash, x.record, gives)
	})
	if err != nil {
		return err
	}
	for _, e := range d.shares {
		if err := e.examineLater(i); err != nil {
			return err
		}
	}
	return d.tell(i)
}

// wanted is the number of shares: a power of 2, above the one of goroutines since some
// take longer than others.
func (d *distinct[T]) wanted() int {
	workers := d.node.circuit.workers
	if workers == 1 {
		return 1
	}
	return 1 << bits.Len(uint(2*workers)) // #nosec G115 -- above 0
}

// share is the one of a hash: they follow each other as hashes do.
func (d *distinct[T]) share(h uint64) int {
	return int(h >> (64 - bits.Len(uint(len(d.shares)-1)))) // #nosec G115 -- 0 when there is one, for a shift by 64
}

// runTogether is runInLoop by several goroutines.
func (d *distinct[T]) runTogether(changes *batch[T], i int) error {
	if err := d.in.addAll(changes, i, nil); err != nil {
		return err
	}
	list := d.in.latest // in the order of the hashes
	start := func(k int) int {
		return sort.Search(len(list), func(j int) bool { return d.share(list[j].hash) >= k })
	}
	err := d.node.circuit.share(len(d.shares), func(k int) error {
		e := d.shares[k]
		for _, x := range list[start(k):start(k+1)] {
			if err := e.examineAndKeep(i, x.hash, x.record, x.weight); err != nil {
				return err
			}
		}
		return e.examineLater(i)
	})
	if err != nil {
		return err
	}
	return d.tell(i)
}

// tell gives what the shares kept, how many records they examined, and when to run again.
func (d *distinct[T]) tell(i int) error {
	for _, e := range d.shares {
		if err := d.node.visit(e.seen); err != nil {
			return err
		}
		for _, x := range e.given {
			if err := d.give(i, x.hash, x.record, x.weight); err != nil {
				return err
			}
		}
		d.node.again = append(d.node.again, e.again...)
		e.given, e.again, e.seen = e.given[:0], e.again[:0], 0
	}
	return nil
}

func (e *examined[T]) forget() {
	clear(e.later)
	e.given, e.again, e.seen = nil, e.again[:0], 0
	if e.reached.size > reusable {
		e.reached = table[T, progress]{}
	} else {
		e.reached.clear()
	}
}

func (e *examined[T]) examineAndKeep(i int, h uint64, r T, w int64) error {
	gives, err := e.examine(i, h, r, w)
	if gives != 0 {
		e.given = append(e.given, addition[T]{hash: h, record: r, weight: gives})
	}
	return err
}

// examineLater examines the records of later that do not change at this iteration.
func (e *examined[T]) examineLater(i int) error {
	for x := range e.later[i].all() {
		if y := e.reached.find(x.hash, x.record); y != nil && y.value.iteration == int32(i) { // #nosec G115 -- up to lastIteration
			continue
		}
		e.seen++
		if err := e.examineAndKeep(i, x.hash, x.record, 0); err != nil {
			return err
		}
	}
	delete(e.later, i)
	return nil
}

// examine decides whether r is present at iteration i of a loop, where its weight has
// just changed by w. This alters the sums of all the iterations that follow: r is thus
// examined again at the next one of its history, and so on. It returns what the operator
// is to give.
func (e *examined[T]) examine(i int, h uint64, r T, w int64) (gives int64, err error) {
	x := e.reached.find(h, r)
	if x == nil {
		x = e.reached.push(h, r, progress{iteration: -1})
	}
	p := &x.value
	now := int32(i) // #nosec G115 -- up to lastIteration
	sum, next, err := e.in.history(h, r, p.iteration, now)
	if err != nil {
		return 0, err
	}
	if p.sum, err = add(p.sum, sum); err != nil {
		return 0, err
	}
	p.iteration = now
	p.moved += w // may wrap, and sum-moved comes back: it is a sum of the last step

	gives = present(p.sum) - present(p.sum-p.moved) - int64(p.given)
	p.given += int32(gives) // #nosec G115 -- the sum of those of a record is within 1
	if next := int(next); next > i {
		if e.later[next] == nil {
			e.later[next] = &table[T, struct{}]{}
			e.again = append(e.again, next)
		}
		if e.later[next].find(h, r) == nil {
			e.later[next].push(h, r, struct{}{})
		}
	}
	return gives, nil
}

func present(weight int64) int64 {
	if weight > 0 {
		return 1
	}
	return 0
}
