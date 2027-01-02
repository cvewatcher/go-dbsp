// Command pointers tells what each variable of a program may point to, while the
// program is being edited.
package main

import (
	"cmp"
	"context"
	"fmt"
	"log"

	"github.com/rhizophora/go-dbsp"
)

// Line is a line of the program. Its kind is the relation that it is given to.
type Line struct {
	Left, Right string
}

// Points tells that a variable, or an object, may hold the address of an object.
type Points struct {
	From, To string
}

// Address is the object that a line reaches through *, with the variable on its other side.
type Address struct {
	Variable, Object string
}

func main() {
	c := dbsp.NewCircuit()
	news := dbsp.NewSetInput[Line](c, "new")       // left = new right
	assigns := dbsp.NewSetInput[Line](c, "assign") // left = right
	stores := dbsp.NewSetInput[Line](c, "store")   // *left = right
	loads := dbsp.NewSetInput[Line](c, "load")     // left = *right

	left, right := func(l Line) string { return l.Left }, func(l Line) string { return l.Right }
	from := func(p Points) string { return p.From }

	created := dbsp.Map(news.Stream, func(l Line) Points { return Points{l.Left, l.Right} })
	points := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[Points] {
		points := dbsp.NewVariable[Points](l, "points") // of the variables
		holds := dbsp.NewVariable[Points](l, "holds")   // of the objects

		// Four joins look for what a variable points to: they share an index.
		byVariable := dbsp.IndexBy(points.Stream, from)

		assigned := dbsp.JoinIndexed(dbsp.IndexBy(assigns.Stream, right), byVariable,
			func(l Line, p Points) Points { return Points{l.Left, p.To} })

		loaded := dbsp.JoinIndexed(dbsp.IndexBy(loads.Stream, right), byVariable,
			func(l Line, p Points) Address { return Address{l.Left, p.To} })
		read := dbsp.Join(loaded, holds.Stream,
			func(a Address) string { return a.Object }, from,
			func(a Address, h Points) Points { return Points{a.Variable, h.To} })
		points.Define(dbsp.Plus(created, assigned, read))

		// *left = right needs points twice: for the objects behind left, then for what right holds.
		stored := dbsp.JoinIndexed(dbsp.IndexBy(stores.Stream, left), byVariable,
			func(l Line, p Points) Address { return Address{l.Right, p.To} })
		holds.Define(dbsp.JoinIndexed(
			dbsp.IndexBy(stored, func(a Address) string { return a.Variable }), byVariable,
			func(a Address, p Points) Points { return Points{a.Object, p.To} }))

		return points.Result()
	})

	out := dbsp.NewOutput(points, "points")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	step := func(what string) {
		if err := c.Step(context.Background(), 1000, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Println(what)
		for p, w := range out.Change().Sorted(byFrom) {
			fmt.Printf("  %+d %s -> %s\n", w, p.From, p.To)
		}
	}

	// p = new box; q = p; a = new cat; *p = a; b = *q
	if err := news.Insert(Line{"p", "box"}, Line{"a", "cat"}); err != nil {
		log.Fatal(err)
	}
	if err := assigns.Insert(Line{"q", "p"}); err != nil {
		log.Fatal(err)
	}
	if err := stores.Insert(Line{"p", "a"}); err != nil {
		log.Fatal(err)
	}
	if err := loads.Insert(Line{"b", "q"}); err != nil {
		log.Fatal(err)
	}
	step("the program is read")

	if err := assigns.Delete(Line{"q", "p"}); err != nil {
		log.Fatal(err)
	}
	step("q = p is removed")
}

func byFrom(a, b Points) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) }
