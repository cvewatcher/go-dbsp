package dbsp_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/cvewatcher/go-dbsp"
)

type Edge struct{ From, To int }

func compareEdges(a, b Edge) int { return 100*(a.From-b.From) + a.To - b.To }

// Which node reaches which? The input is a set of edges, and the result all the
// pairs (x, y) such that x reaches y.
func Example() {
	c := dbsp.NewCircuit()
	edges := dbsp.NewSetInput[Edge](c, "edges")
	paths := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[Edge] {
		path := dbsp.NewVariable[Edge](l, "path")
		longer := dbsp.Join(path.Stream, edges.Stream,
			func(p Edge) int { return p.To },
			func(e Edge) int { return e.From },
			func(p, e Edge) Edge { return Edge{p.From, e.To} })
		path.Define(dbsp.Plus(edges.Stream, longer))
		return path.Result()
	})
	out := dbsp.NewOutput(paths, "paths")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	step := func(what string) {
		if err := c.Step(context.Background(), 1000, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Print(what, " gives")
		for p, w := range out.Change().Sorted(compareEdges) {
			fmt.Printf(" %+d(%d,%d)", w, p.From, p.To)
		}
		fmt.Println()
	}

	if err := edges.Insert(Edge{1, 2}, Edge{2, 3}); err != nil {
		log.Fatal(err)
	}
	step("+(1,2) +(2,3)")
	if err := edges.Insert(Edge{1, 3}); err != nil {
		log.Fatal(err)
	}
	step("+(1,3)")
	if err := edges.Insert(Edge{3, 1}); err != nil {
		log.Fatal(err)
	}
	step("+(3,1)")
	if err := edges.Delete(Edge{3, 1}); err != nil {
		log.Fatal(err)
	}
	step("-(3,1)")

	// Output:
	// +(1,2) +(2,3) gives +1(1,2) +1(1,3) +1(2,3)
	// +(1,3) gives
	// +(3,1) gives +1(1,1) +1(2,1) +1(2,2) +1(3,1) +1(3,2) +1(3,3)
	// -(3,1) gives -1(1,1) -1(2,1) -1(2,2) -1(3,1) -1(3,2) -1(3,3)
}

// A step that costs too much is refused as a whole, and the circuit goes on.
func ExampleCircuit_Step() {
	c := dbsp.NewCircuit()
	start := dbsp.NewSetInput[int](c, "start")
	numbers := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[int] {
		n := dbsp.NewVariable[int](l, "n")
		next := dbsp.Map(n.Stream, func(x int) int { return x + 1 }) // for ever
		n.Define(dbsp.Plus(start.Stream, next))
		return n.Result()
	})
	dbsp.NewOutput(numbers, "numbers")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	if err := start.Insert(1); err != nil {
		log.Fatal(err)
	}
	err := c.Step(context.Background(), 10_000, "monday")
	fmt.Println(errors.Is(err, dbsp.ErrBudget), err)

	if err := c.Discard(); err != nil {
		log.Fatal(err)
	}
	err = c.Step(context.Background(), 10_000, "tuesday")
	fmt.Println(err, c.Mark())

	// Output:
	// true define "n": budget spent
	// <nil> tuesday
}

// The caller chooses how a state is written. Here, with encoding/gob.
func ExampleCircuit_Save() {
	build := func() (*dbsp.Circuit, *dbsp.SetInput[string], *dbsp.Output[string]) {
		c := dbsp.NewCircuit()
		in := dbsp.NewSetInput[string](c, "names")
		out := dbsp.NewOutput(dbsp.Distinct(dbsp.Map(in.Stream, func(s string) string { return s[:1] })), "initials")
		if err := c.Build(); err != nil {
			log.Fatal(err)
		}
		return c, in, out
	}

	c, in, _ := build()
	if err := in.Insert("ada", "alan"); err != nil {
		log.Fatal(err)
	}
	if err := c.Step(context.Background(), 100, "offset 41"); err != nil {
		log.Fatal(err)
	}
	var file bytes.Buffer
	enc := gob.NewEncoder(&file)
	s, err := c.State()
	if err != nil {
		log.Fatal(err)
	}
	if err := enc.Encode(s); err != nil {
		log.Fatal(err)
	}
	if err := c.Save(func(e dbsp.Entry) error { return enc.Encode(e) }); err != nil {
		log.Fatal(err)
	}

	// Later, in another process.
	c, in, out := build()
	dec := gob.NewDecoder(&file)
	s = dbsp.State{}
	if err := dec.Decode(&s); err != nil {
		log.Fatal(err)
	}
	if err := c.Load(s, func() (e dbsp.Entry, err error) { err = dec.Decode(&e); return }); err != nil {
		log.Fatal(err)
	}
	fmt.Println("replay what follows", c.Mark())
	if err := in.Delete("ada"); err != nil {
		log.Fatal(err)
	}
	if err := c.Step(context.Background(), 100, "offset 42"); err != nil {
		log.Fatal(err)
	}
	fmt.Println("alan is still there:", len(out.Change()) == 0)

	// Output:
	// replay what follows offset 41
	// alan is still there: true
}

// After changes were lost, the input is told what is present.
func ExampleSetInput_Replace() {
	c := dbsp.NewCircuit()
	in := dbsp.NewSetInput[string](c, "hosts")
	out := dbsp.NewOutput(in.Stream, "hosts")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}
	for _, hosts := range [][]string{{"a", "b"}, {"b", "c"}} {
		if err := in.Replace(slices.Values(hosts)); err != nil {
			log.Fatal(err)
		}
		if err := c.Step(context.Background(), 100, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Println(out.Change())
	}
	// Output:
	// map[a:1 b:1]
	// map[a:-1 c:1]
}

// Two relations that depend on each other, of different types.
func ExampleLoop() {
	type Even int
	type Odd int
	type results struct {
		even *dbsp.Stream[Even]
		odd  *dbsp.Stream[Odd]
	}
	c := dbsp.NewCircuit()
	zero := dbsp.NewSetInput[Even](c, "zero")
	r := dbsp.Loop(c, func(l *dbsp.LoopBody) results {
		even, odd := dbsp.NewVariable[Even](l, "even"), dbsp.NewVariable[Odd](l, "odd")
		small := func(o Odd) bool { return o < 6 }
		even.Define(dbsp.Plus(zero.Stream,
			dbsp.Map(dbsp.Filter(odd.Stream, small), func(o Odd) Even { return Even(o + 1) })))
		odd.Define(dbsp.Map(even.Stream, func(e Even) Odd { return Odd(e + 1) }))
		return results{even.Result(), odd.Result()}
	})
	even, odd := dbsp.NewOutput(r.even, "even"), dbsp.NewOutput(r.odd, "odd")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}
	if err := zero.Insert(0); err != nil {
		log.Fatal(err)
	}
	if err := c.Step(context.Background(), 1000, ""); err != nil {
		log.Fatal(err)
	}
	fmt.Println(even.Change(), odd.Change())
	// Output:
	// map[0:1 2:1 4:1 6:1] map[1:1 3:1 5:1 7:1]
}

// Two joins read the calls by the service that makes them. They share an index,
// instead of remembering the calls once each.
func ExampleIndexBy() {
	type call struct{ From, To string }
	from := func(c call) string { return c.From }
	itself := func(s string) string { return s }
	to := func(_ string, c call) string { return c.To }

	c := dbsp.NewCircuit()
	calls := dbsp.NewSetInput[call](c, "calls")
	exposed := dbsp.NewSetInput[string](c, "exposed")
	broken := dbsp.NewSetInput[string](c, "broken")
	byCaller := dbsp.IndexBy(calls.Stream, from)
	near := dbsp.NewOutput(dbsp.JoinIndexed(dbsp.IndexBy(exposed.Stream, itself), byCaller, to), "near")
	waited := dbsp.NewOutput(dbsp.JoinIndexed(dbsp.IndexBy(broken.Stream, itself), byCaller, to), "waited")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	err := errors.Join(
		calls.Insert(call{"front", "api"}, call{"api", "db"}),
		exposed.Insert("front"),
		broken.Insert("api"),
	)
	if err != nil {
		log.Fatal(err)
	}
	if err := c.Step(context.Background(), 100, ""); err != nil {
		log.Fatal(err)
	}
	fmt.Println("near:", near.Change())
	fmt.Println("waited:", waited.Change())
	// Output:
	// near: map[api:1]
	// waited: map[db:1]
}

// Changes come from a reader, such as a file or a connection, and the change of the
// result goes to a writer.
func ExampleInput_Decode() {
	c := dbsp.NewCircuit()
	units := dbsp.NewInput[string](c, "units")
	out := dbsp.NewOutput(dbsp.Filter(units.Stream, func(name string) bool { return name != "" }), "named")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	r := strings.NewReader(`{"record": "bolt", "weight": 500}
{"record": "bolt", "weight": -30}
{"record": "nut", "weight": 120}`)
	from, to := json.NewDecoder(r), json.NewEncoder(os.Stdout)
	for {
		n, err := units.Decode(from, 2) // the changes of a step
		if err != nil {
			log.Fatal(err)
		}
		if n == 0 {
			break
		}
		if err := c.Step(context.Background(), 100, ""); err != nil {
			log.Fatal(err)
		}
		if err := out.Encode(to); err != nil {
			log.Fatal(err)
		}
	}
	// Output:
	// {"record":"bolt","weight":470}
	// {"record":"nut","weight":120}
}

// message is what a client of a log gives, e.g. that of Kafka.
type message struct {
	offset int64
	value  []byte
}

// batch decodes the messages of a poll, then says that there are no more for now.
type batch []message

func (b *batch) Decode(v any) error {
	if len(*b) == 0 {
		return io.EOF
	}
	m := (*b)[0]
	*b = (*b)[1:]
	return json.Unmarshal(m.value, v)
}

// Changes come from a log of messages. The offset of the last one is the mark of the
// step: a saved state holds it, and tells where to start again.
func ExampleDecoder() {
	c := dbsp.NewCircuit()
	hosts := dbsp.NewSetInput[string](c, "hosts")
	out := dbsp.NewOutput(hosts.Stream, "hosts")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	for _, poll := range []batch{
		{{41, []byte(`{"record": "web", "weight": 1}`)}, {42, []byte(`{"record": "db", "weight": 1}`)}},
		{{43, []byte(`{"record": "web", "weight": -1}`)}},
	} {
		last := poll[len(poll)-1].offset
		if _, err := hosts.Decode(&poll, len(poll)); err != nil {
			log.Fatal(err)
		}
		if err := c.Step(context.Background(), 100, strconv.FormatInt(last, 10)); err != nil {
			log.Fatal(err)
		}
		fmt.Println(c.Mark(), out.Change())
	}
	// Output:
	// 42 map[db:1 web:1]
	// 43 map[web:-1]
}
