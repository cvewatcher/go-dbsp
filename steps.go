package dbsp

// The operators of this file are those of the theory between steps. They read a
// stream as a sequence of Z-sets, one per step, and not as the changes of a
// relation: how changes are grouped in steps matters to them.

// Delay gives what the stream had at the previous step, and nothing at first.
func Delay[T comparable](s *Stream[T]) *Stream[T] {
	out := newStream[T](s.node.circuit, "delay", s.node)
	out.node.refuseInLoop()
	c := out.node.circuit
	c.always = append(c.always, out.node)
	last := newSet[T](out.node)
	out.node.run = func(int) error {
		for r, m := range last.all() {
			if err := out.emitOnce(0, last.hash(r), r, m.weight); err != nil {
				return err
			}
		}
		for x := range out.changes[0].all() {
			if _, err := last.add(x.hash, x.record, 0, -x.value); err != nil {
				return err
			}
		}
		changes, err := s.read(out.node, 0)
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
	c := out.node.circuit
	c.always = append(c.always, out.node)
	total := newSet[T](out.node)
	out.node.run = func(int) error {
		changes, err := s.read(out.node, 0)
		if err != nil {
			return err
		}
		if err := total.addAll(changes, 0, nil); err != nil {
			return err
		}
		for r, m := range total.all() {
			if err := out.emitOnce(0, total.hash(r), r, m.weight); err != nil {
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
