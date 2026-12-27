package dbsp

import (
	"errors"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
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

func TestTraceIsAMap(t *testing.T) {
	type entry struct {
		item
		iteration int
	}
	for name, weaken := range hashes {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(1, 1))
			tr := newTrace(attach(NewCircuit(), "test"), func(x item) int { return x.key })
			strong := tr.hash
			tr.hash = func(k int, x item) uint64 { return weaken(strong(k, x)) }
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
					if _, err := tr.add(e.item, e.iteration, w); err != nil {
						t.Fatal(err)
					}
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
					if got[e] != 0 || m.weight == 0 {
						t.Fatalf("%v is there twice, or weighs 0", e)
					}
					got[e] = m.weight
				}
				if len(got) != len(want) || tr.size() != len(want) {
					t.Fatalf("%d entries, %d announced, want %d", len(got), tr.size(), len(want))
				}
				for e, w := range want {
					if got[e] != w {
						t.Fatalf("%v weighs %d, want %d", e, got[e], w)
					}
				}
				for k := range 21 {
					n := 0
					for x, m := range tr.group(k) {
						if x.key != k || want[entry{x, int(m.iteration)}] != m.weight {
							t.Fatalf("group %d has %v, %v", k, x, m)
						}
						n++
					}
					for e := range want {
						if e.key == k {
							n--
						}
					}
					if n != 0 {
						t.Fatalf("group %d: %d entries too many", k, n)
					}
				}
				for range 50 {
					x, after, upTo := item{r.IntN(5), 0}, r.IntN(200)-1, r.IntN(400)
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
					gotSum, gotNext, err := tr.history(x, int32(after), int32(max(after, upTo)))
					if after <= upTo && (err != nil || gotSum != sum || int(gotNext) != next) {
						t.Fatalf("history of %v in ]%d, %d]: %d then %d, %v, want %d then %d", x, after, upTo, gotSum, gotNext, err, sum, next)
					}
				}
			}
		})
	}
}

// Many changes at once give what they give one by one, to the trace, to who is
// told, and when they are undone.
func TestAddAll(t *testing.T) {
	type entry struct {
		item
		iteration int32
	}
	contents := func(tr *trace[int, item]) map[entry]int64 {
		out := map[entry]int64{}
		for x, m := range tr.all() {
			if e := (entry{x, m.iteration}); out[e] != 0 || m.weight == 0 {
				t.Fatalf("%v is there twice, or weighs 0", e)
			}
			out[entry{x, m.iteration}] = m.weight
		}
		if tr.size() != len(out) {
			t.Fatalf("%d entries, %d announced", len(out), tr.size())
		}
		return out
	}
	for name, weaken := range hashes {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(2, 2))
			c := NewCircuit()
			all, one := newTrace(attach(c, "all"), func(x item) int { return x.key }), newTrace(attach(c, "one"), func(x item) int { return x.key })
			strong := all.hash
			all.hash = func(k int, x item) uint64 { return weaken(strong(k, x)) }
			one.hash = all.hash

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
				err := all.addAll(changes, i, func(x item, w, sum int64) error {
					if w != changes[x] {
						t.Fatalf("told %d of %v, want %d", w, x, changes[x])
					}
					var have int64
					for y, m := range all.group(x.key) {
						if y == x && int(m.iteration) == i {
							have = m.weight
						}
					}
					if have != sum {
						t.Fatalf("told a sum of %d for %v, which weighs %d", sum, x, have)
					}
					told[x] = sum
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				for x, w := range changes {
					sum, err := one.add(x, i, w)
					if err != nil {
						t.Fatal(err)
					}
					if got, ok := told[x]; !ok || got != sum {
						t.Fatalf("told %d for %v, want %d", got, x, sum)
					}
				}
				if got, want := contents(all), contents(one); !maps.Equal(got, want) {
					t.Fatalf("round %d: %d entries, want %d", round, len(got), len(want))
				}
				if round%3 == 2 {
					all.undo()
					one.undo()
					if !maps.Equal(contents(all), before) {
						t.Fatalf("round %d is not undone", round)
					}
				}
				all.commit()
				one.commit()
				checkOrder(t, all)
			}
		})
	}
}

// Whatever stops many changes, what they did is undone.
func TestAddAllStops(t *testing.T) {
	tr := newTrace(attach(NewCircuit(), "test"), itself[int])
	first := ZSet[int]{}
	for i := range 3000 {
		first[i] = 1
	}
	first[7] = math.MaxInt64
	if err := tr.addAll(first, 0, nil); err != nil {
		t.Fatal(err)
	}
	tr.commit()
	second := ZSet[int]{}
	for i := range 4000 {
		second[i] = 1 - 2*int64(i%2)
	}
	stop := errors.New("stop")
	for name, x := range map[string]struct {
		tell func(int, int64, int64) error
		want error
	}{
		"overflow": {nil, nil},
		"told":     {func(r int, _, _ int64) error { return map[bool]error{true: stop}[r == 1234] }, stop},
	} {
		if name == "overflow" {
			second[7], x.want = 1, ErrOverflow
		} else {
			second[7] = -1
		}
		if err := tr.addAll(second, 0, x.tell); !errors.Is(err, x.want) {
			t.Fatalf("%s: got %v", name, err)
		}
		tr.undo()
		n := 0
		for r, m := range tr.all() {
			if m.weight != first[r] {
				t.Fatalf("%s: %d weighs %d", name, r, m.weight)
			}
			n++
		}
		if n != len(first) || tr.size() != n {
			t.Fatalf("%s: %d entries, %d announced", name, n, tr.size())
		}
		checkOrder(t, tr)
	}
}

func checkOrder[K, T comparable](t *testing.T, tr *trace[K, T]) {
	t.Helper()
	var last place
	for i, p := range tr.pages {
		if n := len(p.records); n == 0 || n >= largestPage || len(p.high) != n {
			t.Fatalf("page %d has %d records and %d hashes", i, n, len(p.high))
		}
		for n, r := range p.records {
			at := place{tr.hash(tr.key(r), r), p.at(n).iteration}
			if at.before(last) || i > 0 && at.before(p.from) || p.high[n] != uint32(at.hash>>32) {
				t.Fatalf("page %d, entry %d is out of place", i, n)
			}
			last = at
		}
	}
}

// Pages stay in order, neither too large nor many for what they hold, and leave
// out the columns that say nothing.
func TestPages(t *testing.T) {
	tr := newTrace(attach(NewCircuit(), "test"), itself[int])
	check := func(most int) {
		t.Helper()
		checkOrder(t, tr)
		if len(tr.pages) > most {
			t.Fatalf("%d pages for %d entries", len(tr.pages), tr.size())
		}
	}
	const n = 50_000
	for i := range n {
		if _, err := tr.add(i, 0, 1); err != nil {
			t.Fatal(err)
		}
	}
	check(n / (largestPage / 2))
	if slices.ContainsFunc(tr.pages, func(p *page[int]) bool { return p.weights != nil || p.iterations != nil }) {
		t.Fatal("a set has columns for weights or iterations")
	}
	for i := range n - 1000 {
		if _, err := tr.add(i, 0, -1); err != nil {
			t.Fatal(err)
		}
	}
	check(1000/(largestPage/16) + 1)
	for i := range 1000 {
		if _, err := tr.add(n-1-i, 0, -1); err != nil {
			t.Fatal(err)
		}
	}
	check(0)
}
