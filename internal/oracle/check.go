package oracle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"

	"github.com/rhizophora/go-dbsp"
	"github.com/rhizophora/go-dbsp/internal/tuning"
)

func init() { tuning.Worth = 1 } // the programs are small

// ZSet checks the laws of addition, on three Z-sets cut out of b at i and j.
func ZSet(b []byte, i, j uint8) error {
	sets, plain := [3]dbsp.ZSet[byte]{{}, {}, {}}, map[byte]int64{}
	for n := 0; n+1 < len(b); n += 2 {
		k := 0
		if n >= int(i) {
			k++
		}
		if n >= int(j) {
			k++
		}
		r, w := b[n]%5, int64(int8(b[n+1])) // #nosec G115 -- to have negative ones
		if err := sets[k].Add(r, w); err != nil {
			return err
		}
		plain[r] += w
	}
	maps.DeleteFunc(plain, func(_ byte, w int64) bool { return w == 0 })

	x, y, z := sets[0], sets[1], sets[2]
	opposite, err := x.Negate()
	if err != nil {
		return err
	}
	for _, law := range []struct {
		name        string
		left, right []dbsp.ZSet[byte]
	}{
		{"commutes", []dbsp.ZSet[byte]{x, y}, []dbsp.ZSet[byte]{y, x}},
		{"associates", []dbsp.ZSet[byte]{x, y, z}, []dbsp.ZSet[byte]{y, z, x}},
		{"has opposites", []dbsp.ZSet[byte]{x, opposite}, nil},
		{"is that of a plain map", []dbsp.ZSet[byte]{x, y, z}, []dbsp.ZSet[byte]{plain}},
	} {
		left, err := total(law.left)
		if err != nil {
			return err
		}
		right, err := total(law.right)
		if err != nil {
			return err
		}
		if !maps.Equal(left, right) {
			return fmt.Errorf("addition %s: %v gives %v, %v gives %v", law.name, law.left, left, law.right, right)
		}
	}
	return nil
}

func total(sets []dbsp.ZSet[byte]) (dbsp.ZSet[byte], error) {
	sum := dbsp.ZSet[byte]{}
	for _, z := range sets {
		if err := sum.AddAll(z); err != nil {
			return nil, err
		}
	}
	return sum, nil
}

// Operator checks one operator against its definition: the incremental one is to
// differentiate after the operator, after integrate. The operators between steps
// are checked on whole streams.
func Operator(b []byte) error {
	p, steps, ok := decode(b, allOps, 1, false)
	if !ok {
		return nil
	}
	if _, _, err := follow(p, steps); err != nil {
		return err
	}
	return followSteps(steps)
}

func followSteps(steps [][]change) error {
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[fact](c, "")
	delay := dbsp.NewOutput(dbsp.Delay(in.Stream), "")
	integral := dbsp.NewOutput(dbsp.Integrate(in.Stream), "")
	derivative := dbsp.NewOutput(dbsp.Differentiate(in.Stream), "")
	if err := c.Build(); err != nil {
		return err
	}
	last, total := relation{}, relation{}
	for i, s := range steps {
		now := relation{}
		for _, ch := range s {
			now[ch.record] += ch.weight
			total[ch.record] += ch.weight
			if err := in.Add(ch.record, ch.weight); err != nil {
				return err
			}
		}
		if err := step(c); err != nil {
			return err
		}
		for name, x := range map[string]struct{ got, want dbsp.ZSet[fact] }{
			"delay":         {delay.Change(), difference(last, nil)},
			"integrate":     {integral.Change(), difference(total, nil)},
			"differentiate": {derivative.Change(), difference(now, last)},
		} {
			if !maps.Equal(x.got, x.want) {
				return fmt.Errorf("%s, step %d: got %v, want %v", name, i, x.got, x.want)
			}
		}
		last = now
	}
	return nil
}

// Circuit checks a circuit without loop, after each step.
func Circuit(b []byte) error {
	p, steps, ok := decode(b, allOps, 6, false)
	if !ok {
		return nil
	}
	_, _, err := follow(p, steps)
	return err
}

// Loop checks a circuit with a loop, after each step. If the evaluation finds
// that the loop never settles, the step must spend its budget.
func Loop(b []byte) error {
	p, steps, ok := decode(b, loopOps, 6, true)
	if !ok {
		return nil
	}
	_, _, err := follow(p, steps)
	return err
}

func step(c *dbsp.Circuit) error { return c.Step(context.Background(), enough, "") }

// follow compares, at each step, the outputs with an evaluation from scratch.
// It returns how many steps settled, and how many did not.
func follow(p program, steps [][]change) (done, unsettled int, err error) {
	m, err := p.build()
	if err != nil {
		return 0, 0, err
	}
	in := [2]relation{{}, {}}
	before, v := p.evaluate(in)
	switch v {
	case never: // it cannot settle on nothing: one step is enough to see it
		return 0, 1, m.neverSettles(p, in)
	case tooLarge:
		return 0, 0, nil
	}
	// The first step computes what holds of nothing, e.g. for a negation.
	steps = append([][]change{nil}, steps...)
	before = make([]relation, len(before))
	for i, s := range steps {
		next := after(in, s)
		now, v := p.evaluate(next)
		if err := m.give(s); err != nil {
			return done, unsettled, err
		}
		switch v {
		case tooLarge:
			return done, unsettled, nil
		case never:
			if err := m.neverSettles(p, next); err != nil {
				return done, unsettled, err
			}
			unsettled++
			continue
		}
		if err := step(m.Circuit); err != nil {
			return done, unsettled, fmt.Errorf("%+v, step %d, on %v: %w", p, i, next, err)
		}
		for k, got := range m.changes() {
			if want := difference(now[k], before[k]); !maps.Equal(got, want) {
				return done, unsettled, fmt.Errorf("%+v, step %d, output %d, on %v: got %v, want %v", p, i, k, next, got, want)
			}
		}
		in, before = next, now
		done++
	}
	return done, unsettled, nil
}

func (m *machine) neverSettles(p program, in [2]relation) error {
	if err := m.Step(context.Background(), tooFew, ""); !errors.Is(err, dbsp.ErrBudget) {
		return fmt.Errorf("%+v never settles on %v, got %v", p, in, err)
	}
	return m.Discard()
}

// drawn is a program that settles at each of its steps, for the properties that
// only make sense there. Steps on which it does not are left out.
func drawn(b []byte, loop bool) (program, [][]change, bool) {
	kinds := allOps
	if loop {
		kinds = loopOps
	}
	p, steps, ok := decode(b, kinds, 6, loop)
	if !ok {
		return p, nil, false
	}
	in := [2]relation{{}, {}}
	if _, v := p.evaluate(in); v != settles {
		return p, nil, false
	}
	var kept [][]change
	for _, s := range steps {
		next := after(in, s)
		if _, v := p.evaluate(next); v == settles {
			kept, in = append(kept, s), next
		}
	}
	return p, kept, true
}

// Split checks that the way changes are grouped in steps does not alter their sum.
func Split(b []byte, loop bool) error {
	p, steps, ok := drawn(b, loop)
	if !ok {
		return nil
	}
	var all []change
	for _, s := range steps {
		all = append(all, s...)
	}
	split, err := p.sums(append(steps, nil))
	if err != nil {
		return err
	}
	whole, err := p.sums([][]change{all})
	if err != nil {
		return err
	}
	for i := range split {
		if !split[i].Equal(whole[i]) {
			return fmt.Errorf("%+v, output %d: %v in %d steps, %v in one", p, i, split[i], len(steps), whole[i])
		}
	}
	return nil
}

// sums adds the changes of each output over all the steps.
func (p program) sums(steps [][]change) ([]dbsp.ZSet[fact], error) {
	m, err := p.build()
	if err != nil {
		return nil, err
	}
	sums := make([]dbsp.ZSet[fact], len(m.outputs))
	for i := range sums {
		sums[i] = dbsp.ZSet[fact]{}
	}
	for _, s := range steps {
		if err := m.giveAndStep(s); err != nil {
			return nil, err
		}
		for i, z := range m.changes() {
			if err := sums[i].AddAll(z); err != nil {
				return nil, err
			}
		}
	}
	return sums, nil
}

func (m *machine) giveAndStep(s []change) error {
	if err := m.give(s); err != nil {
		return err
	}
	return step(m.Circuit)
}

// History checks that a circuit remembers what a new one would, given the present
// facts.
func History(b []byte, loop bool) error {
	p, steps, ok := drawn(b, loop)
	if !ok {
		return nil
	}
	m, err := p.build()
	if err != nil {
		return err
	}
	in := [2]relation{{}, {}}
	for _, s := range append(steps, nil) {
		if err := m.giveAndStep(s); err != nil {
			return err
		}
		in = after(in, s)
	}
	fresh, err := p.build()
	if err != nil {
		return err
	}
	if err := fresh.weights.AddAll(dbsp.ZSet[fact](in[0])); err != nil {
		return err
	}
	if err := fresh.facts.Replace(maps.Keys(in[1])); err != nil {
		return err
	}
	if err := step(fresh.Circuit); err != nil {
		return err
	}
	return sameState(p, m, fresh)
}

// Undo checks that a step cut by its budget moves nothing, and then succeeds for
// the same work as that of a circuit that is never cut.
func Undo(b []byte, loop bool, seed uint64) error {
	p, steps, ok := drawn(b, loop)
	if !ok {
		return nil
	}
	return undo(p, steps, seed, 1)
}

// Workers is [Undo] for a circuit that runs on several goroutines, compared with one that
// does not.
func Workers(b []byte, loop bool, seed uint64) error {
	p, steps, ok := drawn(b, loop)
	if !ok {
		return nil
	}
	return undo(p, steps, seed, 4)
}

func undo(p program, steps [][]change, seed uint64, workers int) error {
	r := rand.New(rand.NewPCG(seed, 0)) // #nosec G404 -- reproducible on purpose
	m, err := p.build()
	if err != nil {
		return err
	}
	if err := m.Workers(workers); err != nil {
		return err
	}
	reference, err := p.build()
	if err != nil {
		return err
	}
	for i, s := range steps {
		if err := reference.giveAndStep(s); err != nil {
			return err
		}
		if err := m.give(s); err != nil {
			return err
		}
		if err := m.cut(1 + r.IntN(max(1, reference.Stats().Visited))); err != nil {
			return fmt.Errorf("%+v, step %d: %w", p, i, err)
		}
		if err := sameStep(p, m, reference); err != nil {
			return fmt.Errorf("step %d, after a failure and without: %w", i, err)
		}
		if err := sameState(p, m, reference); err != nil {
			return fmt.Errorf("step %d, after a failure and without: %w", i, err)
		}
	}
	return nil
}

// cut makes a step with a small budget, then with a large one if it failed.
func (m *machine) cut(budget int) error {
	before, err := snapshot(m.Circuit)
	if err != nil {
		return err
	}
	last, stats := m.changes(), m.Stats()
	err = m.Step(context.Background(), budget, "")
	if err == nil {
		return nil
	}
	if !errors.Is(err, dbsp.ErrBudget) {
		return err
	}
	now, err := snapshot(m.Circuit)
	if err != nil {
		return err
	}
	if !maps.Equal(now, before) || m.Stats() != stats {
		return errors.New("a step that failed moved the state")
	}
	for k, z := range m.changes() {
		if !z.Equal(last[k]) {
			return errors.New("a step that failed moved the outputs")
		}
	}
	return step(m.Circuit)
}

// Restore checks that a circuit saved and loaded goes on like the first.
func Restore(b []byte, loop bool, at uint8) error {
	p, steps, ok := drawn(b, loop)
	if !ok || len(steps) == 0 {
		return nil
	}
	m, err := p.build()
	if err != nil {
		return err
	}
	cut := int(at) % len(steps)
	for _, s := range steps[:cut] {
		if err := m.giveAndStep(s); err != nil {
			return err
		}
	}

	restored, err := p.build()
	if err != nil {
		return err
	}
	state, err := m.State()
	if err != nil {
		return err
	}
	entries, err := snapshot(m.Circuit)
	if err != nil {
		return err
	}
	if err := restored.Load(state, reader(entries)); err != nil {
		return fmt.Errorf("%+v: %w", p, err)
	}

	for i, s := range steps[cut:] {
		for _, x := range []*machine{m, restored} {
			if err := x.giveAndStep(s); err != nil {
				return err
			}
		}
		if err := sameStep(p, restored, m); err != nil {
			return fmt.Errorf("step %d, once restored and otherwise: %w", cut+i, err)
		}
	}
	return nil
}

func sameStep(p program, a, b *machine) error {
	if x, y := a.Stats(), b.Stats(); x != y {
		return fmt.Errorf("%+v: %+v and %+v", p, x, y)
	}
	other := b.changes()
	for k, z := range a.changes() {
		if !z.Equal(other[k]) {
			return fmt.Errorf("%+v, output %d: %v and %v", p, k, z, other[k])
		}
	}
	return nil
}

func sameState(p program, a, b *machine) error {
	x, err := snapshot(a.Circuit)
	if err != nil {
		return err
	}
	y, err := snapshot(b.Circuit)
	if err != nil {
		return err
	}
	if !maps.Equal(x, y) {
		return fmt.Errorf("%+v: remembers %v and %v", p, x, y)
	}
	return nil
}

// snapshot is all that a circuit remembers.
func snapshot(c *dbsp.Circuit) (map[dbsp.Entry]bool, error) {
	s := map[dbsp.Entry]bool{}
	if err := c.Save(func(e dbsp.Entry) error { s[e] = true; return nil }); err != nil {
		return nil, err
	}
	state, err := c.State()
	if err == nil && state.Entries != len(s) {
		err = fmt.Errorf("the state announces %d entries, and Save gives %d", state.Entries, len(s))
	}
	return s, err
}

// reader gives entries as a decoder would.
func reader(entries map[dbsp.Entry]bool) func() (dbsp.Entry, error) {
	var list []dbsp.Entry
	for e := range entries {
		list = append(list, e)
	}
	return func() (dbsp.Entry, error) {
		if len(list) == 0 {
			return dbsp.Entry{}, io.EOF
		}
		e := list[0]
		list = list[1:]
		return e, nil
	}
}
