package dbsp_test

import (
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cvewatcher/go-dbsp"
)

// The counts of a join are those of its definition, computed on sets from step to step: a
// pair for each change that meets what was there or another change.
func Test_U_Usage_Join(t *testing.T) {
	c := dbsp.NewCircuit()
	c.Part("left")
	a := dbsp.NewSetInput[fact](c, "a")
	c.Part("right")
	b := dbsp.NewSetInput[fact](c, "b")
	c.Part("result")
	second, first := func(f fact) int { return f.B }, func(f fact) int { return f.A }
	joined := dbsp.Join(a.Stream, b.Stream, second, first, func(x, y fact) fact { return fact{x.A, y.B} })
	dbsp.NewOutput(joined, "joined")
	require.NoError(t, c.Build())

	r := rand.New(rand.NewPCG(1, 1))
	var was [2]map[fact]bool
	was[0], was[1] = map[fact]bool{}, map[fact]bool{}
	for step := range 200 {
		var changes [2]map[fact]bool
		for side, in := range []*dbsp.SetInput[fact]{a, b} {
			changes[side] = map[fact]bool{}
			for range r.IntN(6) {
				f := fact{r.IntN(4), r.IntN(4)}
				changes[side][f] = true
				if was[side][f] {
					require.NoError(t, in.Delete(f))
				} else {
					require.NoError(t, in.Insert(f))
				}
			}
		}
		pairs := func(left, right map[fact]bool) (n int) {
			for x := range left {
				for y := range right {
					if x.B == y.A {
						n++
					}
				}
			}
			return
		}
		want := dbsp.Work{
			Lookups: len(changes[0]) + len(changes[1]) + min(len(changes[0]), len(changes[1])),
			Pairs:   pairs(changes[0], was[1]) + pairs(was[0], changes[1]) + pairs(changes[0], changes[1]),
		}
		for side := range was {
			for f := range changes[side] {
				if was[side][f] {
					delete(was[side], f)
				} else {
					was[side][f] = true
				}
			}
		}

		if len(changes[0]) > 1 { // what a step that fails did does not count
			require.ErrorIs(t, c.Step(t.Context(), 1+len(changes[0]), ""), dbsp.ErrBudget)
		}
		require.NoError(t, c.Step(t.Context(), enough, ""))
		require.Equal(t, want, c.Stats().Work, "step %d", step)
		all, err := c.Usage()
		require.NoError(t, err)
		entries := map[string]int{}
		var work dbsp.Work
		for _, u := range all {
			entries[u.Part] += u.Entries
			work.Lookups += u.Lookups
			work.Pairs += u.Pairs
			if u.Pairs > 0 {
				require.Equal(t, dbsp.Operator{Kind: "join", Record: "dbsp_test.fact", Part: "result"}, u.Operator)
			}
		}
		require.Equal(t, c.Stats().Work, work)
		require.Equal(t, map[string]int{"left": 2 * len(was[0]), "right": 2 * len(was[1]), "result": 0}, entries,
			"an input and its index")
	}
}

// The entries by operator are those that Save gives, in loops too.
func Test_U_Usage_Entries(t *testing.T) {
	g := newGraph(t, closureOf)
	for _, s := range eight {
		g.step(t, s.insert, s.remove)
		all, err := g.Usage()
		require.NoError(t, err)
		saved := make([]int, len(all))
		require.NoError(t, g.Save(func(e dbsp.Entry) error {
			saved[e.Operator]++
			return nil
		}))
		for i, u := range all {
			require.Equal(t, saved[i], u.Entries, "%v", u.Operator)
		}
	}
	g.step(t, nil, nil)
	all, err := g.Usage()
	require.NoError(t, err)
	for _, u := range all {
		require.Zero(t, u.Work, "nothing was done")
	}
}
