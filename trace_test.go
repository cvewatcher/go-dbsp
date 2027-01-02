package dbsp

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp/internal/tuning"
)

type item struct{ key, value int }

// Hashes that say little: records must still be told apart, wherever they are.
var hashes = map[string]func(uint64) uint64{
	"whole":    func(h uint64) uint64 { return h },
	"constant": func(uint64) uint64 { return 7<<32 | 7 },
	"no low":   func(h uint64) uint64 { return h &^ (1<<32 - 1) },
	"no high":  func(h uint64) uint64 { return h & (1<<32 - 1) },
	"two bits": func(h uint64) uint64 { return h & (1<<63 | 1) },
}

// piecesOf shares lists that are smaller than usual.
func piecesOf(t *testing.T, size int) {
	was := tuning.Worth
	tuning.Worth = size
	t.Cleanup(func() { tuning.Worth = was })
}

// weak makes a trace use these hashes instead of good ones.
func weak(tr *trace[int, item], weaken func(uint64) uint64) {
	hash, high := tr.hash, tr.high
	tr.hash = func(x item) uint64 { return weaken(hash(x)) }
	tr.high = func(k int, h uint64) uint64 { return weaken(high(k, h)) }
}

func batchOf[K, T comparable](tr *trace[K, T], z ZSet[T]) *batch[T] {
	b := &batch[T]{}
	for r, w := range z {
		b.push(tr.hash(r), r, w)
	}
	return b
}

func Test_U_Trace_IsAMap(t *testing.T) {
	type entry struct {
		item
		iteration int
	}
	for name, weaken := range hashes {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(1, 1))
			tr := newTrace(attach(NewCircuit(), "test"), func(x item) int { return x.key })
			weak(tr, weaken)
			want := map[entry]int64{}

			for round := range 12 {
				before := map[entry]int64{}
				for e, w := range want {
					before[e] = w
				}
				for range 400 {
					e := entry{item{r.IntN(20), r.IntN(20)}, 0}
					if e.key < 3 { // few records with long histories
						e.value, e.iteration = 0, r.IntN(400)
					}
					w := int64(1 + r.IntN(2))
					if have := want[e]; have != 0 && r.IntN(4+round%2*-3) == 0 {
						w = -have
					}
					_, err := tr.add(tr.hash(e.item), e.item, e.iteration, w)
					require.NoError(t, err)
					if want[e] += w; want[e] == 0 {
						delete(want, e)
					}
				}
				if round%3 == 2 {
					tr.undo()
					want = before
				}
				tr.commit()

				got := map[entry]int64{}
				for x, m := range tr.all() {
					e := entry{x, int(m.iteration)}
					_, twice := got[e]
					require.False(t, twice, "%v is there twice", e)
					require.NotZero(t, m.weight, "%v", e)
					got[e] = m.weight
				}
				require.Equal(t, want, got)
				require.Equal(t, len(want), tr.size())
				for k := range 21 {
					n := 0
					for x, m := range tr.group(k) {
						require.Equal(t, k, x.key)
						require.Equal(t, want[entry{x, int(m.iteration)}], m.weight)
						n++
					}
					for e := range want {
						if e.key == k {
							n--
						}
					}
					require.Zero(t, n, "group %d has too many entries", k)
				}
				for range 50 {
					x, after := item{r.IntN(5), 0}, r.IntN(200)-1
					upTo := after + r.IntN(200)
					var sum int64
					next := -1
					for e, w := range want {
						switch {
						case e.item != x:
						case e.iteration > upTo && (next < 0 || e.iteration < next):
							next = e.iteration
						case e.iteration > after && e.iteration <= upTo:
							sum += w
						}
					}
					gotSum, gotNext, err := tr.history(tr.hash(x), x, int32(after), int32(upTo))
					require.NoError(t, err)
					require.Equal(t, sum, gotSum, "%v in ]%d, %d]", x, after, upTo)
					require.EqualValues(t, next, gotNext, "%v after %d", x, upTo)
					has := slices.ContainsFunc(slices.Collect(maps.Keys(want)), func(e entry) bool { return e.item == x })
					require.Equal(t, has, tr.has(tr.hash(x), x), "%v", x)
				}
			}
		})
	}
}

// Many changes at once give what they give one by one, to the trace, to who is
// told, and when they are undone.
func Test_U_Trace_AddAll(t *testing.T) {
	type entry struct {
		item
		iteration int32
	}
	contents := func(tr *trace[int, item]) map[entry]int64 {
		out := map[entry]int64{}
		for x, m := range tr.all() {
			_, twice := out[entry{x, m.iteration}]
			require.False(t, twice, "%v is there twice", entry{x, m.iteration})
			require.NotZero(t, m.weight)
			out[entry{x, m.iteration}] = m.weight
		}
		require.Len(t, out, tr.size())
		return out
	}
	piecesOf(t, 64)
	for _, workers := range []int{1, 4} {
		for name, weaken := range hashes {
			t.Run(fmt.Sprintf("%s, %d workers", name, workers), func(t *testing.T) {
				r := rand.New(rand.NewPCG(2, 2))
				c := NewCircuit()
				require.NoError(t, c.Workers(workers))
				all, one := newTrace(attach(c, "all"), func(x item) int { return x.key }), newTrace(attach(c, "one"), func(x item) int { return x.key })
				weak(all, weaken)
				weak(one, weaken)

				for round := range 24 {
					i := r.IntN(3)
					before := contents(all)
					changes := ZSet[item]{}
					for e, w := range before { // some leave, others change
						if int(e.iteration) == i && r.IntN(3) == 0 {
							changes[e.item] = [...]int64{-w, 1, -1}[r.IntN(3)]
						}
					}
					for len(changes) < few+r.IntN(4*few) {
						changes[item{r.IntN(40), r.IntN(100)}] = int64(1 + r.IntN(2)*r.IntN(3))
					}
					told := map[item]int64{}
					err := all.addAll(batchOf(all, changes), i, func(x addition[item], sum int64) error {
						require.Equal(t, changes[x.record], x.weight)
						var have int64
						for y, m := range all.group(x.record.key) {
							if y == x.record && int(m.iteration) == i {
								have = m.weight
							}
						}
						require.Equal(t, have, sum, "%v", x.record)
						told[x.record] = sum
						return nil
					})
					require.NoError(t, err)
					sums := map[item]int64{}
					for x, w := range changes {
						sums[x], err = one.add(one.hash(x), x, i, w)
						require.NoError(t, err)
					}
					require.Equal(t, sums, told)
					require.Equal(t, contents(one), contents(all), "round %d", round)
					if round%3 == 2 {
						all.undo()
						one.undo()
						require.Equal(t, before, contents(all), "round %d is not undone", round)
					}
					all.commit()
					one.commit()
					checkOrder(t, all)
				}
			})
		}
	}
}

// Whatever stops many changes, what they did is undone.
func Test_U_Trace_AddAllStops(t *testing.T) {
	piecesOf(t, 64)
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprint(workers), func(t *testing.T) { addAllStops(t, workers) })
	}
}

func addAllStops(t *testing.T, workers int) {
	c := NewCircuit()
	require.NoError(t, c.Workers(workers))
	tr := newSet[int](attach(c, "test"))
	first := ZSet[int]{}
	for i := range 3000 {
		first[i] = 1
	}
	first[7] = math.MaxInt64
	require.NoError(t, tr.addAll(batchOf(tr, first), 0, nil))
	tr.commit()
	second := ZSet[int]{}
	for i := range 4000 {
		second[i] = 1 - 2*int64(i%2)
	}
	stop := errors.New("stop")
	for name, x := range map[string]struct {
		tell func(addition[int], int64) error
		want error
	}{
		"overflow": {nil, nil},
		"told":     {func(x addition[int], _ int64) error { return map[bool]error{true: stop}[x.record == 1234] }, stop},
	} {
		if name == "overflow" {
			second[7], x.want = 1, ErrOverflow
		} else {
			second[7] = -1
		}
		require.ErrorIs(t, tr.addAll(batchOf(tr, second), 0, x.tell), x.want, name)
		tr.undo()
		n := 0
		for r, m := range tr.all() {
			require.Equal(t, first[r], m.weight, "%s: %d", name, r)
			n++
		}
		require.Len(t, first, n, name)
		require.Equal(t, n, tr.size(), name)
		checkOrder(t, tr)
	}
}

func checkOrder[K, T comparable](t *testing.T, tr *trace[K, T]) {
	t.Helper()
	var last place
	for i, p := range tr.pages {
		require.NotEmpty(t, p.records, "page %d", i)
		require.Less(t, len(p.records), largestPage, "page %d", i)
		require.Len(t, p.high, len(p.records), "page %d", i)
		for n, r := range p.records {
			at := place{tr.place(tr.hash(r), r), p.at(n).iteration}
			if at.before(last) || i > 0 && at.before(p.from) || p.high[n] != uint32(at.hash>>32) {
				t.Fatalf("page %d, entry %d is out of place", i, n)
			}
			last = at
		}
	}
}

// Pages stay in order, neither too large nor many for what they hold, and leave
// out the columns that say nothing.
func Test_U_Trace_Pages(t *testing.T) {
	tr := newSet[int](attach(NewCircuit(), "test"))
	check := func(most int) {
		t.Helper()
		checkOrder(t, tr)
		require.LessOrEqual(t, len(tr.pages), most, "pages for %d entries", tr.size())
	}
	const n = 50_000
	for i := range n {
		_, err := tr.add(tr.hash(i), i, 0, 1)
		require.NoError(t, err)
	}
	check(n / (largestPage / 2))
	for _, p := range tr.pages {
		require.Nil(t, p.weights, "a set")
		require.Nil(t, p.iterations, "outside of loops")
	}
	for i := range n - 1000 {
		_, err := tr.add(tr.hash(i), i, 0, -1)
		require.NoError(t, err)
	}
	check(1000/(largestPage/16) + 1)
	for i := range 1000 {
		_, err := tr.add(tr.hash(n-1-i), n-1-i, 0, -1)
		require.NoError(t, err)
	}
	check(0)
}
