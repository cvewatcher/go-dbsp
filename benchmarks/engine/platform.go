package main

import (
	"iter"
	"log"
	"slices"
	"strings"

	"github.com/rhizophora/go-dbsp"
)

// What an attacker gets of a platform. A service s contains a library l, by itself
// or through others. A library has a vulnerability v, which a statement (VEX) may
// declare not exploitable in a service.
//
//	contains(s,l)    :- uses(s,l).
//	contains(s,m)    :- contains(s,l), dep(l,m).
//	affected(s,v)    :- contains(s,l), vulnerable(l,v).
//	exploitable(s,v) :- affected(s,v), not vex(s,v).
//	weak(s,k)        :- exploitable(s,v), effect(v,k).
//	leaky(s)         :- exploitable(s,v), leaks(v).
//	allowed(s,d)     :- calls(s,d), not deny(s,d).
//	valid(c,d)       :- opens(c,d), not revoked(c).
//
//	net(d)   :- exposed(d).
//	net(d)   :- owned(s), allowed(s,d).
//	owned(d) :- net(d), weak(d,k).            one rule for each class k
//	owned(d) :- login(c,d), net(d).
//	knows(c) :- owned(s), holds(s,c).
//	knows(c) :- net(s), leaky(s), holds(s,c).
//	login(c,d) :- knows(c), valid(c,d).
//
// The result has the states of the attacker, net, owned and knows, and the steps that
// lead to them.
const (
	isNet uint32 = iota
	isOwned
	isKnown
	byMove    // from owned(s) to net(d)
	byExploit // from net(d) to owned(d), with v
	byTheft   // from owned(s) to knows(c)
	byLogin   // from knows(c) to owned(d)
)

// classes counts those that the facts mention.
func classes(steps []step) uint32 {
	var n uint32
	for _, s := range steps {
		for _, x := range s.changes {
			if x.relation == "effect" {
				n = max(n, x.to+1)
			}
		}
	}
	return n
}

func libraryPlatform(steps []step) engine {
	c := dbsp.NewCircuit()
	in := map[string]*dbsp.SetInput[pair]{}
	for _, name := range strings.Fields("uses dep vulnerable vex effect leaks calls deny opens revoked exposed holds") {
		in[name] = dbsp.NewSetInput[pair](c, name)
	}
	of := func(name string) *dbsp.Stream[pair] { return in[name].Stream }
	itself := func(p pair) pair { return p }

	contains := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[pair] {
		contains := dbsp.NewVariable[pair](l, "contains")
		contains.Define(dbsp.Plus(of("uses"), dbsp.Join(contains.Stream, of("dep"), to, from,
			func(s, d pair) pair { return pair{s.from, d.to} })))
		return contains.Result()
	})
	affected := dbsp.Distinct(dbsp.Join(contains, of("vulnerable"), to, from,
		func(s, v pair) pair { return pair{s.from, v.to} }))
	exploitable := dbsp.AntiJoin(affected, of("vex"), itself, itself)
	exploits := dbsp.IndexBy(exploitable, to)
	weak := dbsp.Distinct(dbsp.JoinIndexed(exploits, dbsp.IndexBy(of("effect"), from),
		func(s, k pair) pair { return pair{s.from, k.to} }))
	leaky := dbsp.Distinct(dbsp.JoinIndexed(exploits, dbsp.IndexBy(of("leaks"), from),
		func(s, _ pair) uint32 { return s.from }))
	holds := dbsp.IndexBy(of("holds"), from)
	leaked := dbsp.IndexBy(dbsp.JoinIndexed(holds, dbsp.IndexBy(leaky, one), func(h pair, _ uint32) pair { return h }), from)
	allowed := dbsp.IndexBy(dbsp.AntiJoin(of("calls"), of("deny"), itself, itself), from)
	valid := dbsp.IndexBy(dbsp.AntiJoin(of("opens"), of("revoked"), from, from), from)

	var byClass []*dbsp.Index[uint32, uint32]
	for k := range classes(steps) {
		byClass = append(byClass, dbsp.IndexBy(dbsp.Map(dbsp.Filter(weak, func(w pair) bool { return w.to == k }), from), one))
	}

	type states struct{ net, owned, knows *dbsp.Stream[uint32] }
	same := func(d, _ uint32) uint32 { return d }
	got := dbsp.Loop(c, func(l *dbsp.LoopBody) states {
		net := dbsp.NewVariable[uint32](l, "net")
		owned := dbsp.NewVariable[uint32](l, "owned")
		knows := dbsp.NewVariable[uint32](l, "knows")
		reached, held, known := dbsp.IndexBy(net.Stream, one), dbsp.IndexBy(owned.Stream, one), dbsp.IndexBy(knows.Stream, one)

		net.Define(dbsp.Plus(dbsp.Map(of("exposed"), from), dbsp.JoinIndexed(held, allowed, target)))
		var ways []*dbsp.Stream[uint32]
		for _, weak := range byClass {
			ways = append(ways, dbsp.JoinIndexed(reached, weak, same))
		}
		login := dbsp.IndexBy(dbsp.JoinIndexed(known, valid, target), one)
		owned.Define(dbsp.Plus(dbsp.JoinIndexed(login, reached, same), ways...))
		knows.Define(dbsp.Plus(dbsp.JoinIndexed(held, holds, target), dbsp.JoinIndexed(reached, leaked, target)))
		return states{net.Result(), owned.Result(), knows.Result()}
	})

	state := func(s *dbsp.Stream[uint32], by uint32) *dbsp.Stream[record] {
		return dbsp.Map(s, func(x uint32) record { return record{x, 0, by} })
	}
	through := func(s *dbsp.Index[uint32, uint32], p *dbsp.Index[uint32, pair], by uint32) *dbsp.Stream[record] {
		return dbsp.JoinIndexed(s, p, func(_ uint32, p pair) record { return record{p.from, p.to, by} })
	}
	reached, held := dbsp.IndexBy(got.net, one), dbsp.IndexBy(got.owned, one)
	login := dbsp.IndexBy(through(dbsp.IndexBy(got.knows, one), valid, byLogin), func(r record) uint32 { return r.to })
	out := dbsp.NewOutput(dbsp.Plus(state(got.net, isNet), state(got.owned, isOwned), state(got.knows, isKnown),
		through(held, allowed, byMove), through(reached, dbsp.IndexBy(exploitable, from), byExploit), through(held, holds, byTheft),
		dbsp.JoinIndexed(login, reached, func(r record, _ uint32) record { return r })), "graph")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}
	return func(changes []change) iter.Seq2[record, int64] {
		for _, x := range changes {
			give(in[x.relation], x.pair, x.weight)
		}
		advance(c)
		return func(yield func(record, int64) bool) {
			for r, w := range out.Change() {
				if !yield(r, w) {
					return
				}
			}
		}
	}
}

func one(x uint32) uint32            { return x }
func target(_ uint32, p pair) uint32 { return p.to }

// scratchPlatform goes through the rules in order, each once: libraries first, then
// the attacker.
func scratchPlatform([]step) engine {
	of := map[string]lists{}
	for _, name := range strings.Fields("uses dep vulnerable vex effect leaks calls deny opens revoked exposed holds") {
		of[name] = lists{}
	}
	before := map[record]bool{}
	return func(changes []change) iter.Seq2[record, int64] {
		for _, x := range changes {
			of[x.relation].apply(x.pair, x.weight)
		}
		now := make(map[record]bool, len(before))
		net, owned, knows := map[uint32]bool{}, map[uint32]bool{}, map[uint32]bool{}
		var newNet, newOwned, newKnown []uint32
		reach := func(d uint32) {
			if !net[d] {
				net[d] = true
				newNet = append(newNet, d)
			}
		}
		own := func(d uint32) {
			if !owned[d] {
				owned[d] = true
				newOwned = append(newOwned, d)
			}
		}
		learn := func(c uint32) {
			if !knows[c] {
				knows[c] = true
				newKnown = append(newKnown, c)
			}
		}
		opened := map[uint32]bool{} // services that a known credential opens
		// Only the services that the attacker reaches have their libraries examined.
		visit := func(d uint32) {
			seen := map[uint32]bool{}
			stack := slices.Clone(of["uses"][d])
			for len(stack) > 0 {
				l := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if seen[l] {
					continue
				}
				seen[l] = true
				stack = append(stack, of["dep"][l]...)
				for _, v := range of["vulnerable"][l] {
					if slices.Contains(of["vex"][d], v) {
						continue
					}
					now[record{d, v, byExploit}] = true
					if len(of["effect"][v]) > 0 {
						own(d)
					}
					if len(of["leaks"][v]) > 0 {
						for _, c := range of["holds"][d] {
							learn(c)
						}
					}
				}
			}
			if opened[d] {
				own(d)
			}
		}
		for d, x := range of["exposed"] {
			if len(x) > 0 {
				reach(d)
			}
		}
		for len(newNet)+len(newOwned)+len(newKnown) > 0 {
			nets, owns, knowns := newNet, newOwned, newKnown
			newNet, newOwned, newKnown = nil, nil, nil
			for _, d := range nets {
				now[record{d, 0, isNet}] = true
				visit(d)
			}
			for _, s := range owns {
				now[record{s, 0, isOwned}] = true
				for _, d := range of["calls"][s] {
					if !slices.Contains(of["deny"][s], d) {
						now[record{s, d, byMove}] = true
						reach(d)
					}
				}
				for _, c := range of["holds"][s] {
					now[record{s, c, byTheft}] = true
					learn(c)
				}
			}
			for _, c := range knowns {
				now[record{c, 0, isKnown}] = true
				if len(of["revoked"][c]) > 0 {
					continue
				}
				for _, d := range of["opens"][c] {
					opened[d] = true
					if net[d] {
						own(d)
					}
				}
			}
		}
		for c := range knows {
			if len(of["revoked"][c]) == 0 {
				for _, d := range of["opens"][c] {
					if net[d] {
						now[record{c, d, byLogin}] = true
					}
				}
			}
		}
		out := difference(before, now)
		before = now
		return func(yield func(record, int64) bool) {
			for r, w := range out {
				if !yield(r, w) {
					return
				}
			}
		}
	}
}
