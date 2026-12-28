package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
)

// platforms are the setups that need a few GB of memory: they are drawn on demand.
func platforms() []setup {
	var out []setup
	for _, vex := range []int{80, 20} {
		for _, services := range []int{1_000, 10_000, 100_000, 300_000} {
			out = append(out, platform(services, 1, vex))
		}
		for _, classes := range []int{10, 100, 500} {
			out = append(out, platform(10_000, classes, vex))
		}
		out = append(out, platform(100_000, 100, vex))
	}
	return out
}

// platform is a set of services that call each other, hold credentials, and are made
// of libraries. Rules follow from the facts what an attacker gets, see the engines.
// Each class of vulnerabilities has rules of its own. The share of the vulnerabilities
// that statements declare not exploitable, in percents, tells how far the attacker goes.
func platform(services, classes, vex int) setup {
	return setup{
		fmt.Sprintf("platform/services=%d/classes=%d/vex=%d", services, classes, vex),
		fmt.Sprint("platform", services),
		func(r *rand.Rand) (*graph, []step) {
			p := newPlatform(r, services, classes, vex)
			return nil, p.live(r)
		},
	}
}

type facts struct {
	services, libraries, credentials, vulnerabilities, classes int

	list  map[string][]link
	known map[string]map[link]bool
	order []string
	deps  [][]int // of each library
}

func (f *facts) add(relation string, a, b int) bool {
	if f.known[relation] == nil {
		f.known[relation] = map[link]bool{}
		f.order = append(f.order, relation)
	}
	l := link{a, b}
	if f.known[relation][l] {
		return false
	}
	f.known[relation][l] = true
	f.list[relation] = append(f.list[relation], l)
	return true
}

// skewed draws the first numbers more often than the last ones.
func skewed(r *rand.Rand, n int) int { return int(float64(n) * math.Pow(r.Float64(), 3)) }

const levels = 4 // of libraries: those of a level depend on the previous one

func newPlatform(r *rand.Rand, services, classes, vex int) *facts {
	f := &facts{
		services: services, libraries: max(400, services/10), credentials: services / 2, classes: classes,
		list: map[string][]link{}, known: map[string]map[link]bool{},
	}
	f.deps = make([][]int, f.libraries)
	size := f.libraries / levels
	for l := size; l < f.libraries; l++ {
		for range 2 {
			if to := (l/size-1)*size + skewed(r, size); to < l && f.add("dep", l, to) {
				f.deps[l] = append(f.deps[l], to)
			}
		}
	}
	uses := make([][]int, services)
	for s := range services {
		for range 3 {
			l := r.IntN(levels)*size + skewed(r, size)
			if f.add("uses", s, l) {
				uses[s] = append(uses[s], l)
			}
		}
		for range 4 {
			if d := skewed(r, services); d != s {
				f.add("calls", s, d)
			}
		}
		if r.IntN(100) == 0 {
			f.add("exposed", s, 0)
		}
	}
	for _, l := range f.list["calls"] {
		if r.IntN(20) == 0 {
			f.add("deny", l.from, l.to)
		}
	}
	for c := range f.credentials {
		for range 2 {
			f.add("holds", r.IntN(services), c)
		}
		f.add("opens", c, r.IntN(services))
	}
	on := make([][]int, f.libraries)
	for l := range f.libraries {
		if r.IntN(20) == 0 {
			v := f.vulnerability(r)
			f.add("vulnerable", l, v)
			on[l] = append(on[l], v)
		}
	}
	for s := range services {
		for l := range f.closure(uses[s]) {
			for _, v := range on[l] {
				if r.IntN(100) < vex {
					f.add("vex", s, v)
				}
			}
		}
	}
	return f
}

// vulnerability gives a new one: it leaks what the service holds, or gives control of
// it by a way that belongs to a class.
func (f *facts) vulnerability(r *rand.Rand) int {
	v := f.vulnerabilities
	f.vulnerabilities++
	if v%3 == 0 {
		f.add("leaks", v, 0)
	} else {
		f.add("effect", v, r.IntN(f.classes))
	}
	return v
}

func (f *facts) closure(from []int) map[int]bool {
	seen := map[int]bool{}
	for stack := slices.Clone(from); len(stack) > 0; {
		l := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !seen[l] {
			seen[l] = true
			stack = append(stack, f.deps[l]...)
		}
	}
	return seen
}

// live is what happens to the platform. Each event is undone at the next step.
func (f *facts) live(r *rand.Rand) []step {
	var steps []step
	for _, relation := range f.order {
		for part := range slices.Chunk(f.list[relation], 20_000) { // at once, it would need much more memory
			first := step{event: "load"}
			for _, l := range part {
				first.changes = append(first.changes, change{relation, l.from, l.to, 1})
			}
			steps = append(steps, first)
		}
	}
	pick := func(relation string) link { return f.list[relation][r.IntN(len(f.list[relation]))] }
	size := f.libraries / levels
	for range 15 {
		call, cut, exposed := pick("calls"), pick("calls"), r.IntN(f.services)
		for f.known["deny"][call] {
			call = pick("calls")
		}
		for f.known["exposed"][link{exposed, 0}] {
			exposed = r.IntN(f.services)
		}
		vex, bump, v, s := pick("vex"), pick("dep"), f.vulnerabilities, f.services
		to := (bump.from/size - 1) * size
		for f.known["dep"][link{bump.from, to}] {
			to++
		}
		class := r.IntN(f.classes)
		deploy := []change{
			{"uses", s, r.IntN(f.libraries), 1}, {"uses", s, 0, 1},
			{"calls", s, skewed(r, s), 1}, {"calls", r.IntN(s), s, 1}, {"holds", s, r.IntN(f.credentials), 1},
		}
		for _, e := range []step{
			{"vex", []change{{"vex", vex.from, vex.to, -1}}},
			{"policy", []change{{"deny", call.from, call.to, 1}}},
			{"link", []change{{"calls", cut.from, cut.to, -1}}},
			{"revoke", []change{{"revoked", r.IntN(f.credentials), 0, 1}}},
			{"expose", []change{{"exposed", exposed, 0, 1}}},
			{"bump", []change{{"dep", bump.from, bump.to, -1}, {"dep", bump.from, to, 1}}},
			{"deploy", deploy},
			{"cve", []change{{"vulnerable", r.IntN(f.libraries), v, 1}, {"effect", v, class, 1}}},
			{"cve-popular", []change{{"vulnerable", r.IntN(1 + size/100), v, 1}, {"effect", v, class, 1}}},
		} {
			steps = append(steps, e, step{e.event + "-undone", opposite(e.changes)})
		}
	}
	return steps
}
