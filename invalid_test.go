package dbsp_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/cvewatcher/go-dbsp"
)

func refused(t *testing.T, err, kind error, mentions ...string) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Fatalf("got %v, want %v", err, kind)
	}
	for _, m := range mentions {
		if !strings.Contains(err.Error(), m) {
			t.Fatalf("%q does not mention %q", err, m)
		}
	}
}

func panics(t *testing.T, f func()) (value any) {
	t.Helper()
	defer func() {
		if value = recover(); value == nil {
			t.Fatal("did not panic")
		}
	}()
	f()
	return nil
}

func same(s string) string { return s }

// Cases X2 to X6: all own, but the undefined variable (l7mp) and the nil function
// (feldera).
func TestXConstruction(t *testing.T) {
	type stream = dbsp.Stream[string]
	other := dbsp.NewCircuit()
	foreign := dbsp.NewInput[string](other, "foreign")

	for name, x := range map[string]struct {
		build    func(c *dbsp.Circuit, in *stream)
		mentions []string
	}{
		"X2 stream of another circuit": {func(_ *dbsp.Circuit, in *stream) {
			dbsp.Plus(in, foreign.Stream).Named("mixed")
		}, []string{"plus", `input "foreign"`}},
		"X3 stream of a loop not returned": {func(c *dbsp.Circuit, in *stream) {
			var inside *stream
			dbsp.Loop(c, func(l *dbsp.LoopBody) *stream {
				v := dbsp.NewVariable[string](l, "v")
				inside = dbsp.Map(v.Stream, same).Named("inside")
				v.Define(dbsp.Plus(in, inside))
				return v.Result()
			})
			dbsp.NewOutput(inside, "out")
		}, []string{`output`, `map "inside"`}},
		"X3 variable returned instead of its result": {func(c *dbsp.Circuit, in *stream) {
			dbsp.NewOutput(dbsp.Loop(c, func(l *dbsp.LoopBody) *stream {
				v := dbsp.NewVariable[string](l, "v")
				v.Define(in)
				return v.Stream
			}), "out")
		}, []string{`output`, `variable "v"`}},
		"X3 result read in its loop": {func(c *dbsp.Circuit, in *stream) {
			dbsp.Loop(c, func(l *dbsp.LoopBody) *stream {
				v := dbsp.NewVariable[string](l, "v")
				v.Define(dbsp.Plus(in, v.Result()))
				return v.Result()
			})
		}, []string{"plus", `result "v"`}},
		"X4 variable without definition": {func(c *dbsp.Circuit, _ *stream) {
			dbsp.Loop(c, func(l *dbsp.LoopBody) *stream { return dbsp.NewVariable[string](l, "v").Result() })
		}, []string{`variable "v"`}},
		"X4 variable defined twice": {func(c *dbsp.Circuit, in *stream) {
			dbsp.Loop(c, func(l *dbsp.LoopBody) *stream {
				v := dbsp.NewVariable[string](l, "v")
				v.Define(in)
				v.Define(in)
				return v.Result()
			})
		}, []string{`variable "v"`, "twice"}},
		"X4 variable defined after its loop": {func(c *dbsp.Circuit, in *stream) {
			var v *dbsp.Variable[string]
			dbsp.Loop(c, func(l *dbsp.LoopBody) *stream {
				v = dbsp.NewVariable[string](l, "v")
				return v.Result()
			})
			v.Define(in)
		}, []string{`variable "v"`}},
		"X4 variable declared after its loop": {func(c *dbsp.Circuit, _ *stream) {
			var body *dbsp.LoopBody
			dbsp.Loop(c, func(l *dbsp.LoopBody) int { body = l; return 0 })
			dbsp.NewVariable[string](body, "v")
		}, []string{`variable "v"`}},
		"X5 loop in a loop": {func(c *dbsp.Circuit, _ *stream) {
			dbsp.Loop(c, func(*dbsp.LoopBody) int {
				return dbsp.Loop(c, func(*dbsp.LoopBody) int { return 0 })
			})
		}, []string{"loop"}},
		"X5 delay in a loop":     {inLoop(func(s *stream) { dbsp.Delay(s) }), []string{"delay"}},
		"X5 integrate in a loop": {inLoop(func(s *stream) { dbsp.Integrate(s) }), []string{"integrate"}},
		"X5 reduce in a loop":    {inLoop(func(s *stream) { dbsp.Reduce(s, same, dbsp.Count[string]) }), []string{"reduce"}},
		"X5 output in a loop":    {inLoop(func(s *stream) { dbsp.NewOutput(s, "out") }), []string{`output`}},
		"X5 input in a loop": {inLoop(func(s *stream) { dbsp.NewInput[string](s.Circuit(), "late") }),
			[]string{`input`}},
		"X5 set input in a loop": {inLoop(func(s *stream) { dbsp.NewSetInput[string](s.Circuit(), "late") }),
			[]string{`setinput`}},
		"X5 build in a loop": {inLoop(func(s *stream) { _ = s.Circuit().Build() }), []string{"loop"}},
		"X6 nil in map":      {func(_ *dbsp.Circuit, in *stream) { dbsp.Map[string, string](in, nil) }, []string{"map", "nil"}},
		"X6 nil in filter":   {func(_ *dbsp.Circuit, in *stream) { dbsp.Filter(in, nil) }, []string{"filter", "nil"}},
		"X6 nil in flatmap":  {func(_ *dbsp.Circuit, in *stream) { dbsp.FlatMap[string, string](in, nil) }, []string{"flatmap", "nil"}},
		"X6 nil in join": {func(_ *dbsp.Circuit, in *stream) {
			dbsp.Join[string, string, string, string](in, in, same, same, nil)
		}, []string{"join", "nil"}},
		"X6 nil in antijoin": {func(_ *dbsp.Circuit, in *stream) { dbsp.AntiJoin(in, in, same, nil) }, []string{"antijoin", "nil"}},
		"X6 nil in reduce": {func(_ *dbsp.Circuit, in *stream) {
			dbsp.Reduce[string, string, string](in, same, nil)
		}, []string{"reduce", "nil"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := dbsp.NewCircuit()
			x.build(c, dbsp.NewInput[string](c, "in").Stream)
			err := c.Build()
			refused(t, err, dbsp.ErrBuild, x.mentions...)
			// X7: a step after the construction failed
			refused(t, c.Step(context.Background(), enough, ""), dbsp.ErrBuild)
		})
	}
	refused(t, other.Build(), dbsp.ErrBuild, `input "foreign"`) // both circuits know
}

func inLoop(add func(*dbsp.Stream[string])) func(*dbsp.Circuit, *dbsp.Stream[string]) {
	return func(c *dbsp.Circuit, in *dbsp.Stream[string]) {
		dbsp.Loop(c, func(l *dbsp.LoopBody) int {
			v := dbsp.NewVariable[string](l, "v")
			v.Define(in)
			add(v.Stream)
			return 0
		})
	}
}

func TestX6OperatorAfterBuild(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	mustBuild(t, c)
	dbsp.Map(in.Stream, same).Named("late")
	refused(t, c.Build(), dbsp.ErrBuild, "map")
	refused(t, c.Step(context.Background(), enough, ""), dbsp.ErrBuild)
}

func TestX7StepTooEarly(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	facts := dbsp.NewSetInput[string](c, "facts")
	out := dbsp.NewOutput(in.Stream, "out")
	refused(t, c.Step(context.Background(), enough, ""), dbsp.ErrNotReady)
	refused(t, c.Save(nil), dbsp.ErrNotReady)
	refused(t, c.Load(dbsp.State{}, nil), dbsp.ErrNotReady)
	refused(t, in.Add("a", 1), dbsp.ErrNotReady)
	refused(t, in.AddAll(set("a")), dbsp.ErrNotReady)
	refused(t, facts.Insert("a"), dbsp.ErrNotReady)
	refused(t, facts.Delete("a"), dbsp.ErrNotReady)
	refused(t, facts.Replace(nil), dbsp.ErrNotReady)
	refused(t, c.Discard(), dbsp.ErrNotReady)
	_, err := c.State()
	refused(t, err, dbsp.ErrNotReady)
	want(t, out.Change(), nil)
	mustBuild(t, c)
	refused(t, c.Step(context.Background(), 0, ""), dbsp.ErrBudget)
	refused(t, c.Step(context.Background(), -1, ""), dbsp.ErrBudget)
	mustStep(t, c)
}

func TestX8Overflow(t *testing.T) { // specification of Go, feldera
	const most = math.MaxInt64
	type (
		stream = dbsp.Stream[string]
		inputs = [2]*dbsp.Input[string]
	)
	constant := func(string) string { return "all" }
	for name, x := range map[string]struct {
		build func(a, b *stream) *stream
		steps []func(in inputs) error
	}{
		"sum of two steps": {
			func(a, _ *stream) *stream { return dbsp.Distinct(a) },
			[]func(inputs) error{func(in inputs) error { return in[0].Add("x", most) }, func(in inputs) error { return in[0].Add("x", 1) }},
		},
		"sum of two steps, below": {
			func(a, _ *stream) *stream { return dbsp.Integrate(a) },
			[]func(inputs) error{func(in inputs) error { return in[0].Add("x", -most) }, func(in inputs) error { return in[0].Add("x", -1) }},
		},
		"sum of two streams": {
			func(a, b *stream) *stream { return dbsp.Plus(a, b) },
			[]func(inputs) error{func(in inputs) error { return errors.Join(in[0].Add("x", most), in[1].Add("x", 1)) }},
		},
		"records that meet": {
			func(a, _ *stream) *stream { return dbsp.Map(a, constant) },
			[]func(inputs) error{func(in inputs) error { return errors.Join(in[0].Add("x", most), in[0].Add("y", 1)) }},
		},
		"product": {
			func(a, b *stream) *stream {
				return dbsp.Join(a, b, same, same, func(a, _ string) string { return a })
			},
			[]func(inputs) error{func(in inputs) error { return errors.Join(in[0].Add("x", 1<<32), in[1].Add("x", -1<<32)) }},
		},
		"count": {
			func(a, _ *stream) *stream {
				return dbsp.Map(dbsp.Reduce(a, constant, dbsp.Count[string]),
					func(g dbsp.Group[string, int64]) string { return g.Key })
			},
			[]func(inputs) error{func(in inputs) error { return errors.Join(in[0].Add("x", most), in[0].Add("y", 1)) }},
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := dbsp.NewCircuit()
			in := inputs{dbsp.NewInput[string](c, "a"), dbsp.NewInput[string](c, "b")}
			dbsp.NewOutput(x.build(in[0].Stream, in[1].Stream), "out")
			mustBuild(t, c)
			for i, s := range x.steps {
				must(t, s(in))
				if i < len(x.steps)-1 {
					mustStep(t, c)
				}
			}
			before := snapshot(t, c)
			err := c.Step(context.Background(), enough, "")
			refused(t, err, dbsp.ErrOverflow)
			if strings.Contains(err.Error(), "\"x\"") {
				t.Fatalf("%q shows a record", err)
			}
			if len(snapshot(t, c)) != len(before) {
				t.Fatal("the state moved")
			}
			must(t, c.Discard())
			mustStep(t, c)
		})
	}
}

// What cannot be is refused where it is given, and what waited stays.
func TestX8OverflowAtTheInput(t *testing.T) { // own
	const most = math.MaxInt64
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	out := dbsp.NewOutput(in.Stream, "out")
	mustBuild(t, c)
	must(t, in.Add("x", most))
	refused(t, in.Add("x", 1), dbsp.ErrOverflow, `input "in"`)
	refused(t, in.Add("y", math.MinInt64), dbsp.ErrOverflow, `input "in"`)
	refused(t, in.AddAll(dbsp.ZSet[string]{"x": 1, "y": 1, "z": 1}), dbsp.ErrOverflow, `input "in"`)
	mustStep(t, c)
	want(t, out.Change(), dbsp.ZSet[string]{"x": most})

	z := dbsp.ZSet[string]{"x": most}
	refused(t, z.Add("x", 1), dbsp.ErrOverflow)
	refused(t, z.AddAll(dbsp.ZSet[string]{"x": 1, "y": 1, "z": 1}), dbsp.ErrOverflow)
	want(t, z, dbsp.ZSet[string]{"x": most})
	_, err := dbsp.ZSet[string]{"x": math.MinInt64}.Negate()
	refused(t, err, dbsp.ErrOverflow)
}

func TestX9NotItself(t *testing.T) { // specification of Go
	nan := math.NaN()
	c := dbsp.NewCircuit()
	weights, facts := dbsp.NewInput[float64](c, "weights"), dbsp.NewSetInput[float64](c, "facts")
	log := dbsp.Map(facts.Stream, math.Log).Named("log")
	dbsp.NewOutput(log, "out")
	key := func(x float64) float64 { return 0 * x } // NaN for an infinity
	dbsp.NewOutput(dbsp.Join(weights.Stream, weights.Stream, key, key, func(x, _ float64) float64 { return x }), "joined")
	mustBuild(t, c)

	for range 2 {
		refused(t, weights.Add(nan, 1), dbsp.ErrRecord, `input "weights"`)
		refused(t, weights.AddAll(dbsp.ZSet[float64]{1: 1, nan: 1}), dbsp.ErrRecord, `input "weights"`)
		refused(t, facts.Insert(1, nan), dbsp.ErrRecord, `setinput "facts"`)
		refused(t, facts.Delete(nan), dbsp.ErrRecord, `setinput "facts"`)
		refused(t, facts.Replace(slices.Values([]float64{1, nan})), dbsp.ErrRecord, `setinput "facts"`)
		mustStep(t, c)
		if n := entries(t, c); n != 0 {
			t.Fatalf("%d entries kept", n)
		}
	}

	for mentions, give := range map[string]func() error{
		`map "log"`: func() error { return facts.Insert(-1) },
		"join":      func() error { return weights.Add(math.Inf(1), 1) },
	} {
		must(t, give())
		for range 2 { // the change waits, and is refused again
			refused(t, c.Step(context.Background(), enough, ""), dbsp.ErrRecord, mentions)
		}
		must(t, c.Discard())
		mustStep(t, c)
		if n := entries(t, c); n != 0 {
			t.Fatalf("%d entries kept", n)
		}
	}
	refused(t, dbsp.ZSet[float64]{}.Add(nan, 1), dbsp.ErrRecord)
}

// Go panics for a value that it cannot compare: this is an error here.
func TestX9NotComparable(t *testing.T) { // specification of Go
	c := dbsp.NewCircuit()
	in, facts := dbsp.NewInput[any](c, "in"), dbsp.NewSetInput[any](c, "facts")
	boxed := dbsp.Map(facts.Stream, func(x any) any {
		if x == "slice" {
			return []int{1}
		}
		return x
	}).Named("boxed")
	out := dbsp.NewOutput(dbsp.Plus(in.Stream, boxed), "out")
	mustBuild(t, c)
	refused(t, in.Add([]int{1}, 1), dbsp.ErrRecord)
	refused(t, facts.Insert("a", []int{1}), dbsp.ErrRecord)
	must(t, facts.Insert("a", "slice"))
	refused(t, c.Step(context.Background(), enough, ""), dbsp.ErrRecord, `map "boxed"`)
	must(t, c.Discard())
	must(t, in.Add("b", 1))
	mustStep(t, c)
	want(t, out.Change(), dbsp.ZSet[any]{"b": 1})
}

func TestX10Cancelled(t *testing.T) { // own
	g := newGraph(t, closureOf)
	must(t, g.edges.Insert(fact{1, 2}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	refused(t, g.Step(ctx, enough, ""), context.Canceled)
	g.step(t, nil, nil)
	want(t, g.total, set(fact{1, 2}))

	// Cancelled by a function of the caller, at its first record.
	c := dbsp.NewCircuit()
	ctx, cancel = context.WithCancel(context.Background())
	in := dbsp.NewSetInput[int](c, "in")
	out := dbsp.NewOutput(dbsp.Map(in.Stream, func(x int) int { cancel(); return x }), "out")
	mustBuild(t, c)
	for i := range 10_000 {
		must(t, in.Insert(i))
	}
	refused(t, c.Step(ctx, enough, ""), context.Canceled, "map")
	if n := entries(t, c); n != 0 {
		t.Fatalf("%d entries kept", n)
	}
	mustStep(t, c)
	if n := len(out.Change()); n != 10_000 {
		t.Fatalf("%d records", n)
	}
}

// wins gives win(x) if move(x, y) and not win(y).
func wins(moves *dbsp.Stream[fact]) *dbsp.Stream[int] {
	return dbsp.Loop(moves.Circuit(), func(l *dbsp.LoopBody) *dbsp.Stream[int] {
		win := dbsp.NewVariable[int](l, "win")
		win.Define(dbsp.Map(dbsp.AntiJoin(moves, win.Stream, byB, func(x int) int { return x }), byA))
		return win.Result()
	})
}

func TestX11NeverSettles(t *testing.T) { // own
	for name, moves := range map[string][]fact{
		"itself":     {{1, 1}},
		"face":       {{1, 2}, {2, 1}},
		"odd cycle":  {{1, 2}, {2, 3}, {3, 1}},
		"with other": {{1, 1}, {4, 5}},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraph(t, wins)
			must(t, g.edges.Insert(moves...))
			refused(t, g.Step(context.Background(), 10_000, ""), dbsp.ErrBudget)
			must(t, g.Discard())
			want(t, g.step(t, chain(1, 3), nil), set(2))
		})
	}

	counter := func(s *dbsp.Stream[fact]) *dbsp.Stream[int] {
		return dbsp.Loop(s.Circuit(), func(l *dbsp.LoopBody) *dbsp.Stream[int] {
			n := dbsp.NewVariable[int](l, "n")
			n.Define(dbsp.Plus(dbsp.Map(s, byA), dbsp.Map(n.Stream, func(x int) int { return x + 1 })))
			return n.Result()
		})
	}
	g := newGraph(t, counter)
	must(t, g.edges.Insert(fact{1, 1}))
	refused(t, g.Step(context.Background(), 10_000, ""), dbsp.ErrBudget)
	must(t, g.Discard())
	want(t, g.step(t, nil, nil), nil)
}

func TestX12CalledBack(t *testing.T) { // feldera, own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[int](c, "in")
	var inner func()
	out := dbsp.NewOutput(dbsp.Distinct(dbsp.Map(in.Stream, func(x int) int { inner(); return x })), "out")
	mustBuild(t, c)

	calls := 0
	inner = func() {
		calls++
		refused(t, c.Step(context.Background(), enough, ""), dbsp.ErrNotReady)
		refused(t, c.Save(nil), dbsp.ErrNotReady)
		refused(t, c.Load(dbsp.State{}, nil), dbsp.ErrNotReady)
	}
	must(t, in.Add(1, 1))
	mustStep(t, c) // the outer step goes on
	want(t, out.Change(), set(1))
	if calls != 1 {
		t.Fatal("not called back")
	}

	inner = func() {
		refused(t, in.Add(9, 1), dbsp.ErrNotReady)
		refused(t, c.Discard(), dbsp.ErrNotReady)
		_, err := c.State()
		refused(t, err, dbsp.ErrNotReady)
		want(t, out.Change(), set(1)) // still that of the last step done
	}
	must(t, in.Add(2, 1))
	mustStep(t, c)
	want(t, out.Change(), set(2))
}

// A function of the caller that has an error to give, gives it.
func TestErrorOfReduce(t *testing.T) { // own
	mine := errors.New("mine")
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[int](c, "in")
	out := dbsp.NewOutput(dbsp.Reduce(in.Stream, func(int) int { return 0 }, func(z dbsp.ZSet[int]) (int, bool, error) {
		if z[13] > 0 {
			return 0, false, mine
		}
		return len(z), true, nil
	}).Named("size"), "out")
	mustBuild(t, c)
	must(t, in.Add(13, 1))
	refused(t, c.Step(context.Background(), enough, ""), mine, `reduce "size"`)
	if n := entries(t, c); n != 0 {
		t.Fatalf("%d entries kept", n)
	}
	must(t, in.Add(13, -1))
	must(t, in.Add(1, 1))
	mustStep(t, c)
	want(t, out.Change(), set(dbsp.Group[int, int]{Key: 0, Result: 1}))
}

func TestX15DenyEachOther(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[string](c, "in")
	id := same
	r := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[string] {
		x, y := dbsp.NewVariable[string](l, "x"), dbsp.NewVariable[string](l, "y")
		x.Define(dbsp.AntiJoin(in.Stream, y.Stream, id, id))
		y.Define(dbsp.AntiJoin(in.Stream, x.Stream, id, id))
		return x.Result()
	})
	dbsp.NewOutput(r, "x")
	mustBuild(t, c)
	must(t, in.Insert("a"))
	refused(t, c.Step(context.Background(), 10_000, ""), dbsp.ErrBudget)
}
