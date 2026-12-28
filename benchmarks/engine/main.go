// Command engine maintains the result of a program with one of the engines in Go,
// over a stream of changes. It prints a line per step: the event, the number of
// records that changed, a digest of them, microseconds, and the bytes and the number
// of what was allocated. The last lines are the memory that the engine holds, and
// the memory that the process used at most, in kB.
//
// The program closure gives which host reaches which. The program attack gives the
// attack graph: each way to go from a host that the attacker holds to another, by a
// link and a vulnerability that is exploitable there. The program platform gives it
// for services made of libraries, see platform.go.
package main

import (
	"bufio"
	"fmt"
	"iter"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type pair struct{ from, to uint32 }

// record is a line of a result: the closure leaves the last field at 0.
type record struct{ from, to, by uint32 }

type change struct {
	relation string
	pair     // relations of one column only have the first
	weight   int64
}

type step struct {
	event   string
	changes []change
}

// engine takes the changes of a step in memory, and gives those of the result, in
// the types of the engine: reading them is not timed.
type engine func([]change) iter.Seq2[record, int64]

func main() {
	if len(os.Args) != 4 {
		log.Fatal("usage: engine dbsp-go|ddflow-go|scratch closure|attack|platform FILE")
	}
	engines := map[string]func([]step) engine{
		"dbsp-go closure":   libraryClosure,
		"dbsp-go attack":    libraryAttack,
		"ddflow-go closure": ddflow,
		"scratch closure":   scratchClosure,
		"scratch attack":    scratchAttack,
		"dbsp-go platform":  libraryPlatform,
		"scratch platform":  scratchPlatform,
	}
	start, ok := engines[os.Args[1]+" "+os.Args[2]]
	if !ok {
		log.Fatal("no such engine for this program")
	}
	steps, err := read(os.Args[3])
	if err != nil {
		log.Fatal(err)
	}
	before := memory(true)
	run := start(steps)
	for _, s := range steps {
		was := memory(false)
		start := time.Now()
		result := run(s.changes)
		elapsed := time.Since(start)
		is := memory(false)
		var size int
		var digest uint64
		for r, w := range result {
			size++
			digest += mix(r) * uint64(w) // #nosec G115 -- the sum wraps on purpose
		}
		fmt.Printf("%s %d %016x %.1f %d %d\n", s.event, size, digest, float64(elapsed.Nanoseconds())/1000,
			is.TotalAlloc-was.TotalAlloc, is.Mallocs-was.Mallocs)
	}
	held := memory(true).HeapAlloc
	runtime.KeepAlive(run)
	runtime.KeepAlive(steps)
	fmt.Println("held", (held-min(held, before.HeapAlloc))/1024)
	fmt.Println("peak", peak())
}

// memory reads the counters of the runtime, after a collection if only what is held
// matters.
func memory(collect bool) runtime.MemStats {
	if collect {
		runtime.GC()
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m
}

func read(path string) ([]step, error) {
	f, err := os.Open(path) // #nosec G304 G703 -- chosen by who runs the benchmark
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var steps []step
	relations := map[string]string{} // a single copy of each name
	s := bufio.NewScanner(f)
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) != 6 {
			return nil, fmt.Errorf("unexpected line %q", s.Text())
		}
		var n [4]int
		for j, at := range []int{0, 3, 4, 5} {
			if n[j], err = strconv.Atoi(f[at]); err != nil {
				return nil, err
			}
		}
		i, event := n[0], f[1]
		if _, ok := relations[f[2]]; !ok {
			relations[f[2]] = strings.Clone(f[2])
		}
		c := change{relations[f[2]], pair{uint32(n[1]), uint32(n[2])}, int64(n[3])} // #nosec G115 -- written by the command streams
		if i == len(steps) {
			steps = append(steps, step{event: event})
		}
		steps[i].changes = append(steps[i].changes, c)
	}
	return steps, s.Err()
}

// mix is the finalizer of SplitMix64, for a digest that ignores the order.
func mix(r record) uint64 {
	z := (uint64(r.from)<<32 | uint64(r.to)) ^ uint64(r.by)*0xD6E8FEB86659FD93
	z += 0x9E3779B97F4A7C15
	z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
	z = (z ^ z>>27) * 0x94D049BB133111EB
	return z ^ z>>31
}

// peak is read by the process about itself: seen from its parent, it would
// include what the parent was at the fork.
func peak() string {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return "unknown"
	}
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, "VmHWM:"); ok {
			return strings.Fields(v)[0]
		}
	}
	return "unknown"
}
