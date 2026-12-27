package dbsp

// The operators of this file are those of the theory between steps. They read a
// stream as a sequence of Z-sets, one per step, and not as the changes of a
// relation: how changes are grouped in steps matters to them.

// Delay gives what the stream had at the previous step, and nothing at first.
func Delay[T comparable](s *Stream[T]) *Stream[T] {
	out := newStream[T](s.node.circuit, "delay", s.node)
	out.node.refuseInLoop()
	last := newTrace(out.node, itself[T])
	out.node.run = func(int) error {
		for r, m := range last.all() {
			if err := out.emit(0, r, m.weight); err != nil {
				return err
			}
		}
		for r, w := range out.changes[0] {
			if _, err := last.add(r, 0, -w); err != nil {
				return err
			}
		}
		changes, err := s.read(0)
		if err != nil {
			return err
		}
		return last.addAll(changes, 0, nil)
	}
	return out
}

// Integrate gives the sum of what the stream had since the first step, all of
// it at each step. An output needs none to follow a relation: add its changes.
func Integrate[T comparable](s *Stream[T]) *Stream[T] {
	out := newStream[T](s.node.circuit, "integrate", s.node)
	out.node.refuseInLoop()
	total := newTrace(out.node, itself[T])
	out.node.run = func(int) error {
		changes, err := s.read(0)
		if err != nil {
			return err
		}
		if err := total.addAll(changes, 0, nil); err != nil {
			return err
		}
		for r, m := range total.all() {
			if err := out.emit(0, r, m.weight); err != nil {
				return err
			}
		}
		return nil
	}
	return out
}

// Differentiate gives what the stream has, minus what it had at the previous
// step. It undoes Integrate, and Integrate undoes it.
func Differentiate[T comparable](s *Stream[T]) *Stream[T] {
	c := s.node.circuit
	c.parts = "differentiate/"
	defer func() { c.parts = "" }()
	return Plus(s, Negate(Delay(s)))
}
