package dbsp

// Stream is the result of an operator, for others to read: at each step, the
// change of a relation.
type Stream[T comparable] struct {
	node    *node
	changes map[int]*batch[T] // of this step, by iteration
	spare   *batch[T]         // empty, for a next iteration
	peak    int               // the most records that an iteration of this step held
}

// Named names the operator that gives this stream, for errors and for Save.
func (s *Stream[T]) Named(name string) *Stream[T] {
	s.node.name = name
	return s
}

// Circuit returns the one that the stream belongs to.
func (s *Stream[T]) Circuit() *Circuit { return s.node.circuit }

// reusable is the size up to which a table serves again at the next iteration. To
// clear one costs its capacity, whatever it holds: a large one would make each
// of the iterations that follow pay for it.
const reusable = 512

func newStream[T comparable](c *Circuit, kind string, inputs ...*node) *Stream[T] {
	s := &Stream[T]{
		node:    attach(c, kind, inputs...),
		changes: map[int]*batch[T]{},
	}
	s.node.record = typeName[T]()
	s.node.size = func(i int) int { return s.changes[i].len() }
	s.node.drop = func(i int) {
		if z := s.changes[i]; z != nil && s.peak <= reusable {
			z.clear()
			s.spare = z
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
func (s *Stream[T]) read(by *node, i int) (*batch[T], error) {
	z := s.changes[i]
	return z, by.visit(z.len())
}

// emit gives a record that is known to be valid, with its hash.
func (s *Stream[T]) emit(i int, h uint64, r T, w int64) error {
	if err := s.node.visit(1); err != nil {
		return err
	}
	z := s.at(i)
	err := z.add(h, r, w)
	s.peak = max(s.peak, z.size)
	return err
}

// emitOnce is emit for a record that this operator gives once at an iteration, and
// with a weight that is not 0.
func (s *Stream[T]) emitOnce(i int, h uint64, r T, w int64) error {
	if err := s.node.visit(1); err != nil {
		return err
	}
	z := s.at(i)
	z.push(h, r, w)
	s.peak = max(s.peak, z.size)
	return nil
}

// pass gives all the changes of another stream, when this one is a list.
func (s *Stream[T]) pass(i int, changes *batch[T]) error {
	if changes.len() == 0 {
		return nil
	}
	if err := s.node.visit(changes.len()); err != nil {
		return err
	}
	z := s.at(i)
	_ = z.addAll(changes) // a list
	s.peak = max(s.peak, z.size)
	return nil
}

func (s *Stream[T]) at(i int) *batch[T] {
	z := s.changes[i]
	if z == nil {
		z = s.empty()
		s.set(i, z)
	}
	return z
}

// empty gives what the changes of an iteration go to.
func (s *Stream[T]) empty() *batch[T] {
	z := s.spare
	if s.spare = nil; z == nil {
		z = &batch[T]{list: s.node.list}
	}
	return z
}

func (s *Stream[T]) set(i int, z *batch[T]) {
	s.changes[i] = z
	s.peak = max(s.peak, z.size)
	s.node.fresh = append(s.node.fresh, i)
}

// split does a work for each change of a batch. Goroutines may share it, each with a stream
// of its own to give its results to.
func split[T, U comparable](s *Stream[U], i int, changes *batch[T], work func(s *Stream[U], i int, x *row[T, int64]) error) error {
	c, n := s.node.circuit, s.node.circuit.pieces(changes.len())
	if n == 1 {
		for x := range changes.all() {
			if err := work(s, i, x); err != nil {
				return err
			}
		}
		return nil
	}
	parts := make([]*Stream[U], n)
	err := c.share(n, func(k int) error {
		part := &Stream[U]{node: &node{circuit: c, list: true}, changes: map[int]*batch[U]{}}
		parts[k] = part
		for x := range changes.between(k*changes.size/n, (k+1)*changes.size/n) {
			if x.value == 0 {
				continue
			}
			if err := work(part, i, x); err != nil {
				return err
			}
		}
		return part.node.tell()
	})
	if err != nil {
		return err
	}
	for _, part := range parts {
		s.node.work.Lookups += part.node.work.Lookups
		s.node.work.Pairs += part.node.work.Pairs
		for _, i := range part.node.fresh {
			if err := s.at(i).addAll(part.changes[i]); err != nil {
				return err
			}
			s.peak = max(s.peak, s.changes[i].size)
		}
	}
	return nil
}

// emitNew gives a record that comes from a function of the caller.
func (s *Stream[T]) emitNew(i int, r T, w int64) error {
	if err := valid(r); err != nil {
		return err
	}
	return s.emit(i, hashOf(s.node.circuit.seed, r), r, w)
}

// each makes an operator that treats each record of s alone.
func each[T, U comparable](s *Stream[T], kind string, f func(out *Stream[U], i int, x *row[T, int64]) error) *Stream[U] {
	out := newStream[U](s.node.circuit, kind, s.node)
	out.node.run = func(i int) error {
		changes, err := s.read(out.node, i)
		if err != nil {
			return err
		}
		return split(out, i, changes, f)
	}
	out.node.linear = true
	return out
}

// Map gives f(r) for each record. As every function given to a circuit, f must
// always give the same result for records that Go holds equal: if not, a
// deletion does not find what the insertion had produced.
func Map[T, U comparable](s *Stream[T], f func(T) U) *Stream[U] {
	out := each(s, "map", func(out *Stream[U], i int, x *row[T, int64]) error {
		return out.emitNew(i, f(x.record), x.value)
	})
	out.node.require(f != nil)
	return out
}

// Filter keeps the records for which keep is true.
func Filter[T comparable](s *Stream[T], keep func(T) bool) *Stream[T] {
	out := each(s, "filter", func(out *Stream[T], i int, x *row[T, int64]) error {
		if !keep(x.record) {
			return nil
		}
		return out.emitOnce(i, x.hash, x.record, x.value)
	})
	out.node.require(keep != nil)
	return out
}

// FlatMap gives all the records of f(r) for each record. The slice may be used
// again by the next call.
func FlatMap[T, U comparable](s *Stream[T], f func(T) []U) *Stream[U] {
	out := each(s, "flatmap", func(out *Stream[U], i int, x *row[T, int64]) error {
		for _, u := range f(x.record) {
			if err := out.emitNew(i, u, x.value); err != nil {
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
	return each(s, "negate", func(out *Stream[T], i int, x *row[T, int64]) error {
		return out.emitOnce(i, x.hash, x.record, -x.value)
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
			changes, err := s.read(out.node, i)
			if err != nil {
				return err
			}
			if out.node.list {
				if err := out.pass(i, changes); err != nil {
					return err
				}
				continue
			}
			for x := range changes.all() {
				if err := out.emit(i, x.hash, x.record, x.value); err != nil {
					return err
				}
			}
		}
		return nil
	}
	out.node.linear = true
	return out
}

func (n *node) require(functions bool) {
	if !functions {
		n.fail("a function is nil")
	}
}
