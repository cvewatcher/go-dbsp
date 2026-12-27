// Package main does not compile, on purpose: see case X1 in functional_test.go.
package main

import "github.com/cvewatcher/go-dbsp"

func main() {
	c := dbsp.NewCircuit()
	in := dbsp.NewInput[int](c, "in")
	number := func(x int) int { return x }
	text := func(int) string { return "" }
	dbsp.Join(in.Stream, in.Stream, number, text, func(x, _ int) int { return x })
}
