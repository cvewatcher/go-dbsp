package dbsp_test

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
)

// Five graphs to follow the library from a version to the next. One operation is one
// step, after a first one that loads the graph. The comparison with other engines
// has its own setups, see benchmarks/.
func BenchmarkClosure(b *testing.B) {
	for _, x := range []struct {
		name          string
		nodes, edges  int
		batch         int
		acyclic, line bool
	}{
		{name: "W1_chain", nodes: 201, line: true},
		{name: "W2_sparse", nodes: 2000, edges: 1800, batch: 1},
		{name: "W3_acyclic", nodes: 1000, edges: 2000, batch: 1, acyclic: true},
		{name: "W4_cyclic", nodes: 300, edges: 600, batch: 1},
		{name: "W5_batch", nodes: 2000, edges: 1800, batch: 50},
	} {
		b.Run(x.name, func(b *testing.B) {
			r := rand.New(rand.NewPCG(1, 1))
			g := newGraph(b, closureOf)
			var present []fact
			if x.line {
				present = chain(0, x.nodes-1)
			}
			known := map[fact]bool{}
			draw := func() fact {
				for {
					e := fact{r.IntN(x.nodes), r.IntN(x.nodes)}
					if x.acyclic && e.A > e.B {
						e.A, e.B = e.B, e.A
					}
					if e.A != e.B && !known[e] {
						known[e] = true
						return e
					}
				}
			}
			for len(present) < x.edges {
				present = append(present, draw())
			}
			require.NoError(b, g.edges.Insert(present...))
			require.NoError(b, g.Step(b.Context(), enough, ""))

			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				if x.line { // cut in the middle, then repaired
					set := g.edges.Insert
					if i%2 == 0 {
						set = g.edges.Delete
					}
					if err := set(present[100]); err != nil {
						b.Fatal(err)
					}
				}
				for range x.batch {
					n := r.IntN(len(present))
					if err := g.edges.Delete(present[n]); err != nil {
						b.Fatal(err)
					}
					delete(known, present[n])
					present[n] = draw()
					if err := g.edges.Insert(present[n]); err != nil {
						b.Fatal(err)
					}
				}
				if err := g.Step(b.Context(), enough, ""); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Case E15: the time by node must not grow with the number of nodes.
func BenchmarkLongHistory(b *testing.B) {
	for _, n := range []int{1_000, 4_000, 16_000} {
		b.Run(fmt.Sprintf("retracted/%d", n), func(b *testing.B) {
			g := newGraph(b, func(s *dbsp.Stream[fact]) *dbsp.Stream[int] { return reachedFrom(1, s) })
			require.NoError(b, g.edges.Insert(fan(n)...))
			require.NoError(b, g.Step(b.Context(), enough, ""))
			for i := 0; b.Loop(); i++ {
				set := g.edges.Insert
				if i%2 == 0 {
					set = g.edges.Delete
				}
				if err := set(fact{1, 0}); err != nil {
					b.Fatal(err)
				}
				if err := g.Step(b.Context(), enough, ""); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n), "ns/node")
		})
		// The history of the only record grows at each iteration.
		b.Run(fmt.Sprintf("refused/%d", n), func(b *testing.B) {
			g := newGraph(b, wins)
			for b.Loop() {
				if err := g.edges.Insert(fact{1, 1}); err != nil {
					b.Fatal(err)
				}
				if err := g.Step(b.Context(), 16*n, ""); !errors.Is(err, dbsp.ErrBudget) {
					b.Fatal(err)
				}
				if err := g.Discard(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n), "ns/node")
		})
	}
}

// A change that one operator out of many reads.
func BenchmarkIdle(b *testing.B) {
	for _, n := range []int{10, 1000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			c := dbsp.NewCircuit()
			first, others := dbsp.NewInput[fact](c, "first"), dbsp.NewInput[fact](c, "others")
			dbsp.NewOutput(dbsp.Distinct(first.Stream), "first")
			for range n {
				dbsp.NewOutput(dbsp.Distinct(others.Stream), "others")
			}
			require.NoError(b, c.Build())
			for i := 0; b.Loop(); i++ {
				if err := first.Add(fact{i, i}, 1); err != nil {
					b.Fatal(err)
				}
				if err := c.Step(b.Context(), enough, ""); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n), "ns/operator")
		})
	}
}

// The first step of a join without recursion, by record.
func BenchmarkJoinLoad(b *testing.B) {
	const n = 100_000
	for b.Loop() {
		c := dbsp.NewCircuit()
		orders, customers := dbsp.NewInput[fact](c, "orders"), dbsp.NewInput[fact](c, "customers")
		dbsp.NewOutput(dbsp.Join(orders.Stream, customers.Stream, byB, byA, compose), "out")
		if err := c.Build(); err != nil {
			b.Fatal(err)
		}
		for i := range n {
			if err := orders.Add(fact{i, i % 1000}, 1); err != nil {
				b.Fatal(err)
			}
		}
		for i := range 1000 {
			if err := customers.Add(fact{i, i}, 1); err != nil {
				b.Fatal(err)
			}
		}
		if err := c.Step(b.Context(), enough, ""); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/record")
}

// Records are hashed and compared all along a step: the same query, on nodes
// known by a number, then by a name.
func BenchmarkRecords(b *testing.B) {
	b.Run("numbers", func(b *testing.B) { benchmarkRecords(b, func(i int) int { return i }) })
	b.Run("names", func(b *testing.B) {
		benchmarkRecords(b, func(i int) string { return fmt.Sprintf("pkg:golang/github.com/org/component-%d", i) })
	})
}

func benchmarkRecords[N comparable](b *testing.B, name func(int) N) {
	type edge struct{ from, to N }
	from, to := func(e edge) N { return e.from }, func(e edge) N { return e.to }
	c := dbsp.NewCircuit()
	edges, denied := dbsp.NewSetInput[edge](c, "edges"), dbsp.NewSetInput[N](c, "denied")
	allowed := dbsp.AntiJoin(edges.Stream, denied.Stream, to, func(n N) N { return n })
	paths := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[edge] {
		path := dbsp.NewVariable[edge](l, "path")
		longer := dbsp.Join(path.Stream, allowed, to, from, func(p, e edge) edge { return edge{p.from, e.to} })
		path.Define(dbsp.Plus(allowed, longer))
		return path.Result()
	})
	dbsp.NewOutput(dbsp.Reduce(paths, from, dbsp.Count[edge]), "reached")
	require.NoError(b, c.Build())

	r := rand.New(rand.NewPCG(1, 1))
	draw := func() edge { return edge{name(r.IntN(2000)), name(r.IntN(2000))} }
	var present []edge
	for range 1800 {
		present = append(present, draw())
	}
	require.NoError(b, edges.Insert(present...))
	for i := range 100 {
		require.NoError(b, denied.Insert(name(i*7)))
	}
	require.NoError(b, c.Step(b.Context(), enough, ""))

	b.ReportAllocs()
	for b.Loop() {
		for range 50 {
			n := r.IntN(len(present))
			if err := edges.Delete(present[n]); err != nil {
				b.Fatal(err)
			}
			present[n] = draw()
			if err := edges.Insert(present[n]); err != nil {
				b.Fatal(err)
			}
		}
		if err := c.Step(b.Context(), enough, ""); err != nil {
			b.Fatal(err)
		}
	}
}

// Large steps, on one goroutine and on several: a closure is loaded, then loses a tenth of
// its edges and gets them back.
func BenchmarkWorkers(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 1))
	const nodes = 20_000
	edges := make([]fact, 0, nodes)
	for range nodes {
		edges = append(edges, fact{r.IntN(nodes), r.IntN(nodes)})
	}
	for _, n := range []int{1, 2, 4, 8} {
		if n > 1 && n > runtime.GOMAXPROCS(0) {
			break
		}
		loaded := func(b *testing.B) *graph[fact] {
			g := newGraph(b, closureOf)
			require.NoError(b, g.Workers(n))
			require.NoError(b, g.edges.Insert(edges...))
			require.NoError(b, g.Step(b.Context(), 100*enough, ""))
			return g
		}
		b.Run(fmt.Sprintf("load/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				loaded(b)
			}
		})
		b.Run(fmt.Sprintf("change/%d", n), func(b *testing.B) {
			g := loaded(b)
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				set := g.edges.Insert
				if i%2 == 0 {
					set = g.edges.Delete
				}
				require.NoError(b, set(edges[:nodes/10]...))
				require.NoError(b, g.Step(b.Context(), 100*enough, ""))
			}
		})
		b.Run(fmt.Sprintf("restore/%d", n), func(b *testing.B) {
			g := loaded(b)
			state, err := g.State()
			require.NoError(b, err)
			entries := make([]dbsp.Entry, 0, state.Entries)
			require.NoError(b, g.Save(func(e dbsp.Entry) error { entries = append(entries, e); return nil }))
			b.ReportAllocs()
			for b.Loop() {
				next := 0
				require.NoError(b, g.Load(state, func() (dbsp.Entry, error) {
					if next == len(entries) {
						return dbsp.Entry{}, io.EOF
					}
					next++
					return entries[next-1], nil
				}))
			}
			b.ReportMetric(float64(len(entries)), "entries")
		})
	}
}
