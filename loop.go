package dbsp

import (
	"fmt"
	"sync/atomic"
)

// Loop computes relations that depend on themselves. All its variables start
// empty. At each iteration, they take at once the sets that their definitions
// give from those of the previous one, until nothing changes. Without negation
// of a variable, the result is the least fixed point, i.e. what Datalog gives.
//
// The body declares variables, defines each, and returns the result of those
// that are needed outside. It may read any stream from outside. If a variable
// negates itself, the loop may never settle: the budget of the step ends it.
func Loop[R any](c *Circuit, body func(*LoopBody) R) R {
	n := &node{circuit: c, id: len(c.nodes), kind: "loop"}
	if c.loop != nil {
		n.fail("inside of another loop")
	}
	l, outer := &LoopBody{circuit: c}, c.loop
	c.loop = l
	result := body(l)
	c.loop = outer
	for _, v := range l.variables {
		v()
	}
	l.closed = true
	n = attach(c, "loop")
	l.node, n.run, n.forget = n, l.run, l.schedule.clear
	n.inner = l
	for _, other := range c.outer.nodes {
		if other == n || other.from == l {
			continue
		}
		n.depth = max(n.depth, other.depth+1) // it reads any of them
	}
	for _, other := range c.outer.nodes {
		if other.from == l {
			other.depth = n.depth
		}
	}
	return result
}

// LoopBody is a loop being built.
type LoopBody struct {
	circuit   *Circuit
	closed    bool
	variables []func()
	node      *node // that runs the others
	schedule  schedule
	moved     atomic.Bool // whether this iteration changed a variable
}

// run goes from an iteration that has work to the next. An iteration that
// changes nothing does not end the loop: an edge added at the end of a long
// path has no effect before the iteration that reaches it.
func (l *LoopBody) run(int) error {
	s := &l.schedule
	for len(s.coming) > 0 {
		now := s.coming.take()
		if now == lastIteration {
			return fmt.Errorf("%w: iteration %d", ErrOverflow, now)
		}
		l.moved.Store(false)
		if err := l.circuit.iterate(s, now); err != nil {
			return err
		}
		for _, n := range s.turns[now].gives {
			n.drop(now)
		}
		s.end(now)
		if l.moved.Load() {
			l.circuit.stats.Iterations++
		}
	}
	return nil
}

// Variable is a relation that a loop computes. In the loop, its stream is the
// relation of the previous iteration.
type Variable[T comparable] struct {
	*Stream[T]
	result  *Stream[T]
	loop    *LoopBody
	defined bool
}

// NewVariable declares a variable of the loop.
func NewVariable[T comparable](l *LoopBody, name string) *Variable[T] {
	v := &Variable[T]{
		Stream: newStream[T](l.circuit, "variable").Named(name),
		loop:   l,
	}
	inside := l.circuit.loop
	l.circuit.loop = nil
	v.result = newStream[T](l.circuit, "result").Named(name)
	l.circuit.loop = inside
	v.result.node.from = l
	if l.closed || inside != l {
		v.node.fail("declared outside of its loop")
	}
	l.variables = append(l.variables, func() {
		if !v.defined {
			v.node.fail("without definition")
		}
	})
	return v
}

// Define gives the relation of the next iteration. A variable is a set: s goes
// through a Distinct.
func (v *Variable[T]) Define(s *Stream[T]) {
	if v.defined {
		v.node.fail("defined twice")
	}
	if v.Circuit().loop != v.loop {
		v.node.fail("defined outside of its loop")
	}
	v.defined = true
	n := attach(v.Circuit(), "define", s.node)
	n.name, n.record = v.node.name, v.node.record
	n.streams = []*node{n, v.node, v.result.node}
	// Others may read the variable while this one runs: they see the next iteration after.
	var next *batch[T]
	iteration := 0
	runDistinct(n, s, func(i int, h uint64, r T, w int64) error {
		if next == nil {
			next, iteration = v.empty(), i+1
			v.loop.moved.Store(true)
		}
		if err := v.node.visit(1); err != nil {
			return err
		}
		next.push(h, r, w)
		return v.result.emit(0, h, r, w)
	})
	n.after = func() {
		if next != nil {
			v.set(iteration, next)
			next = nil
		}
	}
	forget := n.forget
	n.forget = func() {
		forget()
		next = nil
	}
}

// Result is the relation on which the loop settles, for use outside of it.
func (v *Variable[T]) Result() *Stream[T] {
	return v.result
}
