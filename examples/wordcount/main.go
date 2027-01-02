// Command wordcount follows how many times each word appears in documents that are
// edited.
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/rhizophora/go-dbsp"
)

type Document struct {
	Name, Text string
}

type Count = dbsp.Group[string, int64]

func main() {
	c := dbsp.NewCircuit()
	documents := dbsp.NewSetInput[Document](c, "documents")

	words := dbsp.FlatMap(documents.Stream, func(d Document) []string { return strings.Fields(d.Text) })
	counts := dbsp.Reduce(words, func(word string) string { return word }, dbsp.Count[string])

	out := dbsp.NewOutput(counts, "counts")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	step := func(what string) {
		if err := c.Step(context.Background(), 1000, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Println(what)
		for count, w := range out.Change().Sorted(byWord) {
			fmt.Printf("  %+d %s: %d\n", w, count.Key, count.Result)
		}
	}

	if err := documents.Insert(
		Document{"a", "the cat and the dog"},
		Document{"b", "the bird"},
	); err != nil {
		log.Fatal(err)
	}
	step("two documents")

	// To edit is to delete what was there, and to insert what is there now.
	if err := documents.Delete(Document{"b", "the bird"}); err != nil {
		log.Fatal(err)
	}
	if err := documents.Insert(Document{"b", "a bird"}); err != nil {
		log.Fatal(err)
	}
	step("the second one is edited")
}

func byWord(a, b Count) int {
	if a.Key != b.Key {
		return strings.Compare(a.Key, b.Key)
	}
	return int(a.Result - b.Result)
}
