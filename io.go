package dbsp

import (
	"fmt"
	"iter"
	"maps"
)

type input interface {
	discard()
}

type output interface {
	take()
}

// Input is a relation whose records may have any weight. Its changes are summed
// until the next step.
//
// In a loop, use a [SetInput], or a Distinct after this one, for facts.
type Input[T comparable] struct {
	*Stream[T]
	waiting ZSet[T]
}

// NewInput adds an input to the circuit.
func NewInput[T comparable](c *Circuit, name string) *Input[T] {
	in := &Input[T]{
		Stream:  newStream[T](c, "input").Named(name),
		waiting: ZSet[T]{},
	}
	in.node.refuseInLoop()
	in.node.run = func(int) error {
		if len(in.waiting) > 0 {
			in.changes[0] = in.waiting
		}
		return nil
	}
	c.inputs = append(c.inputs, in)
	return in
}

// Add adds w to the weight of r. After an error, what waits is as before.
func (in *Input[T]) Add(r T, w int64) error {
	if err := in.node.circuit.idle(); err != nil {
		return err
	}
	if err := in.waiting.Add(r, w); err != nil {
		return fmt.Errorf("%v: %w", in.node, err)
	}
	return nil
}

// AddAll adds a whole change, which it copies. After an error, what waits is as
// before.
func (in *Input[T]) AddAll(z ZSet[T]) error {
	if err := in.node.circuit.idle(); err != nil {
		return err
	}
	if err := in.waiting.AddAll(z); err != nil {
		return fmt.Errorf("%v: %w", in.node, err)
	}
	return nil
}

func (in *Input[T]) discard() {
	in.waiting = ZSet[T]{}
}

// SetInput is a relation whose records are present or absent. Inserting what is
// present, or deleting what is absent, does nothing.
// Between two steps, the last word on a record wins.
type SetInput[T comparable] struct {
	*Stream[T]
	present *trace[T, T]
	waiting map[T]bool // whether the record is to be present
}

// NewSetInput adds an input to the circuit.
func NewSetInput[T comparable](c *Circuit, name string) *SetInput[T] {
	in := &SetInput[T]{
		Stream:  newStream[T](c, "setinput").Named(name),
		waiting: map[T]bool{},
	}
	in.node.refuseInLoop()
	in.present = newTrace(in.node, itself[T])
	in.node.run = func(int) error {
		if err := c.visit(len(in.waiting)); err != nil {
			return err
		}
		for r, wanted := range in.waiting {
			if wanted == in.present.has(r) {
				continue
			}
			w := int64(1)
			if !wanted {
				w = -1
			}
			if _, err := in.present.add(r, 0, w); err != nil {
				return err
			}
			if err := in.emit(0, r, w); err != nil {
				return err
			}
		}
		return nil
	}
	c.inputs = append(c.inputs, in)
	return in
}

func (in *SetInput[T]) set(records []T, present bool) error {
	if err := in.node.circuit.idle(); err != nil {
		return err
	}
	for _, r := range records {
		if err := valid(r); err != nil {
			return fmt.Errorf("%v: %w", in.node, err)
		}
	}
	for _, r := range records {
		in.waiting[r] = present
	}
	return nil
}

// Insert makes records present. After an error, what waits is as before.
func (in *SetInput[T]) Insert(records ...T) error {
	return in.set(records, true)
}

// Delete makes records absent. After an error, what waits is as before.
func (in *SetInput[T]) Delete(records ...T) error {
	return in.set(records, false)
}

// Replace makes these records present, and all the others absent. The next step
// works on the difference only. Use it when changes may have been lost. After an
// error, what waits is as before.
func (in *SetInput[T]) Replace(records iter.Seq[T]) error {
	if err := in.node.circuit.idle(); err != nil {
		return err
	}
	waiting := map[T]bool{}
	for r := range in.present.all() {
		waiting[r] = false
	}
	for r := range records {
		if err := valid(r); err != nil {
			return fmt.Errorf("%v: %w", in.node, err)
		}
		if in.present.has(r) {
			delete(waiting, r)
		} else {
			waiting[r] = true
		}
	}
	in.waiting = waiting
	return nil
}

func (in *SetInput[T]) discard() {
	in.waiting = map[T]bool{}
}

// Output holds the change of a stream over the last step that was done.
type Output[T comparable] struct {
	stream *Stream[T]
	node   *node
	change ZSet[T]
}

// NewOutput adds an output to the circuit.
func NewOutput[T comparable](s *Stream[T], name string) *Output[T] {
	out := &Output[T]{
		stream: s,
		node:   attach(s.node.circuit, "output", s.node),
		change: ZSet[T]{},
	}
	out.node.name, out.node.record = name, typeName[T]()
	out.node.refuseInLoop()
	s.node.circuit.outputs = append(s.node.circuit.outputs, out)
	return out
}

func (out *Output[T]) take() {
	out.change = ZSet[T]{}
	if z := out.stream.changes[0]; len(z) > 0 {
		out.change = maps.Clone(z)
	}
}

// Change returns the change of the last step that was done. It belongs to the
// caller: the next step makes another one.
func (out *Output[T]) Change() ZSet[T] {
	return out.change
}
