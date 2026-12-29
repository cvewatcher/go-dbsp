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

	// Part is the one of the circuit that it belongs to, if there are.
	Part string `json:",omitempty"`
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
		list[i] = Operator{n.kind, n.name, n.record, n.part}
	}
	return list
}

// Part names what the next operators are for, until it is called again. This changes
// nothing to what they do: Usage gives it back, to sum over it.
//
// What a join remembers of a stream belongs to the part of this stream, as others may read
// it too.
func (c *Circuit) Part(name string) { c.part = name }

// Usage is what an operator remembers, and what it did in the last step.
type Usage struct {
	Operator

	// Entries is the number of records that it remembers, each by iteration.
	Entries int

	Work
}

// Usage gives the one of each operator. It goes through all of them, unlike Stats.
func (c *Circuit) Usage() ([]Usage, error) {
	if err := c.idle(); err != nil {
		return nil, err
	}
	all := make([]Usage, len(c.nodes))
	for i, o := range c.operators() {
		all[i] = Usage{Operator: o, Work: c.nodes[i].last}
		for _, t := range c.nodes[i].traces {
			all[i].Entries += t.size()
		}
	}
	return all, nil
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
		if count%loadedAtOnce == loadedAtOnce-1 {
			if err := c.loaded(); err != nil {
				return err
			}
		}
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
	if err := c.loaded(); err != nil {
		return err
	}
	if count != s.Entries {
		return fmt.Errorf("%w: %d entries instead of %d", ErrState, count, s.Entries)
	}

	done = true
	c.discard()
	for _, out := range c.taken {
		out.clear()
	}
	c.taken = c.taken[:0]
	c.rest()
	c.mark, c.last = s.Mark, Stats{}
	return nil
}

// loadedAtOnce is the number of entries that Load reads before it puts them in place: it
// needs some memory for them.
const loadedAtOnce = 1 << 18

func (c *Circuit) loaded() error {
	type loading struct {
		n *node
		memory
	}
	var all []loading
	for _, n := range c.nodes {
		for _, t := range n.traces {
			all = append(all, loading{n, t})
		}
	}
	return c.share(len(all), func(k int) error {
		if err := all[k].loaded(); err != nil {
			return fmt.Errorf("%v: %w", all[k].n, err)
		}
		return nil
	})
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
