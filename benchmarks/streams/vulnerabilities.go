package main

import (
	"math"
	"math/rand/v2"
)

// counts tells how many vulnerabilities each host has. The mean is the same in
// all distributions, for the total not to be what makes them differ.
func counts(r *rand.Rand, distribution string, central []int, mean int) []int {
	out := make([]int, len(central))
	few := len(central) / 5
	for rank, h := range central {
		switch distribution {
		case "uniform":
			out[h] = mean
		case "binomial": // of twice the mean, one in two
			for range 2 * mean {
				out[h] += r.IntN(2)
			}
		case "poisson":
			out[h] = poisson(r, float64(mean))
		case "pareto-central": // a fifth of the hosts have four fifths
			out[h] = share(rank < few, mean)
		case "pareto-peripheral":
			out[h] = share(rank >= len(central)-few, mean)
		default:
			panic("no distribution " + distribution)
		}
	}
	return out
}

func share(rich bool, mean int) int {
	if rich {
		return 4 * mean
	}
	return mean / 4
}

// poisson multiplies uniform draws (Knuth), which is enough for small means.
func poisson(r *rand.Rand, mean float64) int {
	limit, k := math.Exp(-mean), 0
	for p := r.Float64(); p > limit; p *= r.Float64() {
		k++
	}
	return k
}

type running struct{ host, vulnerability int }

// inventory gives each host its vulnerabilities. With a diversity of 0 all hosts
// draw on the same ones, and with 1 no two hosts share any.
func inventory(r *rand.Rand, counts []int, diversity float64) []running {
	most := 0
	for _, n := range counts {
		most = max(most, n)
	}
	var out []running
	own := most // the first ones are those in common
	for h, n := range counts {
		for i := range n {
			if r.Float64() < diversity {
				out = append(out, running{h, own})
				own++
			} else {
				out = append(out, running{h, i})
			}
		}
	}
	return out
}
