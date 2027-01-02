// Command permissions tells who can open what, when groups are members of others.
package main

import (
	"cmp"
	"context"
	"fmt"
	"log"

	"github.com/rhizophora/go-dbsp"
)

// Member is a user or a group that belongs to a group.
type Member struct {
	Who, Group string
}

type Grant struct {
	Who, Resource string
}

func main() {
	c := dbsp.NewCircuit()
	members := dbsp.NewSetInput[Member](c, "members")
	grants := dbsp.NewSetInput[Grant](c, "grants")

	belongs := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[Member] {
		belongs := dbsp.NewVariable[Member](l, "belongs")
		through := dbsp.Join(belongs.Stream, members.Stream,
			func(b Member) string { return b.Group },
			func(m Member) string { return m.Who },
			func(b, m Member) Member { return Member{b.Who, m.Group} })
		belongs.Define(dbsp.Plus(members.Stream, through))
		return belongs.Result()
	})
	inherited := dbsp.Join(belongs, grants.Stream,
		func(b Member) string { return b.Group },
		func(g Grant) string { return g.Who },
		func(b Member, g Grant) Grant { return Grant{b.Who, g.Resource} })
	access := dbsp.Distinct(dbsp.Plus(grants.Stream, inherited))

	out := dbsp.NewOutput(access, "access")
	if err := c.Build(); err != nil {
		log.Fatal(err)
	}

	step := func(what string) {
		if err := c.Step(context.Background(), 1000, ""); err != nil {
			log.Fatal(err)
		}
		fmt.Println(what)
		for g, w := range out.Change().Sorted(byWho) {
			fmt.Printf("  %+d %s opens %s\n", w, g.Who, g.Resource)
		}
	}

	if err := grants.Insert(Grant{"staff", "wiki"}); err != nil {
		log.Fatal(err)
	}
	if err := members.Insert(
		Member{"ada", "developers"}, Member{"ada", "on-call"},
		Member{"developers", "staff"}, Member{"on-call", "staff"},
	); err != nil {
		log.Fatal(err)
	}
	step("ada is a developer, and on call")

	if err := members.Delete(Member{"ada", "on-call"}); err != nil {
		log.Fatal(err)
	}
	step("she is not on call any more")

	if err := members.Delete(Member{"developers", "staff"}); err != nil {
		log.Fatal(err)
	}
	step("developers are not staff any more")
}

func byWho(a, b Grant) int {
	return cmp.Or(cmp.Compare(a.Who, b.Who), cmp.Compare(a.Resource, b.Resource))
}
