// Command stock tells which products of a shop have to be ordered again.
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/cvewatcher/go-dbsp"
)

type Product struct {
	Name    string
	Minimum int64
}

type Level = dbsp.Group[string, int64]

// Shelf is a product that is there.
type Shelf struct {
	Name          string
	Held, Minimum int64
}

func main() {
	c := dbsp.NewCircuit()
	products := dbsp.NewSetInput[Product](c, "products")
	units := dbsp.NewInput[string](c, "units") // the weight of a name is a quantity

	name := func(p Product) string { return p.Name }
	levels := dbsp.Reduce(units.Stream, func(name string) string { return name }, dbsp.Count[string])
	shelves := dbsp.Join(products.Stream, levels, name, func(l Level) string { return l.Key },
		func(p Product, l Level) Shelf { return Shelf{p.Name, l.Result, p.Minimum} })
	enough := dbsp.Filter(shelves, func(s Shelf) bool { return s.Held >= s.Minimum })
	// A product that ran out has no level at all: taking those that do not have
	// enough finds it too.
	low := dbsp.AntiJoin(products.Stream, enough, name, func(s Shelf) string { return s.Name })

	out := dbsp.NewOutput(low, "low")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	step := func(what string) {
		if err := c.Step(context.Background(), 1000, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Println(what)
		for p, w := range out.Change().Sorted(func(a, b Product) int { return strings.Compare(a.Name, b.Name) }) {
			fmt.Printf("  %+d %s\n", w, p.Name)
		}
	}

	if err := products.Insert(Product{"bolt", 100}, Product{"nut", 100}); err != nil {
		log.Fatal(err)
	}
	if err := units.AddAll(dbsp.ZSet[string]{"bolt": 500, "nut": 120}); err != nil {
		log.Fatal(err)
	}
	step("500 bolts and 120 nuts are there")

	if err := units.AddAll(dbsp.ZSet[string]{"bolt": -30, "nut": -30}); err != nil {
		log.Fatal(err)
	}
	step("30 of each are sold")

	if err := units.AddAll(dbsp.ZSet[string]{"bolt": -470, "nut": 200}); err != nil {
		log.Fatal(err)
	}
	step("all the bolts are sold, and nuts are delivered")
}
