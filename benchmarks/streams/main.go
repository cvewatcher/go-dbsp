// Command streams writes the changes that every engine reads: a file for each
// setup and each draw. A line is a change of a fact: step, event, relation, two
// values, weight. The files only depend on the number of the draw.
//
// The setups follow Palma and Bonomi, "Behind the scenes of attack graphs"
// (https://doi.org/10.1016/j.cose.2025.104576): see the README.
package main

import (
	"bufio"
	"cmp"
	"flag"
	"fmt"
	"hash/fnv"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
)

type change struct {
	relation string
	a, b     int
	weight   int
}

// step is what happens at once. The first one loads everything.
type step struct {
	event   string
	changes []change
}

type setup struct {
	name  string // program, then the parameters
	graph string // setups with the same one work on the same graphs
	draw  func(*rand.Rand) (*graph, []step)
}

func main() {
	dir := flag.String("o", "data", "directory to write to")
	draws := flag.Int("draws", 5, "graphs drawn for each setup")
	large := flag.Bool("platform", false, "write the setups of the platform instead, which need a few GB of memory")
	flag.Parse()

	all := setups()
	if *large {
		all = platforms()
	}
	fmt.Printf("%-75s %10s %8s %10s %7s\n", "setup, means over its draws", "links/host", "density", "in a cycle", "pairs")
	for _, s := range all {
		var mean shape
		for i := range *draws {
			h := fnv.New64a()
			_, _ = h.Write([]byte(s.graph))
			g, steps := s.draw(rand.New(rand.NewPCG(uint64(i), h.Sum64()))) // #nosec G115 G404 -- reproducible on purpose
			if err := write(filepath.Join(*dir, filepath.FromSlash(s.name), fmt.Sprintf("%d.txt", i)), steps); err != nil {
				log.Fatal(err)
			}
			if g == nil {
				continue
			}
			x := g.shape()
			mean.links += x.links / float64(*draws)
			mean.density += x.density / float64(*draws)
			mean.component += x.component / float64(*draws)
			mean.pairs += x.pairs / float64(*draws)
		}
		fmt.Printf("%-75s %10.2f %8.4f %10.2f %7.2f\n", s.name, mean.links, mean.density, mean.component, mean.pairs)
	}
}

func setups() []setup {
	var out []setup
	for _, t := range []string{"star", "ring", "tree", "powerlaw", "lan0", "lan25", "lan50", "random", "mesh"} {
		for _, place := range []string{"central", "peripheral"} {
			for _, what := range []string{"link", "host"} {
				out = append(out, setup{
					fmt.Sprintf("closure/topology=%s/place=%s/change=%s", t, place, what), t,
					func(r *rand.Rand) (*graph, []step) {
						g := topology(r, t, 100)
						return g, cuts(r, g, place, what)
					},
				})
			}
		}
	}
	for _, degree := range []float64{0.5, 0.75, 1, 1.25, 1.5, 2, 4, 8} {
		out = append(out, setup{
			fmt.Sprintf("closure/degree=%g", degree), fmt.Sprint(degree),
			func(r *rand.Rand) (*graph, []step) {
				g := directed(r, 500, int(500*degree))
				return g, cuts(r, g, "any", "link")
			},
		})
	}
	for _, degree := range []float64{0.9, 2} {
		for _, replaced := range []int{1, 10, 50, 200} {
			out = append(out, setup{
				fmt.Sprintf("closure/degree=%g/replaced=%d", degree, replaced), fmt.Sprint(degree),
				func(r *rand.Rand) (*graph, []step) {
					g := directed(r, 500, int(500*degree))
					return g, churn(r, g, replaced)
				},
			})
		}
	}
	// The three topologies that were the closest to a real network.
	for _, t := range []string{"star", "lan25", "random"} {
		for _, d := range []string{"uniform", "binomial", "poisson", "pareto-central", "pareto-peripheral"} {
			for _, diversity := range []float64{0, 0.5, 1} {
				out = append(out, attack(t, 100, 20, d, diversity))
			}
		}
	}
	for _, hosts := range []int{25, 50, 200} {
		out = append(out, attack("lan25", hosts, 20, "uniform", 0.5))
	}
	for _, mean := range []int{4, 80} {
		out = append(out, attack("lan25", 100, mean, "uniform", 0.5))
	}
	return out
}

func load(g *graph) step {
	first := step{event: "load"}
	for _, l := range g.links {
		first.changes = append(first.changes, change{"link", l.from, l.to, 1})
	}
	return first
}

func opposite(changes []change) []change {
	out := slices.Clone(changes)
	for i := range out {
		out[i].weight = -out[i].weight
	}
	return out
}

// cuts removes a link of a host, or the host with all its links, and puts it back.
func cuts(r *rand.Rand, g *graph, place, what string) []step {
	steps := []step{load(g)}
	central := g.byCentrality()
	for range 10 {
		target := g.links[r.IntN(len(g.links))]
		var gone []change
		if place != "any" {
			host := central[0]
			if place == "peripheral" {
				host = central[len(central)-1]
			}
			var around []link
			for _, l := range g.links {
				if l.from == host {
					around = append(around, l)
				}
				if what == "host" && (l.from == host || l.to == host) {
					gone = append(gone, change{"link", l.from, l.to, -1})
				}
			}
			target = around[r.IntN(len(around))]
		}
		if what == "link" {
			gone = cut(g, target)
		}
		steps = append(steps, step{"cut", gone}, step{"restored", opposite(gone)})
	}
	return steps
}

// cut removes a link, and the one that comes back where there is one.
func cut(g *graph, l link) []change {
	gone := []change{{"link", l.from, l.to, -1}}
	if g.known[link{l.to, l.from}] {
		gone = append(gone, change{"link", l.to, l.from, -1})
	}
	return gone
}

// churn replaces links by others at each step. None comes back at once.
func churn(r *rand.Rand, g *graph, replaced int) []step {
	steps := []step{load(g)}
	for range 20 {
		next := step{event: "replaced"}
		r.Shuffle(len(g.links), func(i, j int) { g.links[i], g.links[j] = g.links[j], g.links[i] })
		gone := slices.Clone(g.links[:replaced])
		g.links = slices.Clone(g.links[replaced:])
		for _, l := range gone {
			next.changes = append(next.changes, change{"link", l.from, l.to, -1})
		}
		for kept := len(g.links); len(g.links) < kept+replaced; {
			g.add(r.IntN(g.hosts), r.IntN(g.hosts))
		}
		for _, l := range g.links[len(g.links)-replaced:] {
			next.changes = append(next.changes, change{"link", l.from, l.to, 1})
		}
		for _, l := range gone {
			delete(g.known, l)
		}
		steps = append(steps, next)
	}
	return steps
}

// attack has an attacker on a host. A link is cut, a host is patched for one
// vulnerability, a vulnerability turns out not to be exploitable anywhere. Each is
// then undone.
func attack(name string, hosts, mean int, distribution string, diversity float64) setup {
	return setup{
		fmt.Sprintf("attack/topology=%s/hosts=%d/vulnerabilities=%d/distribution=%s/diversity=%g", name, hosts, mean, distribution, diversity),
		fmt.Sprint(name, hosts),
		func(r *rand.Rand) (*graph, []step) {
			g := topology(r, name, hosts)
			inv := inventory(r, counts(r, distribution, g.byCentrality(), mean), diversity)
			first := load(g)
			first.changes = append(first.changes, change{"start", r.IntN(hosts), 0, 1})
			var vulnerabilities []int
			for _, x := range inv {
				first.changes = append(first.changes, change{"runs", x.host, x.vulnerability, 1})
				vulnerabilities = append(vulnerabilities, x.vulnerability)
			}
			slices.SortFunc(vulnerabilities, cmp.Compare[int])
			vulnerabilities = slices.Compact(vulnerabilities)
			for _, v := range vulnerabilities {
				first.changes = append(first.changes, change{"exploitable", v, 0, 1})
			}
			steps := []step{first}
			for range 10 {
				link := cut(g, g.links[r.IntN(len(g.links))])
				x := inv[r.IntN(len(inv))]
				patch := []change{{"runs", x.host, x.vulnerability, -1}}
				withdraw := []change{{"exploitable", vulnerabilities[r.IntN(len(vulnerabilities))], 0, -1}}
				steps = append(steps,
					step{"cut", link}, step{"restored", opposite(link)},
					step{"patched", patch}, step{"unpatched", opposite(patch)},
					step{"withdrawn", withdraw}, step{"published", opposite(withdraw)})
			}
			return g, steps
		},
	}
}

func write(path string, steps []step) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.Create(path) // #nosec G304 -- chosen by who runs the benchmark
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for i, s := range steps {
		for _, c := range s.changes {
			_, _ = fmt.Fprintln(w, i, s.event, c.relation, c.a, c.b, c.weight)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
