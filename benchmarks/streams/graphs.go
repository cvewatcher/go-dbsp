package main

import (
	"cmp"
	"math/rand/v2"
	"slices"
)

// graph holds directed links between hosts numbered from 0.
type graph struct {
	hosts int
	links []link
	known map[link]bool
}

type link struct{ from, to int }

func newGraph(hosts int) *graph { return &graph{hosts: hosts, known: map[link]bool{}} }

func (g *graph) add(from, to int) bool {
	l := link{from, to}
	if from == to || g.known[l] {
		return false
	}
	g.known[l] = true
	g.links = append(g.links, l)
	return true
}

func (g *graph) both(a, b int) {
	g.add(a, b)
	g.add(b, a)
}

// topology draws one of the shapes of a network. The hosts are numbered at random,
// for a number to tell nothing of a position.
func topology(r *rand.Rand, name string, hosts int) *graph {
	g := newGraph(hosts)
	id := r.Perm(hosts)
	switch name {
	case "star":
		for i := 1; i < hosts; i++ {
			g.both(id[0], id[i])
		}

	case "ring":
		for i := range hosts {
			g.add(id[i], id[(i+1)%hosts])
		}

	case "tree":
		for i := 1; i < hosts; i++ {
			g.both(id[i], id[r.IntN(i)])
		}

	case "powerlaw": // preferential attachment, two links by new host
		ends := []int{0, 1}
		g.both(id[0], id[1])
		for i := 2; i < hosts; i++ {
			a := ends[r.IntN(len(ends))]
			b := ends[r.IntN(len(ends))]
			for a == b {
				b = ends[r.IntN(len(ends))]
			}
			g.both(id[i], id[a])
			g.both(id[i], id[b])
			ends = append(ends, i, i, a, b)
		}

	case "lan0", "lan25", "lan50":
		share := map[string]float64{"lan0": 0, "lan25": 0.25, "lan50": 0.5}[name]
		lan(r, g, id, share)

	case "random":
		for i := range hosts {
			for j := range i {
				if r.IntN(2) == 0 {
					g.both(id[i], id[j])
				}
			}
		}

	case "mesh":
		for i := range hosts {
			for j := range i {
				g.both(id[i], id[j])
			}
		}
	default:

		panic("no topology " + name)
	}
	return g
}

// lan makes four subnetworks where every host sees the others. The second one,
// for the administration, sees a share of each of the three others.
func lan(r *rand.Rand, g *graph, id []int, share float64) {
	var nets [4][]int
	for i, h := range id {
		nets[i*4/len(id)] = append(nets[i*4/len(id)], h)
	}
	for _, net := range nets {
		for i, a := range net {
			for _, b := range net[:i] {
				g.both(a, b)
			}
		}
	}
	for i, net := range nets {
		if i == 1 {
			continue
		}
		for _, a := range nets[1] {
			for _, b := range net {
				if r.Float64() < share {
					g.both(a, b)
				}
			}
		}
	}
}

// directed draws a number of links between any two hosts.
func directed(r *rand.Rand, hosts, links int) *graph {
	g := newGraph(hosts)
	for len(g.links) < links {
		g.add(r.IntN(hosts), r.IntN(hosts))
	}
	return g
}

// next lists where each host leads.
func (g *graph) next() [][]int {
	next := make([][]int, g.hosts)
	for _, l := range g.links {
		next[l.from] = append(next[l.from], l.to)
	}
	return next
}

// distances gives those from a host, and -1 to what it does not reach.
func distances(next [][]int, from int) []int {
	d := make([]int, len(next))
	for i := range d {
		d[i] = -1
	}
	d[from] = 0
	for queue := []int{from}; len(queue) > 0; queue = queue[1:] {
		for _, to := range next[queue[0]] {
			if d[to] < 0 {
				d[to] = d[queue[0]] + 1
				queue = append(queue, to)
			}
		}
	}
	return d
}

// byCentrality sorts the hosts by closeness, the most central first. Where the
// graph is not connected, reaching more hosts counts too (Wasserman and Faust).
func (g *graph) byCentrality() []int {
	next := g.next()
	closeness := make([]float64, g.hosts)
	hosts := make([]int, g.hosts)
	for h := range hosts {
		hosts[h] = h
		var reached, total float64
		for _, d := range distances(next, h) {
			if d > 0 {
				reached++
				total += float64(d)
			}
		}
		if total > 0 {
			closeness[h] = reached * reached / total
		}
	}
	slices.SortStableFunc(hosts, func(a, b int) int { return cmp.Compare(closeness[b], closeness[a]) })
	return hosts
}

// shape is what the results of a graph are read against.
type shape struct {
	links, density float64
	component      float64 // share of the hosts in the largest cycle
	pairs          float64 // share of the pairs where one reaches the other
}

func (g *graph) shape() shape {
	next := g.next()
	reach := make([][]int, g.hosts)
	var pairs float64
	for h := range reach {
		reach[h] = distances(next, h)
		for to, d := range reach[h] {
			if d >= 0 && to != h {
				pairs++
			}
		}
	}
	var largest int
	for h := range reach {
		size := 0
		for to := range reach {
			if reach[h][to] >= 0 && reach[to][h] >= 0 {
				size++
			}
		}
		largest = max(largest, size)
	}
	n := float64(g.hosts)
	return shape{
		links:     float64(len(g.links)) / n,
		density:   float64(len(g.links)) / (n * (n - 1)),
		component: float64(largest) / n,
		pairs:     pairs / (n * (n - 1)),
	}
}
