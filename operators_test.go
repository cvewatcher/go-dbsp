package dbsp_test

import (
	"cmp"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cvewatcher/go-dbsp"
)

// The README lists what the module has to do, from F1 to M1, and the families of cases that
// assess it: Z for Z-sets, O for operators, R for recursion, E for edge cases, X for what
// is refused, V for control and recovery. Each case says where it comes from:
//   - paper: Budiu et al., DBSP, The VLDB Journal, 2025, or its report
//   - feldera: tests of the crate dbsp (https://github.com/feldera/feldera), under
//     the MIT license (https://github.com/feldera/feldera/blob/main/LICENSE)
//   - l7mp, ddflow-go, pydbsp: tests of these projects, described in our words
//   - own: ours

// sequence gives changes to an operator of one input, one per step, and checks
// what comes out of it each time.
func sequence[T, U comparable](t *testing.T, build func(*dbsp.Stream[T]) *dbsp.Stream[U], steps ...struct {
	in  dbsp.ZSet[T]
	out dbsp.ZSet[U]
}) {
	t.Helper()
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[T](c, "in")
	out := dbsp.NewOutput(build(in.Stream), "out")
	require.NoError(t, c.Build())
	for i, s := range steps {
		require.NoError(t, in.AddAll(s.in))
		require.NoError(t, c.Step(t.Context(), enough, ""))
		if len(s.out) == 0 {
			require.Empty(t, out.Change(), "step %d", i+1)
		} else {
			require.Equal(t, s.out, out.Change(), "step %d", i+1)
		}
	}
}

type step[T, U comparable] = struct {
	in  dbsp.ZSet[T]
	out dbsp.ZSet[U]
}

func Test_U_Z1_Sum(t *testing.T) { // paper
	r := dbsp.ZSet[string]{"joe": 1, "mary": 2, "anne": -1}
	twice := dbsp.ZSet[string]{}
	require.NoError(t, twice.AddAll(r))
	require.NoError(t, twice.AddAll(r))
	require.Equal(t, dbsp.ZSet[string]{"joe": 2, "mary": 4, "anne": -2}, twice)
	sequence(t, dbsp.Distinct[string], step[string, string]{r, set("joe", "mary")})
}

func Test_U_Z2_Opposite(t *testing.T) { // ddflow-go, l7mp
	r := dbsp.ZSet[string]{"joe": 1, "mary": 2, "anne": -1}
	require.NoError(t, r.AddAll(opposite(r)))
	require.Empty(t, r, "records of weight 0")
}

func Test_U_Z3_AddZero(t *testing.T) { // l7mp
	z := dbsp.ZSet[string]{}
	require.NoError(t, z.Add("x", 0))
	require.Empty(t, z)
}

func Test_U_Z4_AddTwice(t *testing.T) { // l7mp
	z := dbsp.ZSet[string]{}
	require.NoError(t, z.Add("x", 1))
	require.NoError(t, z.Add("x", 2))
	require.Equal(t, dbsp.ZSet[string]{"x": 3}, z)
}

func Test_U_Z5_NoAlias(t *testing.T) { // l7mp
	r, s := set("a"), set("b")
	z := dbsp.ZSet[string]{}
	require.NoError(t, z.AddAll(r))
	require.NoError(t, z.AddAll(s))
	require.NoError(t, z.Add("a", 5))
	n := opposite(r)
	require.NoError(t, n.Add("a", 5))
	require.Equal(t, set("a"), r)
	require.Equal(t, set("b"), s)
}

func Test_U_ZSetEqual(t *testing.T) { // own
	for _, x := range []struct {
		a, b  dbsp.ZSet[string]
		equal bool
	}{
		{nil, dbsp.ZSet[string]{}, true},
		{dbsp.ZSet[string]{"x": 0}, nil, true}, // written by hand
		{set("x"), nil, false},
		{nil, set("x"), false},
		{set("x"), set("x", "x"), false},
		{set("x"), set("y"), false},
	} {
		assert.Equal(t, x.equal, x.a.Equal(x.b), "%v and %v", x.a, x.b)
	}
}

func Test_U_ZSetSorted(t *testing.T) { // own
	var names []string
	for r, w := range (dbsp.ZSet[string]{"b": 1, "c": 1, "a": 2}).Sorted(cmp.Compare[string]) {
		if names = append(names, r); w == 1 {
			break
		}
	}
	require.Equal(t, []string{"a", "b"}, names)
}

type row struct {
	Key   int
	Value string
}

func rowKey(r row) int { return r.Key }

func Test_U_O1_MapAdds(t *testing.T) { // paper
	letter := func(s *dbsp.Stream[row]) *dbsp.Stream[string] {
		return dbsp.Map(s, func(r row) string { return r.Value })
	}
	sequence(t, letter, step[row, string]{dbsp.ZSet[row]{{1, "a"}: 1, {2, "a"}: 2}, dbsp.ZSet[string]{"a": 3}})
}

func Test_U_O2_MapCancels(t *testing.T) { // own
	letter := func(s *dbsp.Stream[row]) *dbsp.Stream[string] {
		return dbsp.Map(s, func(r row) string { return r.Value })
	}
	sequence(t, letter, step[row, string]{dbsp.ZSet[row]{{1, "a"}: 1, {2, "a"}: -1}, nil})
}

type joined struct {
	key         int
	left, right string
}

func joinRows(a, b *dbsp.Stream[row]) *dbsp.Stream[joined] {
	return dbsp.Join(a, b, rowKey, rowKey, func(x, y row) joined { return joined{x.Key, x.Value, y.Value} })
}

func Test_U_O3_JoinMultiplies(t *testing.T) { // paper
	for _, x := range [][3]int64{{2, 3, 6}, {-1, -1, 1}} {
		c := dbsp.NewCircuit()
		a, b := dbsp.NewInput[row](c, "a"), dbsp.NewInput[row](c, "b")
		out := dbsp.NewOutput(joinRows(a.Stream, b.Stream), "out")
		require.NoError(t, c.Build())
		require.NoError(t, a.Add(row{1, "a"}, x[0]))
		require.NoError(t, b.Add(row{1, "b"}, x[1]))
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.Equal(t, dbsp.ZSet[joined]{{1, "a", "b"}: x[2]}, out.Change())
	}
}

func Test_U_O4_JoinBothSidesAtOnce(t *testing.T) { // paper, own
	c := dbsp.NewCircuit()
	a, b := dbsp.NewInput[row](c, "a"), dbsp.NewInput[row](c, "b")
	out := dbsp.NewOutput(joinRows(a.Stream, b.Stream), "out")
	require.NoError(t, c.Build())
	require.NoError(t, a.Add(row{1, "a"}, 1))
	require.NoError(t, b.Add(row{1, "b"}, 1))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(joined{1, "a", "b"}), out.Change())
}

func Test_U_O5_JoinWithItself(t *testing.T) { // own
	self := func(s *dbsp.Stream[row]) *dbsp.Stream[joined] { return joinRows(s, s) }
	sequence(t, self,
		step[row, joined]{set(row{1, "r"}), set(joined{1, "r", "r"})},
		step[row, joined]{set(row{1, "s"}), set(joined{1, "r", "s"}, joined{1, "s", "r"}, joined{1, "s", "s"})},
	)
}

func Test_U_O6_AntiJoin(t *testing.T) { // feldera, own
	c := dbsp.NewCircuit()
	left, right := dbsp.NewInput[row](c, "left"), dbsp.NewInput[int](c, "right")
	out := dbsp.NewOutput(dbsp.AntiJoin(left.Stream, right.Stream, rowKey, func(k int) int { return k }), "out")
	require.NoError(t, c.Build())
	require.NoError(t, left.AddAll(set(row{1, "a"}, row{2, "b"})))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(row{1, "a"}, row{2, "b"}), out.Change())
	for _, x := range []struct {
		weight int64
		change dbsp.ZSet[row]
	}{
		{2, dbsp.ZSet[row]{{1, "a"}: -1}},
		{-1, dbsp.ZSet[row]{}},
		{-1, set(row{1, "a"})},
	} {
		require.NoError(t, right.Add(1, x.weight))
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.Equal(t, x.change, out.Change())
	}
}

func Test_U_O7_Distinct(t *testing.T) { // feldera
	sequence(t, dbsp.Distinct[int],
		step[int, int]{dbsp.ZSet[int]{1: 2, 2: -2, 3: 1, 4: -1, 5: 1, 6: 2}, dbsp.ZSet[int]{1: 1, 3: 1, 5: 1, 6: 1}},
		step[int, int]{dbsp.ZSet[int]{1: 3, 2: 1, 3: -1, 4: 3, 5: -2}, dbsp.ZSet[int]{3: -1, 4: 1, 5: -1}},
		step[int, int]{dbsp.ZSet[int]{1: -4, 2: 1, 3: -1, 4: -3, 5: 4}, dbsp.ZSet[int]{4: -1, 5: 1}},
	)
}

// numbers makes a stream of the paper: a number per step is the weight of the
// only record.
func numbers(t *testing.T, build func(*dbsp.Stream[struct{}]) *dbsp.Stream[struct{}], in, out []int64) {
	t.Helper()
	var steps []step[struct{}, struct{}]
	for i := range in {
		x := step[struct{}, struct{}]{in: dbsp.ZSet[struct{}]{{}: in[i]}}
		if out[i] != 0 {
			x.out = dbsp.ZSet[struct{}]{{}: out[i]}
		}
		steps = append(steps, x)
	}
	sequence(t, build, steps...)
}

func Test_U_O8_Delay(t *testing.T) { // paper
	numbers(t, dbsp.Delay[struct{}], []int64{0, 1, 2, 3}, []int64{0, 0, 1, 2})
}

func Test_U_O9_DifferentiateIntegrate(t *testing.T) { // paper
	numbers(t, dbsp.Differentiate[struct{}], []int64{0, 1, 2, 1}, []int64{0, 1, 1, -1})
	numbers(t, dbsp.Integrate[struct{}], []int64{0, 1, 2, 3}, []int64{0, 1, 3, 6})
	type stream = dbsp.Stream[struct{}]
	numbers(t, func(s *stream) *stream { return dbsp.Differentiate(dbsp.Integrate(s)) }, []int64{0, 1, 2, 1}, []int64{0, 1, 2, 1})
	numbers(t, func(s *stream) *stream { return dbsp.Integrate(dbsp.Differentiate(s)) }, []int64{0, 1, 2, 1}, []int64{0, 1, 2, 1})
}

func Test_U_O10_Count(t *testing.T) { // paper
	type count = dbsp.Group[int, int64]
	counts := func(s *dbsp.Stream[row]) *dbsp.Stream[count] { return dbsp.Reduce(s, rowKey, dbsp.Count[row]) }
	sequence(t, counts,
		step[row, count]{set(row{1, "a"}, row{1, "b"}), set(count{1, 2})},
		step[row, count]{set(row{1, "c"}), dbsp.ZSet[count]{{1, 2}: -1, {1, 3}: 1}},
		step[row, count]{dbsp.ZSet[row]{{1, "a"}: 1, {1, "b"}: -1}, nil}, // the same count
	)
}

func Test_U_O11_SumOfZero(t *testing.T) { // ddflow-go, own
	type total = dbsp.Group[string, int64]
	totals := func(s *dbsp.Stream[int64]) *dbsp.Stream[total] {
		return dbsp.Reduce(s, func(int64) string { return "k" }, dbsp.Sum(func(v int64) int64 { return v }))
	}
	sequence(t, totals,
		step[int64, total]{set[int64](5, -5), set(total{"k", 0})},
		step[int64, total]{opposite(set[int64](5, -5)), dbsp.ZSet[total]{{"k", 0}: -1}},
	)
}

func Test_U_O12_Least(t *testing.T) { // feldera
	type least = dbsp.Group[string, int]
	all := func(int) string { return "k" }
	sequence(t, func(s *dbsp.Stream[int]) *dbsp.Stream[least] {
		return dbsp.Reduce(s, all, dbsp.Least(cmp.Compare[int]))
	},
		step[int, least]{set(3, 7), set(least{"k", 3})},
		step[int, least]{dbsp.ZSet[int]{3: -1}, dbsp.ZSet[least]{{"k", 3}: -1, {"k", 7}: 1}},
		step[int, least]{dbsp.ZSet[int]{1: -1}, nil}, // no weight above 0: not a candidate
		step[int, least]{dbsp.ZSet[int]{7: -1}, dbsp.ZSet[least]{{"k", 7}: -1}},
	)
	sequence(t, func(s *dbsp.Stream[int]) *dbsp.Stream[least] {
		return dbsp.Reduce(s, all, dbsp.Greatest(cmp.Compare[int]))
	},
		step[int, least]{set(3, 7), set(least{"k", 7})},
	)
}

func Test_U_O13_SharedStream(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	upper := dbsp.NewOutput(dbsp.Map(in.Stream, strings.ToUpper), "upper")
	opposite := dbsp.NewOutput(dbsp.Negate(in.Stream), "opposite")
	same := dbsp.NewOutput(in.Stream, "same")
	again := dbsp.NewOutput(in.Stream, "again")
	require.NoError(t, c.Build())
	require.NoError(t, in.Add("a", 2))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.NoError(t, same.Change().Add("a", 40)) // it belongs to the caller
	require.Equal(t, dbsp.ZSet[string]{"A": 2}, upper.Change())
	require.Equal(t, dbsp.ZSet[string]{"a": -2}, opposite.Change())
	require.Equal(t, dbsp.ZSet[string]{"a": 2}, again.Change())
}

func Test_U_O14_PlusItself(t *testing.T) { // own
	double := func(s *dbsp.Stream[string]) *dbsp.Stream[string] { return dbsp.Plus(s, s) }
	sequence(t, double, step[string, string]{dbsp.ZSet[string]{"a": 1, "b": -3}, dbsp.ZSet[string]{"a": 2, "b": -6}})
}

func Test_U_E1_InputIsOutput(t *testing.T) { // pydbsp
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	out := dbsp.NewOutput(in.Stream, "out")
	require.NoError(t, c.Build())
	require.Empty(t, out.Change())
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Empty(t, out.Change())
	require.NoError(t, in.Add("a", 3))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, dbsp.ZSet[string]{"a": 3}, out.Change())

	empty := dbsp.NewCircuit()
	require.NoError(t, empty.Build())
	require.NoError(t, empty.Step(t.Context(), enough, ""))
}

func Test_U_E2_InsertThenDelete(t *testing.T) { // own
	c := dbsp.NewCircuit()
	weights, facts := dbsp.NewInput[string](c, "weights"), dbsp.NewSetInput[string](c, "facts")
	w, f := dbsp.NewOutput(weights.Stream, "w"), dbsp.NewOutput(facts.Stream, "f")
	require.NoError(t, c.Build())
	require.NoError(t, weights.Add("a", 1))
	require.NoError(t, weights.Add("a", -1))
	require.NoError(t, facts.Insert("a"))
	require.NoError(t, facts.Delete("a"))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Empty(t, w.Change())
	require.Empty(t, f.Change())
	require.Zero(t, entries(t, c))

	require.NoError(t, weights.Add("a", -1))
	require.NoError(t, weights.Add("a", 1))
	require.NoError(t, facts.Delete("a"))
	require.NoError(t, facts.Insert("a"))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Empty(t, w.Change())
	require.Equal(t, set("a"), f.Change())
}

func Test_U_E3_InsertTwice(t *testing.T) { // own
	c := dbsp.NewCircuit()
	weights, facts := dbsp.NewInput[string](c, "weights"), dbsp.NewSetInput[string](c, "facts")
	w := dbsp.NewOutput(dbsp.Integrate(weights.Stream), "w")
	f := dbsp.NewOutput(dbsp.Integrate(facts.Stream), "f")
	require.NoError(t, c.Build())
	for range 2 {
		require.NoError(t, weights.Add("x", 1))
		require.NoError(t, facts.Insert("x"))
		require.NoError(t, c.Step(t.Context(), enough, ""))
	}
	require.NoError(t, weights.Add("x", -1))
	require.NoError(t, facts.Delete("x"))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set("x"), w.Change())
	require.Empty(t, f.Change())
}

func Test_U_E4_DeleteAbsent(t *testing.T) { // feldera, own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	out := dbsp.NewOutput(in.Stream, "out")
	facts := dbsp.NewOutput(dbsp.Distinct(in.Stream), "facts")
	require.NoError(t, c.Build())
	for _, w := range []int64{-1, 1} {
		require.NoError(t, in.Add("x", w))
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.Equal(t, dbsp.ZSet[string]{"x": w}, out.Change())
		require.Empty(t, facts.Change())
	}
	require.Zero(t, entries(t, c))
}

func Test_U_E10_GreatestWeight(t *testing.T) { // own
	sequence(t, dbsp.Integrate[string],
		step[string, string]{dbsp.ZSet[string]{"x": math.MaxInt64 - 1}, dbsp.ZSet[string]{"x": math.MaxInt64 - 1}},
		step[string, string]{set("x"), dbsp.ZSet[string]{"x": math.MaxInt64}},
	)
}

func Test_U_E11_EmptyRecords(t *testing.T) { // specification of Go
	sequence(t, dbsp.Distinct[struct{}],
		step[struct{}, struct{}]{dbsp.ZSet[struct{}]{{}: 2}, set(struct{}{})},
		step[struct{}, struct{}]{dbsp.ZSet[struct{}]{{}: -2}, dbsp.ZSet[struct{}]{{}: -1}},
	)
	sequence(t, dbsp.Distinct[string], step[string, string]{set("", "a"), set("", "a")})
}

func Test_U_E12_NegativeZero(t *testing.T) { // specification of Go
	zero, negative := 0., math.Copysign(0, -1)
	sequence(t, dbsp.Distinct[float64],
		step[float64, float64]{set(zero), set(zero)},
		step[float64, float64]{opposite(set(negative)), opposite(set(zero))},
	)
	// 1/x tells apart two records that are equal: its results stay for ever.
	sequence(t, func(s *dbsp.Stream[float64]) *dbsp.Stream[float64] {
		return dbsp.Integrate(dbsp.Map(s, func(x float64) float64 { return 1 / x }))
	},
		step[float64, float64]{set(zero), set(math.Inf(1))},
		step[float64, float64]{opposite(set(negative)), dbsp.ZSet[float64]{math.Inf(1): 1, math.Inf(-1): -1}},
	)
}

func Test_U_E13_Pointers(t *testing.T) { // specification of Go
	a, b := new(int), new(int)
	sequence(t, dbsp.Distinct[*int], step[*int, *int]{set(a, b), dbsp.ZSet[*int]{a: 1, b: 1}})
}

func Test_U_E14_MapToOne(t *testing.T) { // paper
	one := func(s *dbsp.Stream[int]) *dbsp.Stream[string] { return dbsp.Map(s, func(int) string { return "all" }) }
	sequence(t, one, step[int, string]{dbsp.ZSet[int]{1: 1, 2: 5, 3: -2}, dbsp.ZSet[string]{"all": 4}})
}

func Test_U_E16_NoAlias(t *testing.T) { // own
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[string](c, "in")
	out := dbsp.NewOutput(in.Stream, "out")
	require.NoError(t, c.Build())
	z := set("a")
	require.NoError(t, in.AddAll(z))
	require.NoError(t, z.Add("b", 1))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	first := out.Change()
	require.Equal(t, set("a"), first)
	require.NoError(t, in.Add("c", 1))
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set("a"), first)
	require.Equal(t, set("c"), out.Change())
}

// An index serves joins on both sides, in a loop and outside of it, and holds its
// records once by place.
func Test_U_IndexIsShared(t *testing.T) { // own
	build := func(shared bool) (*dbsp.Circuit, *dbsp.SetInput[fact], []*dbsp.Output[fact]) {
		c := dbsp.NewCircuit()
		edges := dbsp.NewSetInput[fact](c, "edges")
		from, to := dbsp.IndexBy(edges.Stream, byA), dbsp.IndexBy(edges.Stream, byB)
		join := func(a, b *dbsp.Index[int, fact]) *dbsp.Stream[fact] {
			if shared {
				return dbsp.JoinIndexed(a, b, compose)
			}
			return dbsp.JoinIndexed(dbsp.IndexBy(edges.Stream, byB), dbsp.IndexBy(edges.Stream, byA), compose)
		}
		two := join(to, from)
		again := join(to, from)
		paths := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[fact] {
			path := dbsp.NewVariable[fact](l, "path")
			ends := dbsp.IndexBy(path.Stream, byB)
			path.Define(dbsp.Plus(edges.Stream, dbsp.JoinIndexed(ends, from, compose), dbsp.JoinIndexed(ends, dbsp.IndexBy(path.Stream, byA), compose)))
			return path.Result()
		})
		var outs []*dbsp.Output[fact]
		for _, s := range []*dbsp.Stream[fact]{two, again, paths, join(to, from)} {
			outs = append(outs, dbsp.NewOutput(s, ""))
		}
		require.NoError(t, c.Build())
		return c, edges, outs
	}
	c, edges, outs := build(true)
	plain, plainEdges, plainOuts := build(false)
	for step, change := range [][]fact{{{1, 2}, {2, 3}, {3, 1}}, {{3, 4}, {4, 4}}, {{2, 3}}, {{1, 2}, {5, 1}, {4, 4}}, {{2, 3}, {3, 1}}} {
		for _, f := range change {
			for _, in := range []*dbsp.SetInput[fact]{edges, plainEdges} {
				if step == 2 || step == 3 && f.A != 5 {
					require.NoError(t, in.Delete(f))
				} else {
					require.NoError(t, in.Insert(f))
				}
			}
		}
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.NoError(t, plain.Step(t.Context(), enough, ""))
		for i := range outs {
			require.Equal(t, plainOuts[i].Change(), outs[i].Change(), "step %d, output %d", step, i)
		}
		require.Equal(t, plain.Stats(), c.Stats(), "step %d", step)
	}
	// Each of the two other joins outside of the loop has two indexes of its own.
	require.Equal(t, entries(t, plain)-4*4, entries(t, c))
}
