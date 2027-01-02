package dbsp_test

import (
	"bytes"
	"encoding/gob"
	"errors"
	"io"
	"math"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
)

func Test_U_V1_BudgetIsExact(t *testing.T) { // own
	middle := fact{100, 101}
	g := newGraph(t, closureOf)
	g.step(t, chain(0, 200), nil)
	g.step(t, nil, []fact{middle})
	visited := g.Stats().Visited
	g.step(t, []fact{middle}, nil)

	before := snapshot(t, g.Circuit)
	require.NoError(t, g.edges.Delete(middle))
	require.ErrorIs(t, g.Step(t.Context(), visited-1, ""), dbsp.ErrBudget)
	require.Equal(t, before, snapshot(t, g.Circuit), "the state moved")
	require.NoError(t, g.Step(t.Context(), visited, ""))
	require.Len(t, g.out.Change(), 10_100)
}

func Test_U_V2_EachBudget(t *testing.T) { // own
	g, reference := newGraph(t, closureOf), newGraph(t, closureOf)
	for _, s := range eight[:3] {
		g.step(t, s.insert, s.remove)
		reference.step(t, s.insert, s.remove)
	}
	change := reference.step(t, eight[3].insert, nil)
	before := snapshot(t, g.Circuit)
	require.NoError(t, g.edges.Insert(eight[3].insert...))
	for budget := 1; ; budget++ {
		err := g.Step(t.Context(), budget, "")
		if err == nil {
			require.Equal(t, reference.Stats().Visited, budget)
			break
		}
		require.ErrorIs(t, err, dbsp.ErrBudget)
		require.Equal(t, before, snapshot(t, g.Circuit), "budget %d: the state moved", budget)
	}
	require.Equal(t, change, g.out.Change())
}

func Test_U_V3_RefusedThenGoesOn(t *testing.T) { // own
	g := newGraph(t, wins)
	require.Equal(t, set(2), g.step(t, chain(1, 3), nil))
	require.NoError(t, g.edges.Insert(fact{3, 1}))
	require.ErrorIs(t, g.Step(t.Context(), 10_000, ""), dbsp.ErrBudget)
	require.Equal(t, set(2), g.out.Change()) // the last step done
	require.NoError(t, g.Discard())
	require.Equal(t, dbsp.ZSet[int]{1: 1, 3: 1, 2: -1}, g.step(t, []fact{{3, 4}}, nil))
}

func Test_U_V4_PanicThenGoesOn(t *testing.T) { // feldera, own
	var calls atomic.Int32
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[int](c, "in")
	out := dbsp.NewOutput(dbsp.Distinct(dbsp.Map(in.Stream, func(x int) int {
		if calls.Add(1) == 3 {
			panic("third")
		}
		return -x
	})), "out")
	require.NoError(t, c.Build())
	require.NoError(t, in.Insert(1, 2, 3, 4))
	require.PanicsWithValue(t, "third", func() { _ = c.Step(t.Context(), enough, "") })
	require.Zero(t, entries(t, c))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(-1, -2, -3, -4), out.Change())
}

func Test_U_V5_OverflowAtTheEnd(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[int](c, "in")
	pairs := dbsp.Join(dbsp.Distinct(in.Stream), in.Stream, func(int) int { return 0 }, func(int) int { return 0 },
		func(x, _ int) int { return x })
	dbsp.NewOutput(dbsp.Integrate(pairs).Named("last"), "out")
	require.NoError(t, c.Build())
	require.NoError(t, in.Add(1, math.MaxInt64))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	before := snapshot(t, c)
	require.NoError(t, in.Add(2, 1))
	require.ErrorIs(t, c.Step(t.Context(), enough, ""), dbsp.ErrOverflow)
	require.Equal(t, before, snapshot(t, c), "the state moved")
}

// save writes a state as a caller would.
func save(t *testing.T, c *dbsp.Circuit) *bytes.Buffer {
	t.Helper()
	gob.Register(fact{})
	var file bytes.Buffer
	enc := gob.NewEncoder(&file)
	s, err := c.State()
	require.NoError(t, err)
	require.NoError(t, enc.Encode(s))
	require.NoError(t, c.Save(func(e dbsp.Entry) error { return enc.Encode(e) }))
	return &file
}

func load(c *dbsp.Circuit, file io.Reader) error {
	dec := gob.NewDecoder(file)
	var s dbsp.State
	if err := dec.Decode(&s); err != nil {
		return err
	}
	return c.Load(s, func() (e dbsp.Entry, err error) {
		err = dec.Decode(&e)
		return e, err
	})
}

func Test_U_V6_Halfway(t *testing.T) { // feldera
	g := newGraph(t, closureOf)
	for _, s := range eight[:4] {
		g.step(t, s.insert, s.remove)
	}
	restored := newGraph(t, closureOf)
	require.NoError(t, load(restored.Circuit, save(t, g.Circuit)))
	for _, s := range eight[4:] {
		require.Equal(t, g.step(t, s.insert, s.remove), restored.step(t, s.insert, s.remove))
	}
}

func Test_U_V7_TwoWaysToOneState(t *testing.T) { // own
	a, b := newGraph(t, closureOf), newGraph(t, closureOf)
	a.step(t, chain(0, 5), nil)
	b.step(t, append(chain(0, 6), fact{5, 0}, fact{2, 2}), nil)
	b.step(t, nil, []fact{{5, 0}})
	b.step(t, nil, []fact{{5, 6}, {2, 2}})
	require.Equal(t, snapshot(t, a.Circuit), snapshot(t, b.Circuit))
}

func Test_U_V8_StateOfAnother(t *testing.T) { // feldera, own
	g := newGraph(t, closureOf)
	g.step(t, chain(0, 3), nil)
	state, err := g.State()
	require.NoError(t, err)
	saved := snapshot(t, g.Circuit)

	for name, query := range map[string]func(*dbsp.Stream[fact]) *dbsp.Stream[fact]{
		"one more":     func(s *dbsp.Stream[fact]) *dbsp.Stream[fact] { return closureOf(dbsp.Filter(s, keep)) },
		"another kind": func(s *dbsp.Stream[fact]) *dbsp.Stream[fact] { return doubling(dbsp.Distinct(s)) },
		"another name": func(s *dbsp.Stream[fact]) *dbsp.Stream[fact] { return closureOf(s).Named("other") },
	} {
		t.Run(name, func(t *testing.T) {
			other := newGraph(t, query)
			other.step(t, chain(7, 9), nil)
			before := snapshot(t, other.Circuit)
			require.ErrorIs(t, other.Load(state, reader(saved)), dbsp.ErrState)
			require.Equal(t, before, snapshot(t, other.Circuit), "the state moved")
		})
	}

	broken := errors.New("disk")
	good := func() dbsp.Entry { return dbsp.Entry{Operator: 0, Record: fact{8, 8}, Weight: 1} }
	one := func(alter func(*dbsp.Entry)) func() (dbsp.Entry, error) {
		e := good()
		alter(&e)
		return reader(map[dbsp.Entry]bool{e: true})
	}
	twice := func() (dbsp.Entry, error) { return good(), nil }
	for name, x := range map[string]struct {
		read func() (dbsp.Entry, error)
		kind error
	}{
		"operator":         {one(func(e *dbsp.Entry) { e.Operator = 99 }), dbsp.ErrState},
		"trace":            {one(func(e *dbsp.Entry) { e.Trace = 1 }), dbsp.ErrState},
		"record":           {one(func(e *dbsp.Entry) { e.Record = "text" }), dbsp.ErrState},
		"iteration":        {one(func(e *dbsp.Entry) { e.Iteration = 1 }), dbsp.ErrState},
		"no weight":        {one(func(e *dbsp.Entry) { e.Weight = 0 }), dbsp.ErrState},
		"least weight":     {one(func(e *dbsp.Entry) { e.Weight = math.MinInt64 }), dbsp.ErrState},
		"twice":            {twice, dbsp.ErrState},
		"entry missing":    {one(func(*dbsp.Entry) {}), dbsp.ErrState},
		"error of reading": {func() (dbsp.Entry, error) { return dbsp.Entry{}, broken }, broken},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, g.Load(state, x.read), x.kind)
			require.Equal(t, saved, snapshot(t, g.Circuit), "the state moved")
		})
	}
	require.Panics(t, func() { _ = g.Load(state, func() (dbsp.Entry, error) { panic("mine") }) })
	require.ErrorIs(t, g.Save(func(dbsp.Entry) error { return broken }), broken)
	require.Equal(t, set(fact{0, 4}, fact{1, 4}, fact{2, 4}, fact{3, 4}), g.step(t, []fact{{3, 4}}, nil))
}

func Test_U_V8_NotItself(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[float64](c, "in")
	key := func(x float64) float64 { return 0 * x } // NaN for an infinity
	dbsp.Join(in.Stream, in.Stream, key, key, func(x, _ float64) float64 { return x })
	require.NoError(t, c.Build())
	s, err := c.State()
	require.NoError(t, err)
	s.Entries = 1
	for operator, record := range []float64{math.NaN(), math.Inf(1)} {
		sent := false
		require.ErrorIs(t, c.Load(s, func() (dbsp.Entry, error) {
			if sent {
				return dbsp.Entry{}, io.EOF
			}
			sent = true
			return dbsp.Entry{Operator: operator, Record: record, Weight: 1}, nil
		}), dbsp.ErrRecord)
	}
}

func Test_U_V9_Replay(t *testing.T) { // own
	marks := []string{"1", "2", "3", "4", "5", "6", "7"}
	g := newGraph(t, closureOf)
	var file *bytes.Buffer
	var later []dbsp.ZSet[fact]
	for i, mark := range marks {
		require.NoError(t, g.edges.Insert(eight[i].insert...))
		require.NoError(t, g.edges.Delete(eight[i].remove...))
		require.NoError(t, g.Step(t.Context(), enough, mark))
		if mark == "4" {
			file = save(t, g.Circuit)
		} else if file != nil {
			later = append(later, g.out.Change())
		}
	}

	require.NoError(t, g.edges.Insert(fact{9, 9})) // waits, and goes with the state that it was meant for
	require.NoError(t, load(g.Circuit, file))
	require.Equal(t, "4", g.Mark())
	require.Empty(t, g.out.Change())
	for i, mark := range marks[4:] {
		require.NoError(t, g.edges.Insert(eight[i+4].insert...))
		require.NoError(t, g.edges.Delete(eight[i+4].remove...))
		require.NoError(t, g.Step(t.Context(), enough, mark))
		require.Equal(t, later[i], g.out.Change())
		require.Equal(t, mark, g.Mark())
	}
}

func Test_U_V10_WholeSet(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[string](c, "in")
	out := dbsp.NewOutput(in.Stream, "out")
	require.NoError(t, c.Build())
	require.NoError(t, in.Insert("a", "b"))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.NoError(t, in.Insert("z")) // replaced as well, though it only waits
	require.NoError(t, in.Replace(slices.Values([]string{"b", "c", "c"})))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, dbsp.ZSet[string]{"a": -1, "c": 1}, out.Change())
	require.Equal(t, 4, c.Stats().Visited, "a and c, read and given")
}

func Test_U_V11_SameOrEmptySet(t *testing.T) { // own
	g := newGraph(t, closureOf)
	edges := chain(0, 4)
	g.step(t, edges, nil)
	for range 2 {
		require.NoError(t, g.edges.Replace(slices.Values(edges)))
		require.Empty(t, g.step(t, nil, nil))
		require.Zero(t, g.Stats().Visited)
	}
	require.NoError(t, g.edges.Replace(slices.Values([]fact(nil))))
	g.step(t, nil, nil)
	require.Empty(t, g.total)
	require.Zero(t, entries(t, g.Circuit))
}

// Requirement Q3 of the README. Go visits its maps in another order each time: the work
// and the results must not depend on it.
func Test_U_SameWorkEachTime(t *testing.T) {
	var first []dbsp.Stats
	for run := range 20 {
		var all []dbsp.Stats
		for _, query := range []func(*dbsp.Stream[fact]) *dbsp.Stream[fact]{closureOf, doubling} {
			g := newGraph(t, query)
			g.step(t, append(fan(12), chain(20, 30)...), nil)
			all = append(all, g.Stats())
			for _, s := range eight {
				g.step(t, s.insert, s.remove)
				all = append(all, g.Stats())
			}
		}
		if run == 0 {
			first = all
		}
		require.Equal(t, first, all, "run %d", run)
	}
}
