package dbsp_test

import (
	"context"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/cvewatcher/go-dbsp"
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
	mustBuild(t, c)
	return g
}

// step inserts and deletes edges, and returns the change.
func (g *graph[T]) step(t testing.TB, insert, remove []fact) dbsp.ZSet[T] {
	t.Helper()
	must(t, g.edges.Insert(insert...))
	must(t, g.edges.Delete(remove...))
	mustStep(t, g.Circuit)
	must(t, g.total.AddAll(g.out.Change()))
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

func TestR1Closure(t *testing.T) { // feldera
	g := newGraph(t, closureOf)
	for i, s := range eight {
		change := g.step(t, s.insert, s.remove)
		if len(g.total) != s.size {
			t.Fatalf("step %d: %d pairs, want %d", i+1, len(g.total), s.size)
		}
		switch i {
		case 2:
			want(t, change, nil)
		case 3:
			want(t, change, set(fact{1, 1}, fact{2, 1}, fact{2, 2}, fact{3, 1}, fact{3, 2}, fact{3, 3}))
		case 4:
			want(t, change, opposite(set(fact{1, 1}, fact{2, 1}, fact{2, 2}, fact{3, 1}, fact{3, 2}, fact{3, 3})))
		}
	}
	for _, w := range g.total {
		if w != 1 {
			t.Fatalf("a loop gives a set, not %v", g.total)
		}
	}
}

func TestR2NothingIsLeft(t *testing.T) { // feldera, issue 4028
	g, edges := newGraph(t, closureOf), chain(0, 100)
	for range 10 {
		g.step(t, edges, nil)
		if len(g.total) != 5050 {
			t.Fatalf("%d pairs", len(g.total))
		}
		g.step(t, nil, edges)
		if n := entries(t, g.Circuit); len(g.total) != 0 || n != 0 {
			t.Fatalf("%d pairs and %d entries are left", len(g.total), n)
		}
	}
}

func TestR3CycleWithoutSupport(t *testing.T) { // manuscript, own
	c := dbsp.NewCircuit()
	entry, edges := dbsp.NewSetInput[int](c, "entry"), dbsp.NewSetInput[fact](c, "edges")
	out := dbsp.NewOutput(dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[int] {
		reached := dbsp.NewVariable[int](l, "reached")
		next := dbsp.Join(reached.Stream, edges.Stream, func(x int) int { return x }, byA, func(_ int, e fact) int { return e.B })
		reached.Define(dbsp.Plus(entry.Stream, next))
		return reached.Result()
	}), "out")
	mustBuild(t, c)
	must(t, entry.Insert(1))
	must(t, edges.Insert(fact{1, 2}, fact{2, 3}, fact{3, 2}))
	mustStep(t, c)
	want(t, out.Change(), set(1, 2, 3))
	must(t, edges.Delete(fact{1, 2}))
	mustStep(t, c)
	want(t, out.Change(), opposite(set(2, 3)))
}

func TestR4MiddleOfChain(t *testing.T) { // own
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
		if len(change) != s.size {
			t.Fatalf("step %d: %d pairs change, want %d", i+1, len(change), s.size)
		}
		for r, w := range change {
			if w != s.weight {
				t.Fatalf("step %d: %v has weight %d", i+1, r, w)
			}
		}
	}
}

func TestR5AnotherRoad(t *testing.T) { // own
	g := newGraph(t, closureOf)
	g.step(t, []fact{{1, 2}, {2, 3}, {3, 4}, {1, 4}}, nil)
	want(t, g.step(t, nil, []fact{{1, 4}}), nil)
	want(t, g.step(t, nil, []fact{{2, 3}}), opposite(set(fact{1, 3}, fact{1, 4}, fact{2, 3}, fact{2, 4})))
}

func TestR6EndOfPath(t *testing.T) { // manuscript
	g := newGraph(t, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(1, s) })
	g.step(t, chain(1, 5), nil)
	want(t, g.step(t, []fact{{5, 6}}, nil), set(6))
}

func TestR7TwoRelations(t *testing.T) { // after paper, feldera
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
	mustBuild(t, c)
	must(t, blues.Insert(blue{1, 2}, blue{3, 4}))
	must(t, reds.Insert(red{2, 3}))
	mustStep(t, c)
	want(t, p.Change(), set(blue{1, 2}, blue{1, 4}, blue{2, 4}, blue{3, 4}))
	want(t, q.Change(), set(red{1, 3}, red{2, 3}))
	must(t, reds.Delete(red{2, 3}))
	mustStep(t, c)
	want(t, p.Change(), opposite(set(blue{1, 4}, blue{2, 4})))
	want(t, q.Change(), opposite(set(red{1, 3}, red{2, 3})))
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

func TestR8PathsWithPaths(t *testing.T) { // feldera
	for _, x := range []struct {
		query      func(*dbsp.Stream[fact]) *dbsp.Stream[fact]
		iterations int
	}{{doubling, 4}, {closureOf, 8}} {
		g := newGraph(t, x.query)
		g.step(t, chain(0, 8), nil)
		if n := g.Stats().Iterations; len(g.total) != 36 || n != x.iterations {
			t.Fatalf("%d pairs in %d iterations, want 36 in %d", len(g.total), n, x.iterations)
		}
	}
}

func TestR9Grammar(t *testing.T) { // feldera
	g := newGraph(t, doubling)
	g.step(t, chain(0, 4), nil)
	if n := g.Stats().Iterations; len(g.total) != 10 || n != 3 {
		t.Fatalf("%d spans in %d iterations, want 10 in 3", len(g.total), n)
	}
}

func TestR10TwoLoopsInARow(t *testing.T) { // pydbsp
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
	mustBuild(t, c)
	must(t, edges.Insert(chain(0, 3)...))
	mustStep(t, c)
	want(t, a.Change(), set(0))
	want(t, b.Change(), set(0))
	must(t, edges.Insert(fact{3, 0}))
	mustStep(t, c)
	want(t, a.Change(), opposite(set(0)))
	want(t, b.Change(), opposite(set(0)))
}

func TestR11LoopThatNegatesItself(t *testing.T) { // feldera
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
	mustBuild(t, c)
	must(t, actions.Insert(version{1, 0}, version{1, 1}, version{1, 2}))
	mustStep(t, c)
	want(t, out.Change(), set(version{1, 2}))
	must(t, actions.Delete(version{1, 1}))
	mustStep(t, c)
	want(t, out.Change(), dbsp.ZSet[version]{{1, 2}: -1, {1, 0}: 1})
}

func TestR12TwoLoopsSideBySide(t *testing.T) { // feldera, issue 4168
	c := dbsp.NewCircuit()
	edges := dbsp.NewSetInput[fact](c, "edges")
	a, b := dbsp.NewOutput(closureOf(edges.Stream), "a"), dbsp.NewOutput(closureOf(edges.Stream), "b")
	mustBuild(t, c)
	size := 0
	for i, s := range eight {
		must(t, edges.Insert(s.insert...))
		must(t, edges.Delete(s.remove...))
		mustStep(t, c)
		want(t, a.Change(), b.Change())
		for _, w := range a.Change() {
			size += int(w)
		}
		if size != s.size {
			t.Fatalf("step %d: %d pairs, want %d", i+1, size, s.size)
		}
	}
}

func TestR13NothingChanges(t *testing.T) { // pydbsp
	g := newGraph(t, closureOf)
	g.step(t, chain(0, 3), nil)
	for range 40 {
		want(t, g.step(t, nil, nil), nil)
		if n := g.Stats(); n != (dbsp.Stats{}) {
			t.Fatalf("worked for nothing: %+v", n)
		}
	}
	want(t, g.step(t, []fact{{3, 4}}, nil), set(fact{0, 4}, fact{1, 4}, fact{2, 4}, fact{3, 4}))
}

func TestE5EdgeToItself(t *testing.T) { // ddflow-go, own
	g := newGraph(t, closureOf)
	want(t, g.step(t, []fact{{1, 1}}, nil), set(fact{1, 1}))
	want(t, g.step(t, []fact{{1, 2}}, nil), set(fact{1, 2}))
	want(t, g.step(t, nil, []fact{{1, 1}}), opposite(set(fact{1, 1})))
}

func TestE6WeightsInALoop(t *testing.T) { // paper
	c := dbsp.NewCircuit()
	edges := dbsp.NewInput[fact](c, "edges")
	out := dbsp.NewOutput(closureOf(edges.Stream), "out")
	mustBuild(t, c)
	total := dbsp.ZSet[fact]{}
	for i, s := range eight {
		for _, e := range s.insert {
			must(t, edges.Add(e, 2))
		}
		for _, e := range s.remove {
			must(t, edges.Add(e, -2))
		}
		mustStep(t, c)
		must(t, total.AddAll(out.Change()))
		if len(total) != s.size {
			t.Fatalf("step %d: %d pairs, want %d", i+1, len(total), s.size)
		}
	}
}

func TestE7Grouping(t *testing.T) { // pydbsp
	split, whole := newGraph(t, closureOf), newGraph(t, closureOf)
	present := map[fact]bool{}
	for _, s := range eight {
		split.step(t, s.insert, s.remove)
		must(t, whole.edges.Insert(s.insert...))
		must(t, whole.edges.Delete(s.remove...))
		for _, e := range s.insert {
			present[e] = true
		}
		for _, e := range s.remove {
			delete(present, e)
		}
	}
	whole.step(t, nil, nil)
	want(t, whole.total, split.total)

	list := slices.Collect(maps.Keys(present))
	for range 5 {
		rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		g := newGraph(t, closureOf)
		for _, e := range list {
			g.step(t, []fact{e}, nil)
		}
		want(t, g.total, split.total)
	}
}

func TestE8OneKey(t *testing.T) { // own
	c := dbsp.NewCircuit()
	a, b := dbsp.NewInput[int](c, "a"), dbsp.NewInput[int](c, "b")
	one := func(int) int { return 0 }
	out := dbsp.NewOutput(dbsp.Join(a.Stream, b.Stream, one, one, func(x, y int) fact { return fact{x, y} }), "out")
	mustBuild(t, c)
	for i := range 300 {
		must(t, a.Add(i, 1))
		must(t, b.Add(i, 1))
	}
	refused(t, c.Step(context.Background(), 90_000, ""), dbsp.ErrBudget)
	mustStep(t, c)
	if n := len(out.Change()); n != 90_000 {
		t.Fatalf("%d pairs", n)
	}
	if n := c.Stats().Visited; n != 90_600 {
		t.Fatalf("%d records visited, want 300 on each side and 90,000 pairs", n)
	}
}

func TestE9DeepLoop(t *testing.T) { // own
	const n = 100_000
	g := newGraph(t, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(0, s) })
	g.step(t, chain(0, n), nil)
	if i := g.Stats().Iterations; len(g.total) != n+1 || i != n+1 {
		t.Fatalf("%d nodes in %d iterations", len(g.total), i)
	}
}

// fan is a chain of n nodes from 1, which all point to node 0.
func fan(n int) []fact {
	edges := chain(1, n)
	for i := 1; i <= n; i++ {
		edges = append(edges, fact{i, 0})
	}
	return edges
}

func TestE15LongHistory(t *testing.T) { // own
	visited := func(n int) int {
		g := newGraph(t, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(1, s) })
		g.step(t, fan(n), nil)
		want(t, g.step(t, nil, []fact{{1, 0}}), nil)
		return g.Stats().Visited
	}
	// The time is measured by BenchmarkLongHistory.
	if a, b := visited(1000), visited(2000); b > 2*a+10 {
		t.Fatalf("%d records visited for 1,000 nodes, %d for 2,000", a, b)
	}
}
