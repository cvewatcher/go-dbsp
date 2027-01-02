package dbsp_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
)

// Case R14, a more complex example than the others: an attack graph.
//
// An attacker acts as principals, round by round. A move lets one that it holds act
// as another. A principal may be lost at a round, a move may be abstained from, and
// a move may trigger the loss of a principal at the next round. The rules have
// negations and are not monotonic: more moves may give the attacker less.

type (
	principal string
	move      struct {
		name     string
		from, to principal
	}
	loss struct {
		round int
		who   principal
	}
	abstention struct {
		round int
		move  string
	}
	trigger struct {
		round int
		move  string
		who   principal
	}
)

type attack struct {
	circuit     *dbsp.Circuit
	entries     *dbsp.SetInput[principal]
	moves       *dbsp.SetInput[move]
	losses      *dbsp.SetInput[loss]
	abstentions *dbsp.SetInput[abstention]
	triggers    *dbsp.SetInput[trigger]
	acts        []*dbsp.Output[principal] // by round
}

func newAttack(t testing.TB, rounds int) *attack {
	c := dbsp.NewCircuit()
	a := &attack{
		circuit:     c,
		entries:     dbsp.NewSetInput[principal](c, "entries"),
		moves:       dbsp.NewSetInput[move](c, "moves"),
		losses:      dbsp.NewSetInput[loss](c, "losses"),
		abstentions: dbsp.NewSetInput[abstention](c, "abstentions"),
		triggers:    dbsp.NewSetInput[trigger](c, "triggers"),
	}
	who := func(p principal) principal { return p }
	name := func(m move) string { return m.name }

	acts := a.entries.Stream
	var triggered *dbsp.Stream[principal]
	for j := range rounds {
		a.acts = append(a.acts, dbsp.NewOutput(acts, fmt.Sprintf("acts at %d", j)))

		lost := dbsp.Map(dbsp.Filter(a.losses.Stream, func(l loss) bool { return l.round == j }),
			func(l loss) principal { return l.who })
		if triggered != nil {
			lost = dbsp.Plus(lost, triggered)
		}
		held := dbsp.AntiJoin(acts, lost, who, who)
		possible := dbsp.Join(held, a.moves.Stream, who, func(m move) principal { return m.from },
			func(_ principal, m move) move { return m })
		denied := dbsp.Filter(a.abstentions.Stream, func(x abstention) bool { return x.round == j })
		fired := dbsp.AntiJoin(possible, denied, name, func(x abstention) string { return x.move })

		triggered = dbsp.Join(fired, dbsp.Filter(a.triggers.Stream, func(x trigger) bool { return x.round == j }),
			name, func(x trigger) string { return x.move }, func(_ move, x trigger) principal { return x.who })
		acts = dbsp.Distinct(dbsp.Plus(held, dbsp.Map(fired, func(m move) principal { return m.to })))
	}
	require.NoError(t, c.Build())
	return a
}

func Test_U_R14_Attacker(t *testing.T) { // own
	common := []move{{"sat", "cm0", "sa"}, {"adm", "cm0", "padm"}, {"new", "sa", "pnew"}}
	insider := append([]move{{"push", "ops", "cm0"}}, common...)
	exposed := append([]move{{"api", "ops", "cm0"}}, insider...)
	crash := []trigger{{0, "push", "cm0"}}
	revoked := []loss{{1, "ops"}}
	var ignored []abstention
	for j := range 6 {
		ignored = append(ignored, abstention{j, "sat"})
	}

	cases := []struct {
		name        string
		entry       principal
		moves       []move
		losses      []loss
		triggers    []trigger
		abstentions []abstention
		first       string // round at which cm0, sa, padm and pnew are reached
	}{
		{"player, no loss", "host", append([]move{{"api", "host", "cm0"}}, common...), nil, nil, nil, "1 2 2 3"},
		{"player, restart at 1", "host", append([]move{{"api", "host", "cm0"}}, common...), []loss{{1, "cm0"}}, nil, nil, "1 3 3 4"},
		{"player, token rotation at 2", "host", append([]move{{"api", "host", "cm0"}}, common...), []loss{{2, "sa"}}, nil, nil, "1 2 2 4"},
		{"insider, no loss", "ops", insider, nil, nil, nil, "1 2 2 3"},
		{"insider, revoked at 1", "ops", insider, revoked, nil, nil, "1 2 2 3"},
		{"insider, crash", "ops", insider, nil, crash, nil, "1 3 3 4"},
		{"insider, crash and revoked", "ops", insider, revoked, crash, nil, "1 - - -"},
		{"insider, exposed, crash and revoked", "ops", exposed, revoked, crash, nil, "1 - - -"},
		{"the same, without push at 0", "ops", exposed, revoked, crash, []abstention{{0, "push"}}, "1 2 2 3"},
		{"insider, token ignored", "ops", insider, nil, nil, ignored, "1 - 2 -"},
	}

	// One circuit goes from case to case, in any order: each answer follows
	// retractions.
	a := newAttack(t, 6)
	acts := make([]dbsp.ZSet[principal], len(a.acts))
	for j := range acts {
		acts[j] = dbsp.ZSet[principal]{}
	}
	r := rand.New(rand.NewPCG(1, 1))
	for range 50 {
		for _, i := range r.Perm(len(cases)) {
			x := cases[i]
			require.NoError(t, a.entries.Replace(slices.Values([]principal{x.entry})))
			require.NoError(t, a.moves.Replace(slices.Values(x.moves)))
			require.NoError(t, a.losses.Replace(slices.Values(x.losses)))
			require.NoError(t, a.triggers.Replace(slices.Values(x.triggers)))
			require.NoError(t, a.abstentions.Replace(slices.Values(x.abstentions)))
			require.NoError(t, a.circuit.Step(t.Context(), enough, ""))
			for j, out := range a.acts {
				require.NoError(t, acts[j].AddAll(out.Change()))
			}
			var first []string
			for _, p := range []principal{"cm0", "sa", "padm", "pnew"} {
				round := "-"
				for j := len(acts) - 1; j >= 0; j-- {
					if acts[j][p] != 0 {
						round = fmt.Sprint(j)
					}
				}
				first = append(first, round)
			}
			require.Equal(t, x.first, strings.Join(first, " "), x.name)
		}
	}
}
