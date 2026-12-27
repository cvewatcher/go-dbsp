package dbsp_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"io"
	"maps"
	"math"
	"slices"
	"testing"

	"github.com/cvewatcher/go-dbsp"
)

func TestV1BudgetIsExact(t *testing.T) { // own
	middle := fact{100, 101}
	g := newGraph(t, closureOf)
	g.step(t, chain(0, 200), nil)
	g.step(t, nil, []fact{middle})
	visited := g.Stats().Visited
	g.step(t, []fact{middle}, nil)

	before := snapshot(t, g.Circuit)
	must(t, g.edges.Delete(middle))
	refused(t, g.Step(context.Background(), visited-1, ""), dbsp.ErrBudget)
	if !maps.Equal(snapshot(t, g.Circuit), before) {
		t.Fatal("the state moved")
	}
	if err := g.Step(context.Background(), visited, ""); err != nil {
		t.Fatal(err)
	}
	if n := len(g.out.Change()); n != 10_100 {
		t.Fatalf("%d pairs change", n)
	}
}

func TestV2EachBudget(t *testing.T) { // own
	g, reference := newGraph(t, closureOf), newGraph(t, closureOf)
	for _, s := range eight[:3] {
		g.step(t, s.insert, s.remove)
		reference.step(t, s.insert, s.remove)
	}
	change := reference.step(t, eight[3].insert, nil)
	before := snapshot(t, g.Circuit)
	must(t, g.edges.Insert(eight[3].insert...))
	for budget := 1; ; budget++ {
		err := g.Step(context.Background(), budget, "")
		if err == nil {
			if budget != reference.Stats().Visited {
				t.Fatalf("done with %d, %+v without a budget", budget, reference.Stats())
			}
			break
		}
		refused(t, err, dbsp.ErrBudget)
		if !maps.Equal(snapshot(t, g.Circuit), before) {
			t.Fatalf("budget %d: the state moved", budget)
		}
	}
	want(t, g.out.Change(), change)
}

func TestV3RefusedThenGoesOn(t *testing.T) { // own
	g := newGraph(t, wins)
	want(t, g.step(t, chain(1, 3), nil), set(2))
	must(t, g.edges.Insert(fact{3, 1}))
	refused(t, g.Step(context.Background(), 10_000, ""), dbsp.ErrBudget)
	want(t, g.out.Change(), set(2)) // the last step done
	must(t, g.Discard())
	want(t, g.step(t, []fact{{3, 4}}, nil), dbsp.ZSet[int]{1: 1, 3: 1, 2: -1})
}

func TestV4PanicThenGoesOn(t *testing.T) { // feldera, own
	calls := 0
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[int](c, "in")
	out := dbsp.NewOutput(dbsp.Distinct(dbsp.Map(in.Stream, func(x int) int {
		if calls++; calls == 3 {
			panic("third")
		}
		return -x
	})), "out")
	mustBuild(t, c)
	must(t, in.Insert(1, 2, 3, 4))
	if v := panics(t, func() { _ = c.Step(context.Background(), enough, "") }); v != "third" {
		t.Fatalf("the panic became %v", v)
	}
	if n := entries(t, c); n != 0 {
		t.Fatalf("%d entries kept", n)
	}
	mustStep(t, c)
	want(t, out.Change(), set(-1, -2, -3, -4))
}

func TestV5OverflowAtTheEnd(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[int](c, "in")
	pairs := dbsp.Join(dbsp.Distinct(in.Stream), in.Stream, func(int) int { return 0 }, func(int) int { return 0 },
		func(x, _ int) int { return x })
	dbsp.NewOutput(dbsp.Integrate(pairs).Named("last"), "out")
	mustBuild(t, c)
	must(t, in.Add(1, math.MaxInt64))
	mustStep(t, c)
	before := snapshot(t, c)
	must(t, in.Add(2, 1))
	refused(t, c.Step(context.Background(), enough, ""), dbsp.ErrOverflow)
	if !maps.Equal(snapshot(t, c), before) {
		t.Fatal("the state moved")
	}
}

// save writes a state as a caller would.
func save(t *testing.T, c *dbsp.Circuit) *bytes.Buffer {
	t.Helper()
	gob.Register(fact{})
	var file bytes.Buffer
	enc := gob.NewEncoder(&file)
	s, err := c.State()
	must(t, err)
	must(t, enc.Encode(s))
	if err := c.Save(func(e dbsp.Entry) error { return enc.Encode(e) }); err != nil {
		t.Fatal(err)
	}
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

func TestV6Halfway(t *testing.T) { // feldera
	g := newGraph(t, closureOf)
	for _, s := range eight[:4] {
		g.step(t, s.insert, s.remove)
	}
	restored := newGraph(t, closureOf)
	if err := load(restored.Circuit, save(t, g.Circuit)); err != nil {
		t.Fatal(err)
	}
	for _, s := range eight[4:] {
		want(t, restored.step(t, s.insert, s.remove), g.step(t, s.insert, s.remove))
	}
}

func TestV7TwoWaysToOneState(t *testing.T) { // own
	a, b := newGraph(t, closureOf), newGraph(t, closureOf)
	a.step(t, chain(0, 5), nil)
	b.step(t, append(chain(0, 6), fact{5, 0}, fact{2, 2}), nil)
	b.step(t, nil, []fact{{5, 0}})
	b.step(t, nil, []fact{{5, 6}, {2, 2}})
	if x, y := snapshot(t, a.Circuit), snapshot(t, b.Circuit); !maps.Equal(x, y) {
		t.Fatalf("%v and %v", x, y)
	}
}

func TestV8StateOfAnother(t *testing.T) { // feldera, own
	g := newGraph(t, closureOf)
	g.step(t, chain(0, 3), nil)
	state, err := g.State()
	must(t, err)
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
			refused(t, other.Load(state, reader(saved)), dbsp.ErrState)
			if !maps.Equal(snapshot(t, other.Circuit), before) {
				t.Fatal("the state moved")
			}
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
			refused(t, g.Load(state, x.read), x.kind)
			if !maps.Equal(snapshot(t, g.Circuit), saved) {
				t.Fatal("the state moved")
			}
		})
	}
	panics(t, func() { _ = g.Load(state, func() (dbsp.Entry, error) { panic("mine") }) })
	refused(t, g.Save(func(dbsp.Entry) error { return broken }), broken)
	want(t, g.step(t, []fact{{3, 4}}, nil), set(fact{0, 4}, fact{1, 4}, fact{2, 4}, fact{3, 4}))
}

func TestV8NotItself(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[float64](c, "in")
	key := func(x float64) float64 { return 0 * x } // NaN for an infinity
	dbsp.Join(in.Stream, in.Stream, key, key, func(x, _ float64) float64 { return x })
	mustBuild(t, c)
	s, err := c.State()
	must(t, err)
	s.Entries = 1
	for operator, record := range []float64{math.NaN(), math.Inf(1)} {
		sent := false
		refused(t, c.Load(s, func() (dbsp.Entry, error) {
			if sent {
				return dbsp.Entry{}, io.EOF
			}
			sent = true
			return dbsp.Entry{Operator: operator, Record: record, Weight: 1}, nil
		}), dbsp.ErrRecord)
	}
}

func TestV9Replay(t *testing.T) { // own
	marks := []string{"1", "2", "3", "4", "5", "6", "7"}
	g := newGraph(t, closureOf)
	var file *bytes.Buffer
	var later []dbsp.ZSet[fact]
	for i, mark := range marks {
		must(t, g.edges.Insert(eight[i].insert...))
		must(t, g.edges.Delete(eight[i].remove...))
		if err := g.Step(context.Background(), enough, mark); err != nil {
			t.Fatal(err)
		}
		if mark == "4" {
			file = save(t, g.Circuit)
		} else if file != nil {
			later = append(later, g.out.Change())
		}
	}

	must(t, g.edges.Insert(fact{9, 9})) // waits, and goes with the state that it was meant for
	if err := load(g.Circuit, file); err != nil {
		t.Fatal(err)
	}
	if g.Mark() != "4" {
		t.Fatalf("loaded at mark %q", g.Mark())
	}
	want(t, g.out.Change(), nil)
	for i, mark := range marks[4:] {
		must(t, g.edges.Insert(eight[i+4].insert...))
		must(t, g.edges.Delete(eight[i+4].remove...))
		if err := g.Step(context.Background(), enough, mark); err != nil {
			t.Fatal(err)
		}
		want(t, g.out.Change(), later[i])
		if g.Mark() != mark {
			t.Fatalf("got mark %q, want %q", g.Mark(), mark)
		}
	}
}

func TestV10WholeSet(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[string](c, "in")
	out := dbsp.NewOutput(in.Stream, "out")
	mustBuild(t, c)
	must(t, in.Insert("a", "b"))
	mustStep(t, c)
	must(t, in.Insert("z")) // replaced as well, though it only waits
	must(t, in.Replace(slices.Values([]string{"b", "c", "c"})))
	mustStep(t, c)
	want(t, out.Change(), dbsp.ZSet[string]{"a": -1, "c": 1})
	if n := c.Stats().Visited; n != 4 {
		t.Fatalf("%d records visited, want a and c, read and given", n)
	}
}

func TestV11SameOrEmptySet(t *testing.T) { // own
	g := newGraph(t, closureOf)
	edges := chain(0, 4)
	g.step(t, edges, nil)
	for range 2 {
		must(t, g.edges.Replace(slices.Values(edges)))
		want(t, g.step(t, nil, nil), nil)
		if n := g.Stats().Visited; n != 0 {
			t.Fatalf("%d records visited for nothing", n)
		}
	}
	must(t, g.edges.Replace(slices.Values([]fact(nil))))
	g.step(t, nil, nil)
	if n := entries(t, g.Circuit); len(g.total) != 0 || n != 0 {
		t.Fatalf("%d pairs and %d entries are left", len(g.total), n)
	}
}

// Q3: Go visits its maps in another order each time. The work and the results
// must not depend on it.
func TestSameWorkEachTime(t *testing.T) {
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
		} else if !slices.Equal(all, first) {
			t.Fatalf("run %d: %v, then %v", run, first, all)
		}
	}
}
