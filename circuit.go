package dbsp

import (
	"context"
	"fmt"
	"hash/maphash"
	"strings"
)

// Circuit is a computation: it is built once from operators, then stepped with
// changes. As a map, it is not safe for concurrent use.
type Circuit struct {
	phase phase
	err   error     // the first fault of the construction
	loop  *LoopBody // being built, if any
	parts string    // the operator being built out of others, if any
	seed  maphash.Seed

	nodes   []*node // all of them, in the order of their construction
	outer   []*node // those that are not in a loop
	inputs  []input
	outputs []output

	ctx     context.Context
	budget  int
	stats   Stats // of the step going on
	last    Stats // of the last step done
	mark    string
	running *node
}

type phase int

const (
	building phase = iota
	ready
	stepping
)

// Stats describes a step.
type Stats struct {
	// Iterations that changed a variable, over all loops.
	Iterations int

	// Visited is the number of records that the operators read or gave, i.e.
	// the least budget with which this step succeeds.
	Visited int
}

// node is an operator, whatever the types of its records.
type node struct {
	circuit *Circuit
	loop    *LoopBody // that contains it, if any
	from    *LoopBody // that computes it, for the result of a loop
	id      int
	kind    string
	name    string
	record  string // type of its results

	// run reads the changes of iteration i, and emits at i or later. Outside of
	// loops, there is only iteration 0.
	run      func(i int) error
	remember func(i int) error // the changes that the others have read
	drop     func(i int)
	forget   func() // all that only concerns the step
	traces   []memory

	readers []*node
	always  bool             // runs even when nothing that it reads has changed
	due     map[int]struct{} // iterations at which it has to run
	ran     bool             // at this iteration
	touched bool             // by this step
}

// wake makes the operator run at iteration i.
func (n *node) wake(i int) {
	n.due[i] = struct{}{}
	n.touched = true
	if n.loop != nil {
		n.loop.awake = true
	}
}

// gives wakes the operators that read this one, which has changes at iteration i.
func (n *node) gives(i int) {
	n.touched = true
	for _, r := range n.readers {
		r.wake(i)
	}
	n.plan(i)
}

func (n *node) String() string {
	if n.name != "" {
		return fmt.Sprintf("%s %q", n.kind, n.name)
	}
	return fmt.Sprintf("%s %d", n.kind, n.id)
}

func typeName[T any]() string {
	return strings.TrimPrefix(fmt.Sprintf("%T", (*T)(nil)), "*")
}

// NewCircuit returns an empty circuit. Add operators to it, then call Build.
func NewCircuit() *Circuit { return &Circuit{seed: maphash.MakeSeed()} }

// Build ends the construction. It returns the first fault that was made since
// NewCircuit, so that there is nothing to check before.
func (c *Circuit) Build() error {
	if c.err == nil && c.loop != nil {
		c.err = fmt.Errorf("%w: built inside of a loop", ErrBuild)
	}
	if c.err == nil && c.phase == building {
		c.phase = ready
	}
	return c.err
}

func (n *node) fail(format string, args ...any) {
	if n.circuit.err == nil {
		n.circuit.err = fmt.Errorf("%w: %v: %s", ErrBuild, n, fmt.Sprintf(format, args...))
	}
}

// attach makes an operator that reads inputs, and gives it its place. An order
// of construction is an order of execution: a stream has to exist to be read.
func attach(c *Circuit, kind string, inputs ...*node) *node {
	n := &node{
		circuit:  c,
		loop:     c.loop,
		id:       len(c.nodes),
		kind:     c.parts + kind,
		run:      func(int) error { return nil },
		remember: func(int) error { return nil },
		drop:     func(int) {},
		forget:   func() {},
		due:      map[int]struct{}{},
	}
	if c.phase != building {
		n.fail("added after the construction ended")
		return n
	}
	for _, in := range inputs {
		switch {
		case in.circuit != c:
			n.fail("reads %v, of another circuit", in)
			in.fail("read by %v, of another circuit", n)

		case in.loop != nil && in.loop != c.loop:
			n.fail("reads %v, inside of a loop that did not return it", in)

		case in.from != nil && !in.from.closed:
			n.fail("reads %v, the result of a loop, inside of this loop", in)
		}
		in.readers = append(in.readers, n)
	}
	c.nodes = append(c.nodes, n)
	if c.loop != nil {
		c.loop.nodes = append(c.loop.nodes, n)
	} else {
		c.outer = append(c.outer, n)
	}
	return n
}

// refuseInLoop is for operators that speak of steps, or of the outside.
func (n *node) refuseInLoop() {
	if n.loop != nil {
		n.fail("cannot be in a loop")
	}
}

func (c *Circuit) idle() error {
	switch {
	case c.err != nil:
		return c.err

	case c.phase == building:
		return fmt.Errorf("%w: Build was not called", ErrNotReady)

	case c.phase == stepping:
		return fmt.Errorf("%w: called back during a step", ErrNotReady)
	}
	return nil
}

// Step applies the changes that wait in the inputs. The outputs then hold the
// change of their relation.
//
// The step visits at most budget records, which also bounds the memory that it
// can add: a loop may never settle, and a join may give a result per pair. The
// mark is free, e.g. a position in a journal. It is kept with the state, for
// the caller to know what the state contains.
//
// A step is applied whole or not at all. After an error, the circuit is as
// before, and the changes still wait: call Step again with a larger budget, or
// Discard them. The same holds if a function of the caller panics, which Step
// does not catch.
func (c *Circuit) Step(ctx context.Context, budget int, mark string) error {
	if err := c.idle(); err != nil {
		return err
	}
	if budget <= 0 {
		return fmt.Errorf("%w: a step needs at least 1, not %d", ErrBudget, budget)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.phase, c.ctx, c.budget, c.stats = stepping, ctx, budget, Stats{}
	done := false
	defer func() {
		if !done {
			c.undo()
		}
		for _, n := range c.nodes {
			if n.touched {
				n.forget()
				clear(n.due)
				n.ran, n.touched = false, false
			}
		}
		c.phase, c.ctx, c.running = ready, nil, nil
	}()

	if err := c.iterate(c.outer, 0); err != nil {
		return fmt.Errorf("%v: %w", c.running, err)
	}
	c.commit(mark)
	done = true
	return nil
}

// iterate runs the operators that have something to read, then lets them remember.
// An operator that is a loop makes others run.
func (c *Circuit) iterate(nodes []*node, i int) error {
	for _, n := range nodes {
		if !n.always {
			if len(n.due) == 0 {
				continue
			}
			if _, ok := n.due[i]; !ok {
				continue
			}
			delete(n.due, i)
		}
		n.ran, n.touched = true, true
		c.running = n
		if err := n.run(i); err != nil {
			return err
		}
	}
	for _, n := range nodes {
		if !n.ran {
			continue
		}
		n.ran = false
		c.running = n
		if err := n.remember(i); err != nil {
			return err
		}
	}
	return nil
}

func (c *Circuit) commit(mark string) {
	for _, n := range c.nodes {
		if n.touched {
			for _, t := range n.traces {
				t.commit()
			}
		}
	}
	for _, in := range c.inputs {
		in.discard()
	}
	for _, out := range c.outputs {
		out.take()
	}
	c.last, c.mark = c.stats, mark
}

func (c *Circuit) undo() {
	for _, n := range c.nodes {
		if n.touched {
			for _, t := range n.traces {
				t.undo()
			}
		}
	}
}

// visit counts n records against the budget.
func (c *Circuit) visit(n int) error {
	before := c.stats.Visited
	c.stats.Visited += n
	if c.stats.Visited > c.budget {
		return ErrBudget
	}
	if before/4096 != c.stats.Visited/4096 {
		return c.ctx.Err()
	}
	return nil
}

// Discard drops the changes that wait in the inputs.
func (c *Circuit) Discard() error {
	if err := c.idle(); err != nil {
		return err
	}
	for _, in := range c.inputs {
		in.discard()
	}
	return nil
}

// Stats returns those of the last step that was done.
func (c *Circuit) Stats() Stats { return c.last }

// Mark returns the one of the last step that was done, or of the state loaded.
func (c *Circuit) Mark() string { return c.mark }
