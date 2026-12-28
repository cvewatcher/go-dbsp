package dbsp

import (
	"container/heap"
	"fmt"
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
	n.always = true
	n.run = l.run
	n.forget = func() {
		l.agenda, l.awake = l.agenda[:0], false
	}
	return result
}

// LoopBody is a loop being built.
type LoopBody struct {
	circuit   *Circuit
	closed    bool
	variables []func()
	nodes     []*node
	agenda    agenda
	now       int
	moved     bool // whether this iteration changed a variable
	awake     bool // whether an operator of the loop has something to read
}

// run goes from an iteration that has work to the next. An iteration that
// changes nothing does not end the loop: an edge added at the end of a long
// path has no effect before the iteration that reaches it.
func (l *LoopBody) run(int) error {
	if !l.awake {
		return nil
	}
	l.agenda = append(l.agenda, 0)
	for len(l.agenda) > 0 {
		l.now, l.moved = l.agenda[0], false
		for len(l.agenda) > 0 && l.agenda[0] == l.now {
			heap.Pop(&l.agenda)
		}
		if l.now == lastIteration {
			return fmt.Errorf("%w: iteration %d", ErrOverflow, l.now)
		}
		if err := l.circuit.iterate(l.nodes, l.now); err != nil {
			return err
		}
		for _, n := range l.nodes {
			if n.touched {
				n.drop(l.now)
			}
		}
		if l.moved {
			l.circuit.stats.Iterations++
		}
	}
	return nil
}

// plan makes the loop of n visit iteration i.
func (n *node) plan(i int) {
	if n.loop != nil && i > n.loop.now {
		heap.Push(&n.loop.agenda, i)
	}
}

// agenda is the heap of the iterations that have work.
type agenda []int

func (a agenda) Len() int           { return len(a) }
func (a agenda) Less(i, j int) bool { return a[i] < a[j] }
func (a agenda) Swap(i, j int)      { a[i], a[j] = a[j], a[i] }
func (a *agenda) Push(i any)        { *a = append(*a, i.(int)) }
func (a *agenda) Pop() any {
	last := len(*a) - 1
	i := (*a)[last]
	*a = (*a)[:last]
	return i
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
	runDistinct(n, s, func(i int, h uint64, r T, w int64) error {
		v.loop.moved = true
		if err := v.emitOnce(i+1, h, r, w); err != nil {
			return err
		}
		return v.result.emit(0, h, r, w)
	})
}

// Result is the relation on which the loop settles, for use outside of it.
func (v *Variable[T]) Result() *Stream[T] {
	return v.result
}
