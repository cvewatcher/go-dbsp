// Command logins tells which addresses failed to log in too often lately. A step
// is a minute.
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/cvewatcher/go-dbsp"
)

const (
	window = 3 // minutes
	limit  = 5 // failures
)

type Failures = dbsp.Group[string, int64]

func main() {
	c := dbsp.NewCircuit()
	failures := dbsp.NewInput[string](c, "failures") // the weight of an address is a number of failures

	// What fails now enters the window, and what failed minutes ago leaves it.
	old := failures.Stream
	for range window {
		old = dbsp.Delay(old)
	}
	recent := dbsp.Plus(failures.Stream, dbsp.Negate(old))

	counts := dbsp.Reduce(recent, func(address string) string { return address }, dbsp.Count[string])
	suspects := dbsp.Map(
		dbsp.Filter(counts, func(n Failures) bool { return n.Result >= limit }),
		func(n Failures) string { return n.Key })

	out := dbsp.NewOutput(suspects, "suspects")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	for minute, failed := range []dbsp.ZSet[string]{
		{"192.0.2.1": 1, "192.0.2.7": 3},
		{"192.0.2.7": 4},
		{"192.0.2.1": 1},
		{},
		{},
	} {
		if err := failures.AddAll(failed); err != nil {
			log.Fatal(err)
		}
		if err := c.Step(context.Background(), 1000, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("minute %d\n", minute)
		for address, w := range out.Change().Sorted(strings.Compare) {
			fmt.Printf("  %+d %s\n", w, address)
		}
	}
}
