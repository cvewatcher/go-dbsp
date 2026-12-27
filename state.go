package dbsp

import (
	"errors"
	"fmt"
	"io"
	"slices"
)

// State describes what a circuit remembers. Its [Entry] values are given by
// Save, one by one.
type State struct {
	// Mark of the last step.
	Mark string

	// Operators of the circuit, which another one must have to load the state.
	Operators []Operator

	// Entries is the number of entries.
	Entries int
}

// Operator describes an operator, by the name given with Named if there is one.
type Operator struct {
	Kind, Name, Record string
}

// Entry is a record that an operator remembers.
type Entry struct {
	Operator  int // index in State.Operators
	Trace     int // an operator may have several
	Record    any // of the type of the records of this trace
	Iteration int
	Weight    int64
}

// State describes the state of the circuit.
func (c *Circuit) State() (State, error) {
	if err := c.idle(); err != nil {
		return State{}, err
	}
	s := State{
		Mark:      c.mark,
		Operators: c.operators(),
	}
	for _, n := range c.nodes {
		for _, t := range n.traces {
			s.Entries += t.size()
		}
	}
	return s, nil
}

func (c *Circuit) operators() []Operator {
	list := make([]Operator, len(c.nodes))
	for i, n := range c.nodes {
		list[i] = Operator{n.kind, n.name, n.record}
	}
	return list
}

// Save gives each entry of the state to write, in no particular order. It stops
// at the first error. Format and storage belong to the caller, as does the
// protection of what is stored: Load only checks its shape.
func (c *Circuit) Save(write func(Entry) error) error {
	if err := c.idle(); err != nil {
		return err
	}
	c.phase = stepping
	defer func() { c.phase = ready }()

	for i, n := range c.nodes {
		for j, t := range n.traces {
			err := t.save(func(r any, iteration int, w int64) error {
				return write(Entry{i, j, r, iteration, w})
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// Load replaces the state of the circuit by a saved one, that read gives entry
// by entry, then io.EOF. The circuit must be built by the same code: Load
// compares the operators, but cannot see that a function has changed.
//
// The changes that waited in the inputs are dropped. After an error, the circuit
// is as before.
func (c *Circuit) Load(s State, read func() (Entry, error)) error {
	if err := c.idle(); err != nil {
		return err
	}
	if !slices.Equal(s.Operators, c.operators()) {
		return fmt.Errorf("%w: the operators differ", ErrState)
	}

	c.phase = stepping
	var restore []func()
	for _, n := range c.nodes {
		for _, t := range n.traces {
			restore = append(restore, t.empty())
		}
	}
	done := false
	defer func() {
		c.phase = ready
		if !done {
			for _, f := range restore {
				f()
			}
		}
	}()

	count := 0
	for ; ; count++ {
		e, err := read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if err := c.load(e); err != nil {
			return err
		}
	}
	if count != s.Entries {
		return fmt.Errorf("%w: %d entries instead of %d", ErrState, count, s.Entries)
	}

	done = true
	for _, in := range c.inputs {
		in.discard()
	}
	for _, out := range c.outputs {
		out.take()
	}
	c.mark, c.last = s.Mark, Stats{}
	return nil
}

func (c *Circuit) load(e Entry) error {
	if e.Operator < 0 || e.Operator >= len(c.nodes) {
		return fmt.Errorf("%w: no operator %d", ErrState, e.Operator)
	}
	n := c.nodes[e.Operator]
	if e.Trace < 0 || e.Trace >= len(n.traces) {
		return fmt.Errorf("%w: no trace %d in %v", ErrState, e.Trace, n)
	}
	if e.Iteration < 0 || e.Iteration > 0 && n.loop == nil {
		return fmt.Errorf("%w: iteration %d in %v", ErrState, e.Iteration, n)
	}
	if err := n.traces[e.Trace].load(e.Record, e.Iteration, e.Weight); err != nil {
		return fmt.Errorf("%v: %w", n, err)
	}
	return nil
}
