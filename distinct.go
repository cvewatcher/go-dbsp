package dbsp

// Distinct brings positive weights to 1, and drops the other records: a fact
// that has several derivations is present once, and leaves with the last one.
func Distinct[T comparable](s *Stream[T]) *Stream[T] {
	out := newStream[T](s.node.circuit, "distinct", s.node)
	runDistinct(out.node, s, out.emit)
	return out
}

// distinct remembers the weights that it received, and not what it gave: this
// is known from them, since a record was present at iteration i when the sum of
// its weights up to i was positive.
type distinct[T comparable] struct {
	node    *node
	in      *trace[T, T]
	give    func(i int, r T, w int64) error
	later   map[int]map[T]struct{} // records to examine again
	reached map[T]progress         // records examined by this step
}

// progress is where a step is with a record. A record with a history of n
// iterations may be examined at each: summing it from the start each time would
// cost the square of n.
type progress struct {
	iteration int32
	sum       int64 // of the weights up to this iteration
	moved     int64 // part of this sum that comes from this step
	given     int64 // sum of what this step gave
}

func runDistinct[T comparable](n *node, s *Stream[T], give func(i int, r T, w int64) error) {
	d := &distinct[T]{
		node:    n,
		in:      newTrace(n, itself[T]),
		give:    give,
		later:   map[int]map[T]struct{}{},
		reached: map[T]progress{},
	}
	n.run = func(i int) error {
		changes, err := s.read(i)
		if err != nil {
			return err
		}
		if n.loop == nil {
			return d.in.addAll(changes, 0, func(r T, w, sum int64) error {
				if gives := present(sum) - present(sum-w); gives != 0 {
					return give(0, r, gives)
				}
				return nil
			})
		}
		err = d.in.addAll(changes, i, func(r T, w, _ int64) error { return d.examine(i, r, w) })
		if err != nil {
			return err
		}
		for r := range d.later[i] {
			if _, seen := changes[r]; seen {
				continue
			}
			if err := n.circuit.visit(1); err != nil {
				return err
			}
			if err := d.examine(i, r, 0); err != nil {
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
		if len(d.reached) > reusable {
			d.reached = map[T]progress{}
		} else {
			clear(d.reached)
		}
	}
}

// examine decides whether r is present at iteration i of a loop (Proposition 11),
// where its weight has just changed by w. This alters the sums of all the iterations
// that follow: r is thus examined again at the next one of its history, and so on.
func (d *distinct[T]) examine(i int, r T, w int64) error {
	p, ok := d.reached[r]
	if !ok {
		p.iteration = -1
	}
	now := int32(i) // #nosec G115 -- up to lastIteration
	sum, next, err := d.in.history(r, p.iteration, now)
	if err != nil {
		return err
	}
	if p.sum, err = add(p.sum, sum); err != nil {
		return err
	}
	p.iteration = now
	p.moved += w // may wrap, and sum-moved comes back: it is a sum of the last step

	give := present(p.sum) - present(p.sum-p.moved) - p.given
	p.given += give
	d.reached[r] = p
	if next := int(next); next > i {
		if d.later[next] == nil {
			d.later[next] = map[T]struct{}{}
			d.node.plan(next)
		}
		d.later[next][r] = struct{}{}
	}
	if give == 0 {
		return nil
	}
	return d.give(i, r, give)
}

func present(weight int64) int64 {
	if weight > 0 {
		return 1
	}
	return 0
}
