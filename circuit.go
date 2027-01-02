package dbsp

import (
	"context"
	"fmt"
	"hash/maphash"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/rhizophora/go-dbsp/internal/tuning"
)

// Circuit is a computation: it is built once from operators, then stepped with
// changes. As a map, it is not safe for concurrent use. A step may use several goroutines
// by itself: see [Circuit.Workers].
type Circuit struct {
	phase phase
	err   error     // the first fault of the construction
	loop  *LoopBody // being built, if any
	parts string    // the operator being built out of others, if any
	part  string    // see Part
	seed  maphash.Seed

	nodes  []*node  // all of them, in the order of their construction
	outer  schedule // of those that are not in a loop
	always []*node  // that run at each step

	waiting []*node  // inputs that have changes for the next step
	touched []*node  // by the step going on
	given   []output // that this step changes
	taken   []output // that the last one did
	worked  []*node  // those that have a count of the last step

	ctx     context.Context
	budget  int
	stats   Stats // of the step going on
	last    Stats // of the last step done
	mark    string
	running *node
	wave    []*node // that run together

	workers int // see Workers
	helpers helpers
	visited atomic.Int64 // Stats.Visited, when there are several workers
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

	Work
}

// Work counts what joins did in a step, whose number does not depend on the computer. An
// [AntiJoin] is a join too.
type Work struct {
	// Lookups is how many times a join looked for the records of a key.
	Lookups int

	// Pairs is how many pairs of records joins met. A pair counts once for the change of
	// each of its sides, and once more when both change: 3 times at most.
	Pairs int
}

// node is an operator, whatever the types of its records.
type node struct {
	circuit *Circuit
	loop    *LoopBody // that contains it, if any
	inner   *LoopBody // that it runs, for a loop
	place   *schedule
	at      int // in this place
	inputs  []*node
	readers []*node
	depth   int       // more than the one of the inputs in the same place
	from    *LoopBody // that computes it, for the result of a loop
	id      int
	kind    string
	name    string
	part    string
	record  string // type of its results

	// run reads the changes of iteration i, and emits at i or later. Outside of
	// loops, there is only iteration 0.
	run      func(i int) error
	remember func(i int) error // the changes that the others have read
	drop     func(i int)
	forget   func()          // all that only concerns the step
	size     func(i int) int // of the changes that it gives at an iteration
	asks     func() int      // what it has to read, if this is not what its inputs give
	traces   []memory
	discard  func() // changes that wait, for an input

	work Work // of the step going on
	last Work // of the last step done

	sums    bool // the weights of a record that comes several times
	linear  bool // it treats each record that it reads alone, thus several times too
	product bool // a join
	list    bool // its results are not summed: see lists

	fresh   []int   // iterations at which it starts to give changes, that nobody knows of yet
	streams []*node // those of the operator, if it does not only have its own
	again   []int   // iterations at which it asks to run
	after   func()  // once it has run, and no other runs
	seen    int     // records that it visited, not in Circuit.visited yet
	weight  int     // see together

	waits   bool // in Circuit.waiting
	touched bool // in Circuit.touched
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
func NewCircuit() *Circuit {
	c := &Circuit{seed: maphash.MakeSeed()}
	_ = c.Workers(tuning.Workers)
	return c
}

// Build ends the construction. It returns the first fault that was made since
// NewCircuit, so that there is nothing to check before.
func (c *Circuit) Build() error {
	if c.err == nil && c.loop != nil {
		c.err = fmt.Errorf("%w: built inside of a loop", ErrBuild)
	}
	if c.err == nil && c.phase == building {
		c.lists()
		c.outer.sort()
		for _, n := range c.nodes {
			if n.inner != nil {
				n.inner.schedule.sort()
			}
		}
		c.phase = ready
	}
	return c.err
}

// lists finds the streams that need no table: whoever reads them ends up summing the
// weights of each record, and this is enough. Before a join it would not be, as a
// record that comes twice would meet all its pairs twice.
func (c *Circuit) lists() {
	for _, n := range slices.Backward(c.nodes) { // readers first
		n.list = (n.linear || n.product) && len(n.readers) > 0
		for _, r := range n.readers {
			n.list = n.list && (r.sums || r.linear && r.list)
		}
	}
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
		part:     c.part,
		run:      func(int) error { return nil },
		remember: func(int) error { return nil },
		drop:     func(int) {},
		forget:   func() {},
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
		if in.loop == c.loop {
			n.depth = max(n.depth, in.depth+1)
		}
	}
	n.inputs = inputs
	c.nodes = append(c.nodes, n)
	n.place = &c.outer
	if c.loop != nil {
		n.place = &c.loop.schedule
	}
	n.at = len(n.place.nodes)
	n.place.nodes = append(n.place.nodes, n)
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
	c.visited.Store(0)
	done := false
	defer func() {
		if !done {
			c.undo()
		}
		for _, n := range c.wave { // an error may come before it tells
			for _, s := range n.outputs() {
				s.touch()
			}
		}
		c.wave = nil
		for _, n := range c.touched {
			n.forget()
			n.touched, n.work, n.seen = false, Work{}, 0
			n.fresh, n.again = n.fresh[:0], n.again[:0]
		}
		c.touched, c.given = c.touched[:0], c.given[:0]
		c.outer.clear()
		c.phase, c.ctx, c.running = ready, nil, nil
	}()

	for _, n := range c.waiting {
		n.wake(0)
	}
	for _, n := range c.always {
		n.wake(0)
	}
	if err := c.iterate(&c.outer, 0); err != nil {
		return fmt.Errorf("%v: %w", c.running, err)
	}
	if c.workers > 1 {
		c.stats.Visited = int(c.visited.Load())
	}
	c.commit(mark)
	done = true
	return nil
}

func (c *Circuit) commit(mark string) {
	c.rest()
	for _, n := range c.touched {
		if n.work != (Work{}) {
			n.last = n.work
			c.worked = append(c.worked, n)
			c.stats.Lookups += n.work.Lookups
			c.stats.Pairs += n.work.Pairs
		}
		for _, t := range n.traces {
			t.commit()
		}
	}
	c.discard()
	for _, out := range c.taken {
		out.clear()
	}
	c.take()
	c.given, c.taken = c.taken[:0], c.given
	c.last, c.mark = c.stats, mark
}

func (c *Circuit) take() {
	if c.workers == 1 {
		for _, out := range c.given {
			out.take()
		}
		return
	}
	_ = c.share(len(c.given), func(k int) error {
		c.given[k].take()
		return nil
	})
}

func (c *Circuit) undo() {
	for _, n := range c.touched {
		for _, t := range n.traces {
			t.undo()
		}
	}
}

// visit counts k records against the budget. With several workers, each operator tells
// from time to time how many it visited: the budget may be passed by a few before this
// is known, but is still an error by the end of the operator.
func (n *node) visit(k int) error {
	if n.circuit.workers <= 1 {
		return n.circuit.visit(k)
	}
	n.seen += k
	if n.seen < 256 {
		return nil
	}
	return n.tell()
}

func (n *node) tell() error {
	c, k := n.circuit, n.seen
	n.seen = 0
	if c.visited.Add(int64(k)) > int64(c.budget) {
		return ErrBudget
	}
	return c.ctx.Err()
}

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
	c.discard()
	return nil
}

func (c *Circuit) discard() {
	for _, n := range c.waiting {
		n.discard()
		n.waits = false
	}
	c.waiting = c.waiting[:0]
}

// wait is for an input that has a change for the next step.
func (n *node) wait() {
	if !n.waits {
		n.waits = true
		n.circuit.waiting = append(n.circuit.waiting, n)
	}
}

// Stats returns those of the last step that was done.
func (c *Circuit) Stats() Stats { return c.last }

// rest forgets the work of the last step.
func (c *Circuit) rest() {
	for _, n := range c.worked {
		n.last = Work{}
	}
	c.worked = c.worked[:0]
}

// Mark returns the one of the last step that was done, or of the state loaded.
func (c *Circuit) Mark() string { return c.mark }
