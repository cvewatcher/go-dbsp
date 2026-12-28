package main

import (
	"iter"
	"maps"
	"slices"

	"github.com/amritraj7237/ddflow-go/reach"
	"github.com/amritraj7237/ddflow-go/zset"
)

func ddflow([]step) engine {
	c := reach.New()
	return func(changes []change) iter.Seq2[record, int64] {
		in := zset.ZSet[reach.Edge]{}
		for _, x := range changes {
			in.Add(reach.Edge{From: int(x.from), To: int(x.to)}, int(x.weight))
		}
		out := c.Apply(in)
		return func(yield func(record, int64) bool) {
			for e, w := range out {
				if !yield(record{uint32(e.From), uint32(e.To), 0}, int64(w)) { // #nosec G115 -- comes from an uint32
					return
				}
			}
		}
	}
}

// lists maps a host or a vulnerability to what goes with it.
type lists map[uint32][]uint32

func (l lists) apply(p pair, weight int64) {
	if weight > 0 {
		l[p.from] = append(l[p.from], p.to)
	} else {
		l[p.from] = slices.DeleteFunc(l[p.from], func(x uint32) bool { return x == p.to })
	}
}

// scratchClosure is the program that one would write for this query alone: a
// traversal from each host, then a comparison with the previous answer.
func scratchClosure([]step) engine {
	next := lists{}
	before := map[record]bool{}
	return func(changes []change) iter.Seq2[record, int64] {
		for _, x := range changes {
			next.apply(x.pair, x.weight)
		}
		now := make(map[record]bool, len(before))
		var stack []uint32
		for start := range next {
			stack = append(stack[:0], start)
			for len(stack) > 0 {
				host := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				for _, to := range next[host] {
					if !now[record{start, to, 0}] {
						now[record{start, to, 0}] = true
						stack = append(stack, to)
					}
				}
			}
		}
		out := difference(before, now)
		before = now
		return maps.All(out)
	}
}

// scratchAttack does the same for the attack graph, with one traversal.
func scratchAttack([]step) engine {
	next, runs := lists{}, lists{}
	exploitable, starts := map[uint32]bool{}, map[uint32]bool{}
	before := map[record]bool{}
	return func(changes []change) iter.Seq2[record, int64] {
		for _, x := range changes {
			switch x.relation {
			case "link":
				next.apply(x.pair, x.weight)
			case "runs":
				runs.apply(x.pair, x.weight)
			case "exploitable":
				exploitable[x.from] = x.weight > 0
			case "start":
				starts[x.from] = x.weight > 0
			}
		}
		now := make(map[record]bool, len(before))
		held := map[uint32]bool{}
		var stack []uint32
		for host, is := range starts {
			if is {
				held[host] = true
				stack = append(stack, host)
			}
		}
		for len(stack) > 0 {
			host := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, to := range next[host] {
				for _, v := range runs[to] {
					if !exploitable[v] {
						continue
					}
					now[record{host, to, v}] = true
					if !held[to] {
						held[to] = true
						stack = append(stack, to)
					}
				}
			}
		}
		out := difference(before, now)
		before = now
		return maps.All(out)
	}
}

func difference(before, now map[record]bool) map[record]int64 {
	out := map[record]int64{}
	for r := range now {
		if !before[r] {
			out[r] = 1
		}
	}
	for r := range before {
		if !now[r] {
			out[r] = -1
		}
	}
	return out
}
