package dbsp_test

import (
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
)

// ladder has enough edges for a step to be worth several goroutines, and leaves from its
// first node to all the others in a few iterations.
func ladder(nodes int) (edges []fact) {
	for i := 1; i < nodes; i++ {
		edges = append(edges, fact{i / 8, i}, fact{i, i / 4})
	}
	return edges
}

func Test_U_P1_WorkersGiveTheSame(t *testing.T) {
	build := func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(0, s) }
	alone, together := newGraph(t, build), newGraph(t, build)
	require.NoError(t, alone.Workers(1))
	require.NoError(t, together.Workers(4))

	edges := ladder(20_000)
	for _, s := range []struct{ insert, remove []fact }{
		{edges, nil},
		{nil, edges[:10_000]},
		{edges[:5_000], edges[20_000:30_000]},
		{[]fact{{0, 1}}, nil},
	} {
		require.Equal(t, alone.step(t, s.insert, s.remove), together.step(t, s.insert, s.remove))
		require.Equal(t, alone.Stats(), together.Stats())
		require.Equal(t, snapshot(t, alone.Circuit), snapshot(t, together.Circuit))
	}
}

func Test_U_P2_WorkersChange(t *testing.T) {
	g := newGraph(t, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(0, s) })
	edges := ladder(20_000)
	for _, n := range []int{1, 3, -1, 2} {
		require.NoError(t, g.Workers(n))
		require.Len(t, g.step(t, edges, nil), 20_000)
		require.Len(t, g.step(t, nil, edges), 20_000)
	}
}

// Whatever stops one goroutine stops the step, which is undone.
func Test_U_P3_WorkersFail(t *testing.T) {
	c := dbsp.NewCircuit()
	require.NoError(t, c.Workers(4))
	in := dbsp.NewSetInput[int](c, "in")
	fail := func() {}
	key := func(x int) int {
		if x == 9_000 {
			fail()
		}
		return x
	}
	out := dbsp.NewOutput(dbsp.Join(in.Stream, in.Stream, key, key, func(x, _ int) int { return x }), "out")
	require.NoError(t, c.Build())
	for x := range 10_000 {
		require.NoError(t, in.Insert(x))
	}

	fail = func() { panic("mine") }
	require.PanicsWithValue(t, "mine", func() { _ = c.Step(t.Context(), enough, "") })
	require.Zero(t, entries(t, c))

	fail = runtime.Goexit // as require does in a function given to an operator
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = c.Step(t.Context(), enough, "")
		t.Error("the goroutine of the step goes on")
	}()
	<-ended
	require.Zero(t, entries(t, c))

	var refused atomic.Bool
	fail = func() { refused.Store(errors.Is(c.Workers(2), dbsp.ErrNotReady)) }
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.True(t, refused.Load())
	require.Len(t, out.Change(), 10_000)

	require.NoError(t, in.Delete(1))
	require.ErrorIs(t, c.Step(t.Context(), 1, ""), dbsp.ErrBudget)
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Eventually(t, func() bool {
		b := make([]byte, 1<<20)
		return !strings.Contains(string(b[:runtime.Stack(b, true)]), "helpers).help")
	}, 5*time.Second, time.Millisecond, "a goroutine is still there")
}

// Joins that run together share what they need of an index, which the first one makes.
func Test_U_P1_WorkersShareAnIndex(t *testing.T) {
	c := dbsp.NewCircuit()
	require.NoError(t, c.Workers(4))
	few, many := dbsp.NewSetInput[int](c, "few"), dbsp.NewSetInput[int](c, "many")
	index := dbsp.IndexBy(few.Stream, func(x int) int { return x })
	var outs []*dbsp.Output[int]
	for i := range 4 {
		records := dbsp.Map(many.Stream, func(x int) int { return x + i })
		by := dbsp.IndexBy(records, func(x int) int { return x % 100 })
		pairs := dbsp.JoinIndexed(index, by, func(_, x int) int { return x })
		outs = append(outs, dbsp.NewOutput(pairs, fmt.Sprint("out ", i)))
	}
	require.NoError(t, c.Build())

	// With 9 keys, the last one is what calls for a table: it has to be there before the
	// joins look for it. Several rounds, as they do not always do so at once.
	for _, keys := range []int{8, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 10} {
		for x := range 10_000 {
			require.NoError(t, many.Insert(x))
		}
		for x := range keys {
			require.NoError(t, few.Insert(x))
		}
		require.NoError(t, c.Step(t.Context(), enough, ""))
		for _, out := range outs {
			require.Len(t, out.Change(), 100*keys)
		}
		require.NoError(t, few.Replace(slices.Values([]int{})))
		require.NoError(t, many.Replace(slices.Values([]int{})))
		require.NoError(t, c.Step(t.Context(), enough, ""))
	}
}

// Weights that are too large in a loop, where many other records change.
func Test_U_P3_OverflowInLoop(t *testing.T) {
	type link struct{ from, to int }
	const most = math.MaxInt64
	for name, large := range map[string][2]link{
		"at one iteration":  {{1, -1}, {2, -1}},
		"at two iterations": {{0, -1}, {1, -1}},
	} {
		for _, workers := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s, %d workers", name, workers), func(t *testing.T) {
				c := dbsp.NewCircuit()
				require.NoError(t, c.Workers(workers))
				links := dbsp.NewInput[link](c, "links")
				start := dbsp.NewSetInput[int](c, "start")
				dbsp.NewOutput(dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[int] {
					reached := dbsp.NewVariable[int](l, "reached")
					next := dbsp.Join(reached.Stream, links.Stream, func(x int) int { return x },
						func(l link) int { return l.from }, func(_ int, l link) int { return l.to })
					reached.Define(dbsp.Plus(start.Stream, next))
					return reached.Result()
				}), "out")
				require.NoError(t, c.Build())

				const size = 5_000
				for x := 1; x < size; x++ {
					require.NoError(t, links.Add(link{0, x}, 1))
					require.NoError(t, links.Add(link{x, x + size}, 1))
				}
				require.NoError(t, start.Insert(0))
				require.NoError(t, c.Step(t.Context(), enough, ""))
				before := snapshot(t, c)

				require.NoError(t, start.Delete(0))
				require.NoError(t, c.Step(t.Context(), enough, ""))
				require.NoError(t, start.Insert(0))
				for _, l := range large {
					require.NoError(t, links.Add(l, most))
				}
				require.ErrorIs(t, c.Step(t.Context(), enough, ""), dbsp.ErrOverflow)

				for _, l := range large {
					require.NoError(t, links.Add(l, -most))
				}
				require.NoError(t, c.Step(t.Context(), enough, ""))
				require.Equal(t, before, snapshot(t, c))
			})
		}
	}
}

func Test_U_V8_LoadTwice(t *testing.T) {
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[int](c, "in")
	dbsp.NewOutput(in.Stream, "out")
	require.NoError(t, c.Build())
	s, err := c.State()
	require.NoError(t, err)
	const size = 300_000 // it takes two rounds to load
	s.Entries = size
	for name, last := range map[string]int{"of the first round": 7, "of the last round": size - 2, "none": size - 1} {
		t.Run(name, func(t *testing.T) {
			n := 0
			err := c.Load(s, func() (dbsp.Entry, error) {
				if n == size {
					return dbsp.Entry{}, io.EOF
				}
				x := n
				if n++; n == size {
					x = last
				}
				return dbsp.Entry{Record: x, Weight: 1}, nil
			})
			if name == "none" {
				require.NoError(t, err)
				require.Equal(t, size, entries(t, c))
				require.NoError(t, c.Load(dbsp.State{Operators: s.Operators}, func() (dbsp.Entry, error) { return dbsp.Entry{}, io.EOF }))
				return
			}
			require.ErrorIs(t, err, dbsp.ErrState)
			require.Zero(t, entries(t, c))
		})
	}
}
