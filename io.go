package dbsp

import (
	"fmt"
	"iter"
)

type output interface {
	take()  // the change of the step
	clear() // when there is none
}

// Input is a relation whose records may have any weight. Its changes are summed
// until the next step.
//
// In a loop, use a [SetInput], or a Distinct after this one, for facts.
type Input[T comparable] struct {
	*Stream[T]
	waiting *batch[T]
}

// NewInput adds an input to the circuit.
func NewInput[T comparable](c *Circuit, name string) *Input[T] {
	in := &Input[T]{
		Stream:  newStream[T](c, "input").Named(name),
		waiting: &batch[T]{},
	}
	in.node.refuseInLoop()
	in.node.run = func(int) error {
		if in.waiting.len() > 0 {
			in.changes[0] = in.waiting
			in.node.fresh = append(in.node.fresh, 0)
		}
		return nil
	}
	in.node.discard = in.discard
	return in
}

// Add adds w to the weight of r. After an error, what waits is as before.
func (in *Input[T]) Add(r T, w int64) error {
	if err := in.node.circuit.idle(); err != nil {
		return err
	}
	if err := in.check(r, w); err != nil {
		return fmt.Errorf("%v: %w", in.node, err)
	}
	in.node.wait()
	return in.waiting.add(hashOf(in.node.circuit.seed, r), r, w)
}

// AddAll adds a whole change, which it copies. After an error, what waits is as
// before.
func (in *Input[T]) AddAll(z ZSet[T]) error {
	if err := in.node.circuit.idle(); err != nil {
		return err
	}
	for r, w := range z {
		if err := in.check(r, w); err != nil {
			return fmt.Errorf("%v: %w", in.node, err)
		}
	}
	in.node.wait()
	for r, w := range z {
		_ = in.waiting.add(hashOf(in.node.circuit.seed, r), r, w) // checked above
	}
	return nil
}

func (in *Input[T]) check(r T, w int64) error {
	if err := valid(r); err != nil {
		return err
	}
	var was int64
	if x := in.waiting.find(hashOf(in.node.circuit.seed, r), r); x != nil {
		was = x.value
	}
	_, err := add(was, w)
	return err
}

func (in *Input[T]) discard() {
	in.waiting = &batch[T]{}
}

// SetInput is a relation whose records are present or absent. Inserting what is
// present, or deleting what is absent, does nothing. Between two steps, the
// last word on a record wins.
type SetInput[T comparable] struct {
	*Stream[T]
	present *trace[T, T]
	waiting table[T, bool] // whether the record is to be present
}

// NewSetInput adds an input to the circuit.
func NewSetInput[T comparable](c *Circuit, name string) *SetInput[T] {
	in := &SetInput[T]{
		Stream: newStream[T](c, "setinput").Named(name),
	}
	in.node.refuseInLoop()
	in.present = newSet[T](in.node)
	in.node.run = func(int) error {
		if err := in.node.visit(in.waiting.size); err != nil {
			return err
		}
		for x := range in.waiting.all() {
			if x.value == in.present.has(x.hash, x.record) {
				continue
			}
			w := int64(1)
			if !x.value {
				w = -1
			}
			if err := in.emitOnce(0, x.hash, x.record, w); err != nil {
				return err
			}
		}
		return in.present.addAll(in.changes[0], 0, nil)
	}
	in.node.asks = func() int { return in.waiting.size }
	in.node.discard = in.discard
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
		in.wait(r, present)
	}
	return nil
}

func (in *SetInput[T]) wait(r T, present bool) {
	in.node.wait()
	h := hashOf(in.node.circuit.seed, r)
	if x := in.waiting.find(h, r); x != nil {
		x.value = present
	} else {
		in.waiting.push(h, r, present)
	}
}

// Insert makes records present. After an error, what waits is as before.
func (in *SetInput[T]) Insert(records ...T) error { return in.set(records, true) }

// Delete makes records absent. After an error, what waits is as before.
func (in *SetInput[T]) Delete(records ...T) error { return in.set(records, false) }

// Replace makes these records present, and all the others absent. The next step
// works on the difference only. Use it when changes may have been lost. After an
// error, what waits is as before.
func (in *SetInput[T]) Replace(records iter.Seq[T]) error {
	if err := in.node.circuit.idle(); err != nil {
		return err
	}
	var wanted table[T, struct{}]
	for r := range records {
		if err := valid(r); err != nil {
			return fmt.Errorf("%v: %w", in.node, err)
		}
		if h := hashOf(in.node.circuit.seed, r); wanted.find(h, r) == nil {
			wanted.push(h, r, struct{}{})
		}
	}
	in.discard()
	in.node.wait()
	for x := range wanted.all() {
		if !in.present.has(x.hash, x.record) {
			in.waiting.push(x.hash, x.record, true)
		}
	}
	for r := range in.present.all() {
		if h := hashOf(in.node.circuit.seed, r); wanted.find(h, r) == nil {
			in.waiting.push(h, r, false)
		}
	}
	return nil
}

func (in *SetInput[T]) discard() { in.waiting = table[T, bool]{} }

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
	}
	c := out.node.circuit
	out.node.after = func() { c.given = append(c.given, out) }
	out.node.name, out.node.record = name, typeName[T]()
	out.node.refuseInLoop()
	return out
}

func (out *Output[T]) clear() { out.change = nil }

func (out *Output[T]) take() {
	z := out.stream.changes[0]
	out.change = make(ZSet[T], z.len())
	for x := range z.all() {
		out.change[x.record] = x.value
	}
}

// Change returns the change of the last step that was done. It belongs to the
// caller: the next step makes another one.
func (out *Output[T]) Change() ZSet[T] {
	if out.change == nil {
		out.change = ZSet[T]{}
	}
	return out.change
}
