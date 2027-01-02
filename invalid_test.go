package dbsp_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
)

func same(s string) string { return s }

// Cases X2 to X6: all own, but the undefined variable (l7mp) and the nil function
// (feldera).
func Test_U_XConstruction(t *testing.T) {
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
			require.ErrorIs(t, err, dbsp.ErrBuild)
			for _, m := range x.mentions {
				require.ErrorContains(t, err, m)
			}
			// X7: a step after the construction failed
			require.ErrorIs(t, c.Step(t.Context(), enough, ""), dbsp.ErrBuild)
		})
	}
	err := other.Build()
	require.ErrorIs(t, err, dbsp.ErrBuild)
	require.ErrorContains(t, err, `input "foreign"`) // both circuits know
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

func Test_U_X6_OperatorAfterBuild(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	require.NoError(t, c.Build())
	dbsp.Map(in.Stream, same).Named("late")
	err := c.Build()
	require.ErrorIs(t, err, dbsp.ErrBuild)
	require.ErrorContains(t, err, "map")
	require.ErrorIs(t, c.Step(t.Context(), enough, ""), dbsp.ErrBuild)
}

func Test_U_X7_StepTooEarly(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	facts := dbsp.NewSetInput[string](c, "facts")
	out := dbsp.NewOutput(in.Stream, "out")
	require.ErrorIs(t, c.Step(t.Context(), enough, ""), dbsp.ErrNotReady)
	require.ErrorIs(t, c.Save(nil), dbsp.ErrNotReady)
	require.ErrorIs(t, c.Load(dbsp.State{}, nil), dbsp.ErrNotReady)
	require.ErrorIs(t, in.Add("a", 1), dbsp.ErrNotReady)
	require.ErrorIs(t, in.AddAll(set("a")), dbsp.ErrNotReady)
	require.ErrorIs(t, facts.Insert("a"), dbsp.ErrNotReady)
	require.ErrorIs(t, facts.Delete("a"), dbsp.ErrNotReady)
	require.ErrorIs(t, facts.Replace(nil), dbsp.ErrNotReady)
	require.ErrorIs(t, c.Discard(), dbsp.ErrNotReady)
	_, err := c.State()
	require.ErrorIs(t, err, dbsp.ErrNotReady)
	require.Empty(t, out.Change())
	require.NoError(t, c.Build())
	require.ErrorIs(t, c.Step(t.Context(), 0, ""), dbsp.ErrBudget)
	require.ErrorIs(t, c.Step(t.Context(), -1, ""), dbsp.ErrBudget)
	require.NoError(t, c.Step(t.Context(), enough, ""))
}

func Test_U_X8_Overflow(t *testing.T) { // specification of Go, feldera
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
			require.NoError(t, c.Build())
			for i, s := range x.steps {
				require.NoError(t, s(in))
				if i < len(x.steps)-1 {
					require.NoError(t, c.Step(t.Context(), enough, ""))
				}
			}
			before := snapshot(t, c)
			err := c.Step(t.Context(), enough, "")
			require.ErrorIs(t, err, dbsp.ErrOverflow)
			require.NotContains(t, err.Error(), `"x"`, "shows a record")
			require.Equal(t, before, snapshot(t, c), "the state moved")
			require.NoError(t, c.Discard())
			require.NoError(t, c.Step(t.Context(), enough, ""))
		})
	}
}

// What cannot be is refused where it is given, and what waited stays.
func Test_U_X8_OverflowAtTheInput(t *testing.T) { // own
	const most = math.MaxInt64
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	out := dbsp.NewOutput(in.Stream, "out")
	require.NoError(t, c.Build())
	require.NoError(t, in.Add("x", most))
	err := in.Add("x", 1)
	require.ErrorIs(t, err, dbsp.ErrOverflow)
	require.ErrorContains(t, err, `input "in"`)
	err = in.Add("y", math.MinInt64)
	require.ErrorIs(t, err, dbsp.ErrOverflow)
	require.ErrorContains(t, err, `input "in"`)
	err = in.AddAll(dbsp.ZSet[string]{"x": 1, "y": 1, "z": 1})
	require.ErrorIs(t, err, dbsp.ErrOverflow)
	require.ErrorContains(t, err, `input "in"`)
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, dbsp.ZSet[string]{"x": most}, out.Change())

	z := dbsp.ZSet[string]{"x": most}
	require.ErrorIs(t, z.Add("x", 1), dbsp.ErrOverflow)
	require.ErrorIs(t, z.AddAll(dbsp.ZSet[string]{"x": 1, "y": 1, "z": 1}), dbsp.ErrOverflow)
	require.Equal(t, dbsp.ZSet[string]{"x": most}, z)
	_, err = dbsp.ZSet[string]{"x": math.MinInt64}.Negate()
	require.ErrorIs(t, err, dbsp.ErrOverflow)
}

func Test_U_X9_NotItself(t *testing.T) { // specification of Go
	nan := math.NaN()
	c := dbsp.NewCircuit()
	weights, facts := dbsp.NewInput[float64](c, "weights"), dbsp.NewSetInput[float64](c, "facts")
	log := dbsp.Map(facts.Stream, math.Log).Named("log")
	dbsp.NewOutput(log, "out")
	key := func(x float64) float64 { return 0 * x } // NaN for an infinity
	dbsp.NewOutput(dbsp.Join(weights.Stream, weights.Stream, key, key, func(x, _ float64) float64 { return x }), "joined")
	require.NoError(t, c.Build())

	for range 2 {
		err := weights.Add(nan, 1)
		require.ErrorIs(t, err, dbsp.ErrRecord)
		require.ErrorContains(t, err, `input "weights"`)
		err = weights.AddAll(dbsp.ZSet[float64]{1: 1, nan: 1})
		require.ErrorIs(t, err, dbsp.ErrRecord)
		require.ErrorContains(t, err, `input "weights"`)
		err = facts.Insert(1, nan)
		require.ErrorIs(t, err, dbsp.ErrRecord)
		require.ErrorContains(t, err, `setinput "facts"`)
		err = facts.Delete(nan)
		require.ErrorIs(t, err, dbsp.ErrRecord)
		require.ErrorContains(t, err, `setinput "facts"`)
		err = facts.Replace(slices.Values([]float64{1, nan}))
		require.ErrorIs(t, err, dbsp.ErrRecord)
		require.ErrorContains(t, err, `setinput "facts"`)
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.Zero(t, entries(t, c))
	}

	for mentions, give := range map[string]func() error{
		`map "log"`: func() error { return facts.Insert(-1) },
		"join":      func() error { return weights.Add(math.Inf(1), 1) },
	} {
		require.NoError(t, give())
		for range 2 { // the change waits, and is refused again
			err := c.Step(t.Context(), enough, "")
			require.ErrorIs(t, err, dbsp.ErrRecord)
			require.ErrorContains(t, err, mentions)
		}
		require.NoError(t, c.Discard())
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.Zero(t, entries(t, c))
	}
	require.ErrorIs(t, dbsp.ZSet[float64]{}.Add(nan, 1), dbsp.ErrRecord)
}

// Go panics for a value that it cannot compare: this is an error here.
func Test_U_X9_NotComparable(t *testing.T) { // specification of Go
	c := dbsp.NewCircuit()
	in, facts := dbsp.NewInput[any](c, "in"), dbsp.NewSetInput[any](c, "facts")
	boxed := dbsp.Map(facts.Stream, func(x any) any {
		if x == "slice" {
			return []int{1}
		}
		return x
	}).Named("boxed")
	out := dbsp.NewOutput(dbsp.Plus(in.Stream, boxed), "out")
	require.NoError(t, c.Build())
	require.ErrorIs(t, in.Add([]int{1}, 1), dbsp.ErrRecord)
	require.ErrorIs(t, facts.Insert("a", []int{1}), dbsp.ErrRecord)
	require.NoError(t, facts.Insert("a", "slice"))
	err := c.Step(t.Context(), enough, "")
	require.ErrorIs(t, err, dbsp.ErrRecord)
	require.ErrorContains(t, err, `map "boxed"`)
	require.NoError(t, c.Discard())
	require.NoError(t, in.Add("b", 1))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, dbsp.ZSet[any]{"b": 1}, out.Change())
}

func Test_U_X10_Cancelled(t *testing.T) { // own
	g := newGraph(t, closureOf)
	require.NoError(t, g.edges.Insert(fact{1, 2}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, g.Step(ctx, enough, ""), context.Canceled)
	g.step(t, nil, nil)
	require.Equal(t, set(fact{1, 2}), g.total)

	// Cancelled by a function of the caller, at its first record.
	c := dbsp.NewCircuit()
	ctx, cancel = context.WithCancel(t.Context())
	in := dbsp.NewSetInput[int](c, "in")
	out := dbsp.NewOutput(dbsp.Map(in.Stream, func(x int) int { cancel(); return x }), "out")
	require.NoError(t, c.Build())
	for i := range 10_000 {
		require.NoError(t, in.Insert(i))
	}
	err := c.Step(ctx, enough, "")
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "map")
	require.Zero(t, entries(t, c))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Len(t, out.Change(), 10_000)
}

// wins gives win(x) if move(x, y) and not win(y).
func wins(moves *dbsp.Stream[fact]) *dbsp.Stream[int] {
	return dbsp.Loop(moves.Circuit(), func(l *dbsp.LoopBody) *dbsp.Stream[int] {
		win := dbsp.NewVariable[int](l, "win")
		win.Define(dbsp.Map(dbsp.AntiJoin(moves, win.Stream, byB, func(x int) int { return x }), byA))
		return win.Result()
	})
}

func Test_U_X11_NeverSettles(t *testing.T) { // own
	for name, moves := range map[string][]fact{
		"itself":     {{1, 1}},
		"face":       {{1, 2}, {2, 1}},
		"odd cycle":  {{1, 2}, {2, 3}, {3, 1}},
		"with other": {{1, 1}, {4, 5}},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraph(t, wins)
			require.NoError(t, g.edges.Insert(moves...))
			require.ErrorIs(t, g.Step(t.Context(), 10_000, ""), dbsp.ErrBudget)
			require.NoError(t, g.Discard())
			require.Equal(t, set(2), g.step(t, chain(1, 3), nil))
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
	require.NoError(t, g.edges.Insert(fact{1, 1}))
	require.ErrorIs(t, g.Step(t.Context(), 10_000, ""), dbsp.ErrBudget)
	require.NoError(t, g.Discard())
	require.Empty(t, g.step(t, nil, nil))
}

func Test_U_X12_CalledBack(t *testing.T) { // feldera, own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[int](c, "in")
	var inner func()
	out := dbsp.NewOutput(dbsp.Distinct(dbsp.Map(in.Stream, func(x int) int { inner(); return x })), "out")
	require.NoError(t, c.Build())

	calls := 0
	inner = func() {
		calls++
		require.ErrorIs(t, c.Step(t.Context(), enough, ""), dbsp.ErrNotReady)
		require.ErrorIs(t, c.Save(nil), dbsp.ErrNotReady)
		require.ErrorIs(t, c.Load(dbsp.State{}, nil), dbsp.ErrNotReady)
	}
	require.NoError(t, in.Add(1, 1))
	require.NoError(t, c.Step(t.Context(), enough, "")) // the outer step goes on
	require.Equal(t, set(1), out.Change())
	require.Equal(t, 1, calls)

	inner = func() {
		require.ErrorIs(t, in.Add(9, 1), dbsp.ErrNotReady)
		require.ErrorIs(t, c.Discard(), dbsp.ErrNotReady)
		_, err := c.State()
		require.ErrorIs(t, err, dbsp.ErrNotReady)
		require.Equal(t, set(1), out.Change()) // still that of the last step done
	}
	require.NoError(t, in.Add(2, 1))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(2), out.Change())
}

// A function of the caller that has an error to give, gives it.
func Test_U_ErrorOfReduce(t *testing.T) { // own
	mine := errors.New("mine")
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[int](c, "in")
	out := dbsp.NewOutput(dbsp.Reduce(in.Stream, func(int) int { return 0 }, func(z dbsp.ZSet[int]) (int, bool, error) {
		if z[13] > 0 {
			return 0, false, mine
		}
		return len(z), true, nil
	}).Named("size"), "out")
	require.NoError(t, c.Build())
	require.NoError(t, in.Add(13, 1))
	err := c.Step(t.Context(), enough, "")
	require.ErrorIs(t, err, mine)
	require.ErrorContains(t, err, `reduce "size"`)
	require.Zero(t, entries(t, c))
	require.NoError(t, in.Add(13, -1))
	require.NoError(t, in.Add(1, 1))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(dbsp.Group[int, int]{Key: 0, Result: 1}), out.Change())
}

func Test_U_X15_DenyEachOther(t *testing.T) { // own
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
	require.NoError(t, c.Build())
	require.NoError(t, in.Insert("a"))
	require.ErrorIs(t, c.Step(t.Context(), 10_000, ""), dbsp.ErrBudget)
}
