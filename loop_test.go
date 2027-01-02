package dbsp_test

import (
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
)

// closureOf gives the pairs (x, y) such that x reaches y.
func closureOf(edges *dbsp.Stream[fact]) *dbsp.Stream[fact] {
	return dbsp.Loop(edges.Circuit(), func(l *dbsp.LoopBody) *dbsp.Stream[fact] {
		path := dbsp.NewVariable[fact](l, "path")
		longer := dbsp.Join(path.Stream, edges, byB, byA, compose)
		path.Define(dbsp.Plus(edges, longer))
		return path.Result()
	})
}

// reachedFrom gives the pairs (node, 0) of the nodes reached from start.
func reachedFrom(start int, edges *dbsp.Stream[fact]) *dbsp.Stream[int] {
	entry := dbsp.Map(dbsp.Filter(edges, func(e fact) bool { return e.A == start }), byA)
	return dbsp.Loop(edges.Circuit(), func(l *dbsp.LoopBody) *dbsp.Stream[int] {
		reached := dbsp.NewVariable[int](l, "reached")
		next := dbsp.Join(reached.Stream, edges, func(x int) int { return x }, byA, func(_ int, e fact) int { return e.B })
		reached.Define(dbsp.Plus(entry, next))
		return reached.Result()
	})
}

// graph is a query over edges, with the sum of its changes.
type graph[T comparable] struct {
	*dbsp.Circuit
	edges *dbsp.SetInput[fact]
	out   *dbsp.Output[T]
	total dbsp.ZSet[T]
}

func newGraph[T comparable](t testing.TB, query func(*dbsp.Stream[fact]) *dbsp.Stream[T]) *graph[T] {
	c := dbsp.NewCircuit()
	g := &graph[T]{Circuit: c, edges: dbsp.NewSetInput[fact](c, "edges"), total: dbsp.ZSet[T]{}}
	g.out = dbsp.NewOutput(query(g.edges.Stream), "out")
	require.NoError(t, c.Build())
	return g
}

// step inserts and deletes edges, and returns the change.
func (g *graph[T]) step(t testing.TB, insert, remove []fact) dbsp.ZSet[T] {
	t.Helper()
	require.NoError(t, g.edges.Insert(insert...))
	require.NoError(t, g.edges.Delete(remove...))
	require.NoError(t, g.Step(t.Context(), enough, ""))
	require.NoError(t, g.total.AddAll(g.out.Change()))
	return g.out.Change()
}

func chain(from, to int) (edges []fact) {
	for i := from; i < to; i++ {
		edges = append(edges, fact{i, i + 1})
	}
	return edges
}

// eight are the changes of case R1, and the size of the closure after each.
var eight = []struct {
	insert, remove []fact
	size           int
}{
	{insert: []fact{{1, 2}}, size: 1},
	{insert: []fact{{2, 3}}, size: 3},
	{insert: []fact{{1, 3}}, size: 3},
	{insert: []fact{{3, 1}}, size: 9},
	{remove: []fact{{3, 1}}, size: 3},
	{remove: []fact{{1, 2}}, size: 2},
	{insert: []fact{{2, 4}, {4, 1}}, size: 6},
	{insert: []fact{{3, 2}}, remove: []fact{{2, 3}}, size: 16},
}

func Test_U_R1_Closure(t *testing.T) { // feldera
	g := newGraph(t, closureOf)
	for i, s := range eight {
		change := g.step(t, s.insert, s.remove)
		require.Len(t, g.total, s.size, "step %d", i+1)
		switch i {
		case 2:
			require.Empty(t, change)
		case 3:
			require.Equal(t, set(fact{1, 1}, fact{2, 1}, fact{2, 2}, fact{3, 1}, fact{3, 2}, fact{3, 3}), change)
		case 4:
			require.Equal(t, opposite(set(fact{1, 1}, fact{2, 1}, fact{2, 2}, fact{3, 1}, fact{3, 2}, fact{3, 3})), change)
		}
	}
	for r, w := range g.total {
		require.EqualValues(t, 1, w, "a loop gives a set: %v", r)
	}
}

func Test_U_R2_NothingIsLeft(t *testing.T) { // feldera, issue 4028
	g, edges := newGraph(t, closureOf), chain(0, 100)
	for range 10 {
		g.step(t, edges, nil)
		require.Len(t, g.total, 5050)
		g.step(t, nil, edges)
		require.Empty(t, g.total)
		require.Zero(t, entries(t, g.Circuit))
	}
}

func Test_U_R3_CycleWithoutSupport(t *testing.T) { // own
	c := dbsp.NewCircuit()
	entry, edges := dbsp.NewSetInput[int](c, "entry"), dbsp.NewSetInput[fact](c, "edges")
	out := dbsp.NewOutput(dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[int] {
		reached := dbsp.NewVariable[int](l, "reached")
		next := dbsp.Join(reached.Stream, edges.Stream, func(x int) int { return x }, byA, func(_ int, e fact) int { return e.B })
		reached.Define(dbsp.Plus(entry.Stream, next))
		return reached.Result()
	}), "out")
	require.NoError(t, c.Build())
	require.NoError(t, entry.Insert(1))
	require.NoError(t, edges.Insert(fact{1, 2}, fact{2, 3}, fact{3, 2}))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(1, 2, 3), out.Change())
	require.NoError(t, edges.Delete(fact{1, 2}))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, opposite(set(2, 3)), out.Change())
}

func Test_U_R4_MiddleOfChain(t *testing.T) { // own
	g := newGraph(t, closureOf)
	middle := []fact{{100, 101}}
	for i, s := range []struct {
		insert, remove []fact
		size           int
		weight         int64
	}{
		{chain(0, 200), nil, 20_100, 1},
		{nil, middle, 10_100, -1},
		{middle, nil, 10_100, 1},
	} {
		change := g.step(t, s.insert, s.remove)
		require.Len(t, change, s.size, "step %d", i+1)
		for r, w := range change {
			require.Equal(t, s.weight, w, "step %d: %v", i+1, r)
		}
	}
}

func Test_U_R5_AnotherRoad(t *testing.T) { // own
	g := newGraph(t, closureOf)
	g.step(t, []fact{{1, 2}, {2, 3}, {3, 4}, {1, 4}}, nil)
	require.Empty(t, g.step(t, nil, []fact{{1, 4}}))
	require.Equal(t, opposite(set(fact{1, 3}, fact{1, 4}, fact{2, 3}, fact{2, 4})), g.step(t, nil, []fact{{2, 3}}))
}

func Test_U_R6_EndOfPath(t *testing.T) { // own
	g := newGraph(t, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(1, s) })
	g.step(t, chain(1, 5), nil)
	require.Equal(t, set(6), g.step(t, []fact{{5, 6}}, nil))
}

func Test_U_R7_TwoRelations(t *testing.T) { // after paper, feldera
	type (
		blue struct{ from, to int }
		red  struct{ from, to int }
	)
	type results struct {
		p *dbsp.Stream[blue]
		q *dbsp.Stream[red]
	}
	c := dbsp.NewCircuit()
	blues, reds := dbsp.NewSetInput[blue](c, "blues"), dbsp.NewSetInput[red](c, "reds")
	r := dbsp.Loop(c, func(l *dbsp.LoopBody) results {
		p, q := dbsp.NewVariable[blue](l, "p"), dbsp.NewVariable[red](l, "q")
		p.Define(dbsp.Plus(blues.Stream, dbsp.Join(q.Stream, blues.Stream,
			func(x red) int { return x.to }, func(x blue) int { return x.from },
			func(x red, y blue) blue { return blue{x.from, y.to} })))
		q.Define(dbsp.Plus(reds.Stream, dbsp.Join(p.Stream, reds.Stream,
			func(x blue) int { return x.to }, func(x red) int { return x.from },
			func(x blue, y red) red { return red{x.from, y.to} })))
		return results{p.Result(), q.Result()}
	})
	p, q := dbsp.NewOutput(r.p, "p"), dbsp.NewOutput(r.q, "q")
	require.NoError(t, c.Build())
	require.NoError(t, blues.Insert(blue{1, 2}, blue{3, 4}))
	require.NoError(t, reds.Insert(red{2, 3}))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(blue{1, 2}, blue{1, 4}, blue{2, 4}, blue{3, 4}), p.Change())
	require.Equal(t, set(red{1, 3}, red{2, 3}), q.Change())
	require.NoError(t, reds.Delete(red{2, 3}))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, opposite(set(blue{1, 4}, blue{2, 4})), p.Change())
	require.Equal(t, opposite(set(red{1, 3}, red{2, 3})), q.Change())
}

// doubling joins paths with paths. It is also the grammar S -> S S | a, where a
// record is a span.
func doubling(edges *dbsp.Stream[fact]) *dbsp.Stream[fact] {
	return dbsp.Loop(edges.Circuit(), func(l *dbsp.LoopBody) *dbsp.Stream[fact] {
		path := dbsp.NewVariable[fact](l, "path")
		path.Define(dbsp.Plus(edges, dbsp.Join(path.Stream, path.Stream, byB, byA, compose)))
		return path.Result()
	})
}

func Test_U_R8_PathsWithPaths(t *testing.T) { // feldera
	for _, x := range []struct {
		query      func(*dbsp.Stream[fact]) *dbsp.Stream[fact]
		iterations int
	}{{doubling, 4}, {closureOf, 8}} {
		g := newGraph(t, x.query)
		g.step(t, chain(0, 8), nil)
		require.Len(t, g.total, 36)
		require.Equal(t, x.iterations, g.Stats().Iterations)
	}
}

func Test_U_R9_Grammar(t *testing.T) { // feldera
	g := newGraph(t, doubling)
	g.step(t, chain(0, 4), nil)
	require.Len(t, g.total, 10)
	require.Equal(t, 3, g.Stats().Iterations)
}

func Test_U_R10_TwoLoopsInARow(t *testing.T) { // pydbsp
	c := dbsp.NewCircuit()
	edges := dbsp.NewSetInput[fact](c, "edges")
	nodes := dbsp.Distinct(dbsp.FlatMap(edges.Stream, func(e fact) []int { return []int{e.A, e.B} }))
	id := func(x int) int { return x }
	from0 := dbsp.Filter(closureOf(edges.Stream), func(p fact) bool { return p.A == 0 })
	alone := dbsp.AntiJoin(nodes, from0, id, byB)
	r := dbsp.Loop(c, func(l *dbsp.LoopBody) [2]*dbsp.Stream[int] {
		a, b := dbsp.NewVariable[int](l, "a"), dbsp.NewVariable[int](l, "b")
		a.Define(dbsp.Plus(alone, b.Stream))
		b.Define(a.Stream)
		return [2]*dbsp.Stream[int]{a.Result(), b.Result()}
	})
	a, b := dbsp.NewOutput(r[0], "a"), dbsp.NewOutput(r[1], "b")
	require.NoError(t, c.Build())
	require.NoError(t, edges.Insert(chain(0, 3)...))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(0), a.Change())
	require.Equal(t, set(0), b.Change())
	require.NoError(t, edges.Insert(fact{3, 0}))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, opposite(set(0)), a.Change())
	require.Equal(t, opposite(set(0)), b.Change())
}

func Test_U_R11_LoopThatNegatesItself(t *testing.T) { // feldera
	type version struct{ entity, n int }
	entity := func(v version) int { return v.entity }
	c := dbsp.NewCircuit()
	actions := dbsp.NewSetInput[version](c, "actions")
	first := dbsp.Filter(actions.Stream, func(v version) bool { return v.n == 0 })
	id := func(v version) version { return v }
	out := dbsp.NewOutput(dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[version] {
		state := dbsp.NewVariable[version](l, "state")
		created := dbsp.AntiJoin(first, state.Stream, entity, entity)
		moved := dbsp.Join(state.Stream, actions.Stream,
			func(v version) version { return version{v.entity, v.n + 1} }, id,
			func(_, v version) version { return v })
		stays := dbsp.AntiJoin(state.Stream, moved, entity, entity)
		state.Define(dbsp.Plus(created, moved, stays))
		return state.Result()
	}), "state")
	require.NoError(t, c.Build())
	require.NoError(t, actions.Insert(version{1, 0}, version{1, 1}, version{1, 2}))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(version{1, 2}), out.Change())
	require.NoError(t, actions.Delete(version{1, 1}))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, dbsp.ZSet[version]{{1, 2}: -1, {1, 0}: 1}, out.Change())
}

func Test_U_R12_TwoLoopsSideBySide(t *testing.T) { // feldera, issue 4168
	c := dbsp.NewCircuit()
	edges := dbsp.NewSetInput[fact](c, "edges")
	a, b := dbsp.NewOutput(closureOf(edges.Stream), "a"), dbsp.NewOutput(closureOf(edges.Stream), "b")
	require.NoError(t, c.Build())
	size := 0
	for i, s := range eight {
		require.NoError(t, edges.Insert(s.insert...))
		require.NoError(t, edges.Delete(s.remove...))
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.Equal(t, b.Change(), a.Change())
		for _, w := range a.Change() {
			size += int(w)
		}
		require.Equal(t, s.size, size, "step %d", i+1)
	}
}

func Test_U_R13_NothingChanges(t *testing.T) { // pydbsp
	g := newGraph(t, closureOf)
	g.step(t, chain(0, 3), nil)
	for range 40 {
		require.Empty(t, g.step(t, nil, nil))
		require.Zero(t, g.Stats(), "worked for nothing")
	}
	require.Equal(t, set(fact{0, 4}, fact{1, 4}, fact{2, 4}, fact{3, 4}), g.step(t, []fact{{3, 4}}, nil))
}

func Test_U_E5_EdgeToItself(t *testing.T) { // ddflow-go, own
	g := newGraph(t, closureOf)
	require.Equal(t, set(fact{1, 1}), g.step(t, []fact{{1, 1}}, nil))
	require.Equal(t, set(fact{1, 2}), g.step(t, []fact{{1, 2}}, nil))
	require.Equal(t, opposite(set(fact{1, 1})), g.step(t, nil, []fact{{1, 1}}))
}

func Test_U_E6_WeightsInALoop(t *testing.T) { // paper
	c := dbsp.NewCircuit()
	edges := dbsp.NewInput[fact](c, "edges")
	out := dbsp.NewOutput(closureOf(edges.Stream), "out")
	require.NoError(t, c.Build())
	total := dbsp.ZSet[fact]{}
	for i, s := range eight {
		for _, e := range s.insert {
			require.NoError(t, edges.Add(e, 2))
		}
		for _, e := range s.remove {
			require.NoError(t, edges.Add(e, -2))
		}
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.NoError(t, total.AddAll(out.Change()))
		require.Len(t, total, s.size, "step %d", i+1)
	}
}

func Test_U_E7_Grouping(t *testing.T) { // pydbsp
	split, whole := newGraph(t, closureOf), newGraph(t, closureOf)
	present := map[fact]bool{}
	for _, s := range eight {
		split.step(t, s.insert, s.remove)
		require.NoError(t, whole.edges.Insert(s.insert...))
		require.NoError(t, whole.edges.Delete(s.remove...))
		for _, e := range s.insert {
			present[e] = true
		}
		for _, e := range s.remove {
			delete(present, e)
		}
	}
	whole.step(t, nil, nil)
	require.Equal(t, split.total, whole.total)

	list := slices.Collect(maps.Keys(present))
	for range 5 {
		rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		g := newGraph(t, closureOf)
		for _, e := range list {
			g.step(t, []fact{e}, nil)
		}
		require.Equal(t, split.total, g.total)
	}
}

func Test_U_E8_OneKey(t *testing.T) { // own
	c := dbsp.NewCircuit()
	a, b := dbsp.NewInput[int](c, "a"), dbsp.NewInput[int](c, "b")
	one := func(int) int { return 0 }
	out := dbsp.NewOutput(dbsp.Join(a.Stream, b.Stream, one, one, func(x, y int) fact { return fact{x, y} }), "out")
	require.NoError(t, c.Build())
	for i := range 300 {
		require.NoError(t, a.Add(i, 1))
		require.NoError(t, b.Add(i, 1))
	}
	require.ErrorIs(t, c.Step(t.Context(), 90_000, ""), dbsp.ErrBudget)
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Len(t, out.Change(), 90_000)
	require.Equal(t, 300+300+90_000, c.Stats().Visited)
}

func Test_U_E9_DeepLoop(t *testing.T) { // own
	const n = 100_000
	g := newGraph(t, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(0, s) })
	g.step(t, chain(0, n), nil)
	require.Len(t, g.total, n+1)
	require.Equal(t, n+1, g.Stats().Iterations)
}

// fan is a chain of n nodes from 1, which all point to node 0.
func fan(n int) []fact {
	edges := chain(1, n)
	for i := 1; i <= n; i++ {
		edges = append(edges, fact{i, 0})
	}
	return edges
}

func Test_U_E15_LongHistory(t *testing.T) { // own
	visited := func(n int) int {
		g := newGraph(t, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(1, s) })
		g.step(t, fan(n), nil)
		require.Empty(t, g.step(t, nil, []fact{{1, 0}}))
		return g.Stats().Visited
	}
	// The time is measured by BenchmarkLongHistory.
	require.LessOrEqual(t, visited(2000), 2*visited(1000)+10)
}
