package dbsp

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
	node    *node
	in      *trace[T, T]
	give    func(i int, h uint64, r T, w int64) error
	later   map[int]*table[T, struct{}] // records to examine again
	reached table[T, progress]          // records examined by this step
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
	d := &distinct[T]{
		node:  n,
		in:    newSet[T](n),
		give:  give,
		later: map[int]*table[T, struct{}]{},
	}
	n.run = func(i int) error {
		changes, err := s.read(i)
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
		err = d.in.addAll(changes, i, func(x addition[T], _ int64) error {
			return d.examine(i, x.hash, x.record, x.weight)
		})
		if err != nil {
			return err
		}
		for x := range d.later[i].all() {
			if changes.has(x.hash, x.record) {
				continue
			}
			if err := s.node.circuit.visit(1); err != nil {
				return err
			}
			if err := d.examine(i, x.hash, x.record, 0); err != nil {
				return err
			}
		}
		delete(d.later, i)
		return nil
	}
	forget := n.forget
	n.forget = func() {
		forget()
		clear(d.later)
		if d.reached.size > reusable {
			d.reached = table[T, progress]{}
		} else {
			d.reached.clear()
		}
	}
}

// examine decides whether r is present at iteration i of a loop, where its weight has
// just changed by w. This alters the sums of all the iterations that follow: r is thus
// examined again at the next one of its history, and so on.
func (d *distinct[T]) examine(i int, h uint64, r T, w int64) error {
	x := d.reached.find(h, r)
	if x == nil {
		x = d.reached.push(h, r, progress{iteration: -1})
	}
	p := &x.value
	now := int32(i) // #nosec G115 -- up to lastIteration
	sum, next, err := d.in.history(h, r, p.iteration, now)
	if err != nil {
		return err
	}
	if p.sum, err = add(p.sum, sum); err != nil {
		return err
	}
	p.iteration = now
	p.moved += w // may wrap, and sum-moved comes back: it is a sum of the last step

	give := present(p.sum) - present(p.sum-p.moved) - int64(p.given)
	p.given += int32(give) // #nosec G115 -- the sum of those of a record is within 1
	if next := int(next); next > i {
		if d.later[next] == nil {
			d.later[next] = &table[T, struct{}]{}
			d.node.wake(next)
			d.node.plan(next)
		}
		if d.later[next].find(h, r) == nil {
			d.later[next].push(h, r, struct{}{})
		}
	}
	if give == 0 {
		return nil
	}
	return d.give(i, h, r, give)
}

func present(weight int64) int64 {
	if weight > 0 {
		return 1
	}
	return 0
}
