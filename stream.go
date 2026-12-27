package dbsp

// Stream is the result of an operator, for others to read: at each step, the
// change of a relation.
type Stream[T comparable] struct {
	node    *node
	changes map[int]ZSet[T] // of this step, by iteration
	spare   ZSet[T]         // empty, for a next iteration
	peak    int             // the most records that an iteration of this step held
}

// Named names the operator that gives this stream, for errors and for Save.
func (s *Stream[T]) Named(name string) *Stream[T] {
	s.node.name = name
	return s
}

// Circuit returns the one that the stream belongs to.
func (s *Stream[T]) Circuit() *Circuit {
	return s.node.circuit
}

// reusable is the size up to which a map serves again at the next iteration. To
// clear one costs its capacity, whatever it holds: a large one would make each
// of the iterations that follow pay for it.
const reusable = 512

func newStream[T comparable](c *Circuit, kind string, inputs ...*node) *Stream[T] {
	s := &Stream[T]{
		node:    attach(c, kind, inputs...),
		changes: map[int]ZSet[T]{},
	}
	s.node.record = typeName[T]()
	s.node.drop = func(i int) {
		if s.peak <= reusable {
			clear(s.changes[i])
			s.spare = s.changes[i]
		}
		delete(s.changes, i)
	}
	s.node.forget = func() {
		clear(s.changes)
		s.spare, s.peak = nil, 0
	}
	return s
}

// read gives the changes of iteration i. A stream from outside of a loop has
// changes at iteration 0 only: the loop finds the same relation at each one.
func (s *Stream[T]) read(i int) (ZSet[T], error) {
	z := s.changes[i]
	return z, s.node.circuit.visit(len(z))
}

// emit gives a record that is known to be valid.
func (s *Stream[T]) emit(i int, r T, w int64) error {
	if err := s.node.circuit.visit(1); err != nil {
		return err
	}
	z := s.changes[i]
	if z == nil {
		if z, s.spare = s.spare, nil; z == nil {
			z = ZSet[T]{}
		}
		s.changes[i] = z
		s.node.plan(i)
	}
	err := z.add(r, w)
	s.peak = max(s.peak, len(z))
	return err
}

// emitNew gives a record that comes from a function of the caller.
func (s *Stream[T]) emitNew(i int, r T, w int64) error {
	if err := valid(r); err != nil {
		return err
	}
	return s.emit(i, r, w)
}

// each makes an operator that treats each record of s alone.
func each[T, U comparable](s *Stream[T], kind string, f func(out *Stream[U], i int, r T, w int64) error) *Stream[U] {
	out := newStream[U](s.node.circuit, kind, s.node)
	out.node.run = func(i int) error {
		changes, err := s.read(i)
		if err != nil {
			return err
		}
		for r, w := range changes {
			if err := f(out, i, r, w); err != nil {
				return err
			}
		}
		return nil
	}
	return out
}

// Map gives f(r) for each record. As every function given to a circuit, f must
// always give the same result for records that Go holds equal: if not, a
// deletion does not find what the insertion had produced.
func Map[T, U comparable](s *Stream[T], f func(T) U) *Stream[U] {
	out := each(s, "map", func(out *Stream[U], i int, r T, w int64) error {
		return out.emitNew(i, f(r), w)
	})
	out.node.require(f != nil)
	return out
}

// Filter keeps the records for which keep is true.
func Filter[T comparable](s *Stream[T], keep func(T) bool) *Stream[T] {
	out := each(s, "filter", func(out *Stream[T], i int, r T, w int64) error {
		if !keep(r) {
			return nil
		}
		return out.emit(i, r, w)
	})
	out.node.require(keep != nil)
	return out
}

// FlatMap gives all the records of f(r) for each record. The slice may be used
// again by the next call.
func FlatMap[T, U comparable](s *Stream[T], f func(T) []U) *Stream[U] {
	out := each(s, "flatmap", func(out *Stream[U], i int, r T, w int64) error {
		for _, u := range f(r) {
			if err := out.emitNew(i, u, w); err != nil {
				return err
			}
		}
		return nil
	})
	out.node.require(f != nil)
	return out
}

// Negate gives the opposite weights. With Plus, it makes a difference.
func Negate[T comparable](s *Stream[T]) *Stream[T] {
	return each(s, "negate", func(out *Stream[T], i int, r T, w int64) error {
		return out.emit(i, r, -w)
	})
}

// Plus sums the weights of its streams. A union of sets is a Distinct of it.
func Plus[T comparable](first *Stream[T], others ...*Stream[T]) *Stream[T] {
	all := append([]*Stream[T]{first}, others...)
	var inputs []*node
	for _, s := range all {
		inputs = append(inputs, s.node)
	}
	out := newStream[T](first.node.circuit, "plus", inputs...)
	out.node.run = func(i int) error {
		for _, s := range all {
			changes, err := s.read(i)
			if err != nil {
				return err
			}
			for r, w := range changes {
				if err := out.emit(i, r, w); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return out
}

func (n *node) require(functions bool) {
	if !functions {
		n.fail("a function is nil")
	}
}
