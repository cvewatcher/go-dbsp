// Package oracle judges the library. It draws programs from bytes, evaluates them
// from scratch, and compares.
//
// The evaluator is written from the definitions, on plain maps, and calls nothing
// of the library: a fault that both would share would stay hidden.
package oracle

import (
	"fmt"
	"maps"

	"github.com/cvewatcher/go-dbsp"
)

type fact struct{ A, B int }

type relation map[fact]int64

const (
	opJoin = iota // a(x,y), b(y,z) -> (x,z)
	opSwap
	opProject // (x,y) -> (x,0)
	opFilter  // x != y
	opFlatMap // (x,y) -> (x,x), (y,x)
	opPlus
	opNegate
	opDistinct
	opAntiJoin // a(x,_) without b(x,_)
	loopOps    // number of those that a loop accepts

	opCount = iota - 1 // by x
	opLeast
	allOps
)

type op struct{ kind, a, b int }

// program is a list of operators. Each reads streams of a lower number: 0 is an
// Input, 1 a SetInput, then come the variables if there are, then the operators.
type program struct {
	ops       []op
	variables int // the last operators define them; 0 for a circuit without loop
}

func (p program) first() int { return 2 + p.variables }

func swap(f fact) fact           { return fact{f.B, f.A} }
func project(f fact) fact        { return fact{f.A, 0} }
func keep(f fact) bool           { return f.A != f.B }
func spread(f fact) []fact       { return []fact{{f.A, f.A}, {f.B, f.A}} }
func byA(f fact) int             { return f.A }
func byB(f fact) int             { return f.B }
func compose(f, g fact) fact     { return fact{f.A, g.B} }
func compareFacts(f, g fact) int { return 10*(f.A-g.A) + f.B - g.B }

// apply gives the result of one operator on whole relations.
func (o op) apply(a, b relation) relation {
	out := relation{}
	switch o.kind {
	case opJoin:
		for f, v := range a {
			for g, w := range b {
				if f.B == g.A {
					out[fact{f.A, g.B}] += v * w
				}
			}
		}
	case opSwap:
		for f, w := range a {
			out[fact{f.B, f.A}] += w
		}
	case opProject:
		for f, w := range a {
			out[fact{f.A, 0}] += w
		}
	case opFilter:
		for f, w := range a {
			if f.A != f.B {
				out[f] += w
			}
		}
	case opFlatMap:
		for f, w := range a {
			out[fact{f.A, f.A}] += w
			out[fact{f.B, f.A}] += w
		}
	case opPlus:
		for f, w := range a {
			out[f] += w
		}
		for f, w := range b {
			out[f] += w
		}
	case opNegate:
		for f, w := range a {
			out[f] -= w
		}
	case opDistinct:
		for f, w := range a {
			if w > 0 {
				out[f] = 1
			}
		}
	case opAntiJoin:
		for f, w := range a {
			var denied int64
			for g, v := range b {
				if g.A == f.A {
					denied += v
				}
			}
			if denied <= 0 {
				out[f] = w
			}
		}
	case opCount:
		for f := range a {
			var n int64
			for g, w := range a {
				if g.A == f.A {
					n += w
				}
			}
			out[fact{f.A, int(n)}] = 1
		}
	case opLeast:
		for f, w := range a {
			least := w > 0
			for g, v := range a {
				if v > 0 && g.A == f.A && g.B < f.B {
					least = false
				}
			}
			if least {
				out[f] = 1
			}
		}
	}
	maps.DeleteFunc(out, func(_ fact, w int64) bool { return w == 0 })
	return out
}

type verdict int

const (
	settles verdict = iota
	never
	tooLarge // weights near 64 bits, or a loop too long to follow
)

// evaluate gives the relations of the variables, or of each operator when there
// is no loop.
func (p program) evaluate(in [2]relation) ([]relation, verdict) {
	variables := make([]relation, p.variables)
	seen := map[[2]uint32]bool{}
	for {
		s := append([]relation{in[0], in[1]}, variables...)
		for _, o := range p.ops {
			r := o.apply(s[o.a], s[o.b])
			for _, w := range r {
				if w > 1e9 || w < -1e9 {
					return nil, tooLarge
				}
			}
			s = append(s, r)
		}
		if p.variables == 0 {
			return s[2:], settles
		}

		same := true
		next := make([]relation, p.variables)
		var state [2]uint32
		for v := range next {
			next[v] = op{kind: opDistinct}.apply(s[len(s)-1-v], nil)
			same = same && maps.Equal(next[v], variables[v])
			for f := range next[v] {
				state[v] |= 1 << (5*f.A + f.B)
			}
		}
		if same {
			return next, settles
		}
		// The next values depend on the present ones only: a loop that comes back
		// to a value goes round for ever.
		if seen[state] {
			return nil, never
		}
		if seen[state] = true; len(seen) > 300 {
			return nil, tooLarge
		}
		variables = next
	}
}

// machine is a program built with the library.
type machine struct {
	*dbsp.Circuit
	weights *dbsp.Input[fact]
	facts   *dbsp.SetInput[fact]
	outputs []*dbsp.Output[fact]
}

// index is that of a stream by one of its two fields, shared by all the joins.
type index map[*dbsp.Stream[fact]]*dbsp.Index[int, fact]

func (x index) of(s *dbsp.Stream[fact], key func(fact) int) *dbsp.Index[int, fact] {
	if x[s] == nil {
		x[s] = dbsp.IndexBy(s, key)
	}
	return x[s]
}

func (o op) build(a, b *dbsp.Stream[fact], firsts, seconds index) *dbsp.Stream[fact] {
	switch o.kind {
	case opJoin:
		return dbsp.JoinIndexed(seconds.of(a, byB), firsts.of(b, byA), compose)
	case opSwap:
		return dbsp.Map(a, swap)
	case opProject:
		return dbsp.Map(a, project)
	case opFilter:
		return dbsp.Filter(a, keep)
	case opFlatMap:
		return dbsp.FlatMap(a, spread)
	case opPlus:
		return dbsp.Plus(a, b)
	case opNegate:
		return dbsp.Negate(a)
	case opDistinct:
		return dbsp.Distinct(a)
	case opAntiJoin:
		return dbsp.AntiJoin(a, b, byA, byA)
	case opCount:
		groups := dbsp.Reduce(a, byA, dbsp.Count[fact])
		return dbsp.Map(groups, func(g dbsp.Group[int, int64]) fact { return fact{g.Key, int(g.Result)} })
	default: // opLeast
		groups := dbsp.Reduce(a, byA, dbsp.Least(compareFacts))
		return dbsp.Map(groups, func(g dbsp.Group[int, fact]) fact { return g.Result })
	}
}

func (p program) build() (*machine, error) {
	c := dbsp.NewCircuit()
	m := &machine{Circuit: c, weights: dbsp.NewInput[fact](c, "weights"), facts: dbsp.NewSetInput[fact](c, "facts")}
	streams := []*dbsp.Stream[fact]{m.weights.Stream, m.facts.Stream}
	var results []*dbsp.Stream[fact]
	firsts, seconds := index{}, index{}
	body := func() {
		for _, o := range p.ops {
			streams = append(streams, o.build(streams[o.a], streams[o.b], firsts, seconds))
		}
	}
	if p.variables == 0 {
		body()
		results = streams[2:]
	} else {
		results = dbsp.Loop(c, func(l *dbsp.LoopBody) (r []*dbsp.Stream[fact]) {
			var variables []*dbsp.Variable[fact]
			for range p.variables {
				v := dbsp.NewVariable[fact](l, "")
				variables, streams = append(variables, v), append(streams, v.Stream)
			}
			body()
			for i, v := range variables {
				v.Define(streams[len(streams)-1-i])
				r = append(r, v.Result())
			}
			return r
		})
	}
	for _, s := range results {
		m.outputs = append(m.outputs, dbsp.NewOutput(s, ""))
	}
	if err := c.Build(); err != nil {
		return nil, fmt.Errorf("%+v: %w", p, err)
	}
	return m, nil
}

// change is what happens to a record of one input. The SetInput takes the sign.
type change struct {
	input  int
	record fact
	weight int64
}

func (m *machine) give(changes []change) error {
	for _, ch := range changes {
		var err error
		switch {
		case ch.input == 0:
			err = m.weights.Add(ch.record, ch.weight)
		case ch.weight > 0:
			err = m.facts.Insert(ch.record)
		default:
			err = m.facts.Delete(ch.record)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func after(in [2]relation, changes []change) [2]relation {
	out := [2]relation{maps.Clone(in[0]), maps.Clone(in[1])}
	for _, ch := range changes {
		switch {
		case ch.input == 0:
			out[0][ch.record] += ch.weight
		case ch.weight > 0:
			out[1][ch.record] = 1
		default:
			delete(out[1], ch.record)
		}
	}
	maps.DeleteFunc(out[0], func(_ fact, w int64) bool { return w == 0 })
	return out
}

// changes are those of the outputs, over the last step.
func (m *machine) changes() (out []dbsp.ZSet[fact]) {
	for _, o := range m.outputs {
		out = append(out, o.Change())
	}
	return out
}

const (
	// MaxSize is the length of an input beyond which it is not tried.
	MaxSize = 120 // Go counts an execution over one second as a failure

	enough = 5_000_000 // for every test that settles; it bounds the memory of a faulty library
	tooFew = 4_000     // for a loop that never settles: several times the most that one that does was seen to take
)

// decode makes a program of any bytes. The records are few, for joins to meet.
func decode(b []byte, kinds, maxOps int, loop bool) (program, [][]change, bool) {
	if len(b) < 2 || len(b) > MaxSize {
		return program{}, nil, false
	}
	var p program
	n := 1 + int(b[0])%maxOps
	if loop {
		p.variables = 1 + int(b[1])%min(2, n)
	}
	if b = b[2:]; len(b) < 3*n {
		return program{}, nil, false
	}
	for i := range n {
		streams := p.first() + i
		p.ops = append(p.ops, op{int(b[0]) % kinds, int(b[1]) % streams, int(b[2]) % streams})
		b = b[3:]
	}
	steps := [][]change{nil}
	for ; len(b) >= 2; b = b[2:] {
		w := int64(b[1]%8) - 3
		if w == 0 || w == 4 {
			steps = append(steps, nil)
			continue
		}
		r := int(b[0]) % 50
		last := len(steps) - 1
		steps[last] = append(steps[last], change{r / 25, fact{r % 25 / 5, r % 5}, w})
	}
	return p, steps, true
}

// encode is the converse, for the first corpus. A weight is from -3 to 3.
func encode(p program, steps ...[]change) []byte {
	small := func(n int) byte { return byte(n) } // #nosec G115 -- the programs of seeds.go
	b := []byte{small(len(p.ops) - 1), small(max(p.variables, 1) - 1)}
	for _, o := range p.ops {
		b = append(b, small(o.kind), small(o.a), small(o.b))
	}
	for i, s := range steps {
		if i > 0 {
			b = append(b, 0, 3)
		}
		for _, ch := range s {
			b = append(b, small(25*ch.input+5*ch.record.A+ch.record.B), small(int(ch.weight)+3))
		}
	}
	return b
}

func difference(now, before relation) dbsp.ZSet[fact] {
	z := dbsp.ZSet[fact]{}
	for f, w := range now {
		z[f] = w - before[f]
	}
	for f, w := range before {
		z[f] = now[f] - w
	}
	maps.DeleteFunc(z, func(_ fact, w int64) bool { return w == 0 })
	return z
}
