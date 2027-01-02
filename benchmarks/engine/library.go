package main

import (
	"context"
	"iter"
	"log"
	"math"

	"github.com/rhizophora/go-dbsp"
)

func from(p pair) uint32 { return p.from }
func to(p pair) uint32   { return p.to }

func libraryClosure([]step) engine {
	c := dbsp.NewCircuit()
	links := dbsp.NewSetInput[pair](c, "links")
	out := dbsp.NewOutput(dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[pair] {
		path := dbsp.NewVariable[pair](l, "path")
		longer := dbsp.Join(path.Stream, links.Stream, to, from, func(p, e pair) pair { return pair{p.from, e.to} })
		path.Define(dbsp.Plus(links.Stream, longer))
		return path.Result()
	}), "paths")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}
	return func(changes []change) iter.Seq2[record, int64] {
		for _, x := range changes {
			give(links, x.pair, x.weight)
		}
		advance(c)
		return func(yield func(record, int64) bool) {
			for p, w := range out.Change() {
				if !yield(record{p.from, p.to, 0}, w) {
					return
				}
			}
		}
	}
}

func libraryAttack([]step) engine {
	c := dbsp.NewCircuit()
	links := dbsp.NewSetInput[pair](c, "links")
	runs := dbsp.NewSetInput[pair](c, "runs")
	exploitable := dbsp.NewSetInput[uint32](c, "exploitable")
	start := dbsp.NewSetInput[uint32](c, "start")

	same := func(x uint32) uint32 { return x }
	live := dbsp.Join(runs.Stream, exploitable.Stream, to, same, func(r pair, _ uint32) pair { return r })
	moves := dbsp.Join(links.Stream, live, to, from, func(l, r pair) record { return record{l.from, l.to, r.to} })
	hops := dbsp.Distinct(dbsp.Map(moves, func(m record) pair { return pair{m.from, m.to} }))
	held := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[uint32] {
		held := dbsp.NewVariable[uint32](l, "held")
		held.Define(dbsp.Plus(start.Stream, dbsp.Join(held.Stream, hops, same, from, func(_ uint32, h pair) uint32 { return h.to })))
		return held.Result()
	})
	out := dbsp.NewOutput(dbsp.Join(held, moves, same, func(m record) uint32 { return m.from }, func(_ uint32, m record) record { return m }), "graph")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}
	return func(changes []change) iter.Seq2[record, int64] {
		for _, x := range changes {
			switch x.relation {
			case "link":
				give(links, x.pair, x.weight)
			case "runs":
				give(runs, x.pair, x.weight)
			case "exploitable":
				give(exploitable, x.from, x.weight)
			case "start":
				give(start, x.from, x.weight)
			}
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

func give[T comparable](in *dbsp.SetInput[T], r T, weight int64) {
	set := in.Insert
	if weight < 0 {
		set = in.Delete
	}
	if err := set(r); err != nil {
		log.Fatal(err)
	}
}

func advance(c *dbsp.Circuit) {
	if err := c.Step(context.Background(), math.MaxInt, ""); err != nil {
		log.Fatal(err)
	}
}
