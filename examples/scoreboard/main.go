// Command scoreboard ranks the teams of a contest, where a challenge is worth less
// each time that a team solves it.
package main

import (
	"cmp"
	"context"
	"fmt"
	"log"

	"github.com/cvewatcher/go-dbsp"
)

type Solve struct {
	Team, Challenge string
}

type Points struct {
	Team, Challenge string
	Value           int64
}

type (
	Value = dbsp.Group[string, int64]
	Score = dbsp.Group[string, int64]
)

func main() {
	c := dbsp.NewCircuit()
	solves := dbsp.NewSetInput[Solve](c, "solves")

	byChallenge := func(s Solve) string { return s.Challenge }
	values := dbsp.Reduce(solves.Stream, byChallenge, func(teams dbsp.ZSet[Solve]) (int64, bool, error) {
		return max(100, 500-50*int64(len(teams)-1)), true, nil // a naive dynamic scoring function
	})
	points := dbsp.Join(solves.Stream, values, byChallenge, func(v Value) string { return v.Key },
		func(s Solve, v Value) Points { return Points{s.Team, s.Challenge, v.Result} })
	scores := dbsp.Reduce(points, func(p Points) string { return p.Team },
		dbsp.Sum(func(p Points) int64 { return p.Value }))

	out := dbsp.NewOutput(scores, "scores")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	step := func(what string, solved ...Solve) {
		if err := solves.Insert(solved...); err != nil {
			log.Fatal(err)
		}
		if err := c.Step(context.Background(), 1000, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Println(what)
		for s, w := range out.Change().Sorted(byTeam) {
			fmt.Printf("  %+d %s: %d\n", w, s.Key, s.Result)
		}
	}
	step("two teams solve web, one solves crypto",
		Solve{"red", "web"}, Solve{"blue", "web"}, Solve{"blue", "crypto"})
	step("a third one solves web", Solve{"green", "web"})
}

func byTeam(a, b Score) int {
	return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Result, b.Result))
}
