// Command campaign runs every engine on every stream, in a process each, in an
// order drawn from a seed. All must agree on each step: a time measured on a wrong
// answer has no meaning. It writes the times in the format of the benchmarks of Go,
// for benchstat, and prints their medians.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type contestant struct {
	name, binary string
	programs     []string
}

// measure is what a process gave for one kind of event.
type measure struct {
	event  string
	moved  []float64 // records of the result that changed
	micros []float64
	bytes  []float64
	allocs []float64
}

type run struct {
	answers  []string // event, size and digest of each step
	measures []measure
	held     float64 // kB, by the engine at the end
	peak     float64 // kB, by the process
}

var errStopped = errors.New("did not end: too long, or killed for lack of memory")

func main() {
	var (
		data    = flag.String("data", "data", "directory of the streams")
		bin     = flag.String("bin", "bin", "directory of the engines")
		out     = flag.String("o", "results.txt", "file to write the times to")
		only    = flag.String("only", "", "regular expression that the setups must match")
		skip    = flag.String("skip", "", "engines to leave out, separated by commas")
		seed    = flag.Uint64("seed", 1, "seed of the order")
		core    = flag.String("core", "", "processor to bind each process to, with taskset")
		timeout = flag.Duration("timeout", 5*time.Minute, "time that a process has for one stream")
	)
	flag.Parse()

	both := []string{"closure", "attack", "platform"}
	contestants := []contestant{
		{"scratch", "engine", both},
		{"dbsp-go", "engine", both},
		{"ddflow-go", "engine", []string{"closure"}},
		{"dbsp-rust", "engines", both},
		{"differential", "engines", both},
	}
	contestants = slices.DeleteFunc(contestants, func(c contestant) bool {
		return slices.Contains(strings.Split(*skip, ","), c.name)
	})
	setups, err := find(*data, regexp.MustCompile(*only))
	if err != nil {
		log.Fatal(err)
	}
	if len(setups) == 0 {
		log.Fatal("no stream: run the command streams first")
	}
	results, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}

	order := rand.New(rand.NewPCG(*seed, 0)) // #nosec G404 -- reproducible on purpose
	fmt.Println("setup\tevent\tengine\tmoved\tmicroseconds\tlowest\thighest\tbytes\tallocations\theld kB")
	for _, setup := range setups {
		program, _, _ := strings.Cut(setup, "/")
		files, err := filepath.Glob(filepath.Join(*data, setup, "*.txt"))
		if err != nil {
			log.Fatal(err)
		}
		var table summary
		for _, file := range files {
			var reference []string
			for _, i := range order.Perm(len(contestants)) {
				c := contestants[i]
				if !slices.Contains(c.programs, program) {
					continue
				}
				r, err := c.run(*bin, program, file, *core, *timeout)
				if errors.Is(err, errStopped) {
					_, _ = fmt.Fprintf(results, "# %s on %s: %v\n", c.name, file, err)
					table.add(c.name, measure{event: "stopped"}, 0)
					continue
				}
				if err != nil {
					log.Fatalf("%s on %s: %v", c.name, file, err)
				}
				if reference == nil {
					reference = r.answers
				}
				if !slices.Equal(r.answers, reference) {
					log.Fatalf("%s on %s: another answer than the first engine", c.name, file)
				}
				for _, m := range r.measures {
					table.add(c.name, m, r.held)
					_, _ = fmt.Fprintf(results, "Benchmark%s/event=%s/engine=%s 1 %.0f ns/op %.0f B/op %.0f allocs/op %.0f worst-ns %.0f moved %.0f held-kB %.0f peak-kB\n",
						strings.ToUpper(setup[:1])+setup[1:], m.event, c.name, 1000*median(m.micros), median(m.bytes), median(m.allocs),
						1000*slices.Max(m.micros), median(m.moved), r.held, r.peak)
				}
			}
		}
		table.print(setup)
	}
	if err := results.Close(); err != nil {
		log.Fatal(err)
	}
}

// find lists the directories that hold streams.
func find(data string, only *regexp.Regexp) ([]string, error) {
	var out []string
	err := filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		setup, err := filepath.Rel(data, filepath.Dir(path))
		if setup = filepath.ToSlash(setup); err == nil && only.MatchString(setup) && !slices.Contains(out, setup) {
			out = append(out, setup)
		}
		return err
	})
	return out, err
}

func (c contestant) run(bin, program, file, core string, timeout time.Duration) (run, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	args := []string{filepath.Join(bin, c.binary), c.name, program, file}
	if core != "" {
		args = append([]string{"taskset", "-c", core}, args...)
	}
	b, err := exec.CommandContext(ctx, args[0], args[1:]...).Output() // #nosec G204 -- the engines above
	if exit := (*exec.ExitError)(nil); ctx.Err() != nil || errors.As(err, &exit) && !exit.Exited() {
		return run{}, errStopped
	}
	if err != nil {
		return run{}, err
	}
	var r run
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) == 2 {
			kB, err := strconv.ParseFloat(f[1], 64)
			if err != nil {
				return run{}, err
			}
			switch f[0] {
			case "held":
				r.held = kB
			case "peak":
				r.peak = kB
			}
			continue
		}
		if len(f) != 6 {
			return run{}, fmt.Errorf("unexpected line %q", line)
		}
		size, errSize := strconv.ParseFloat(f[1], 64)
		micros, errMicros := strconv.ParseFloat(f[3], 64)
		bytes, errBytes := strconv.ParseFloat(f[4], 64)
		allocs, errAllocs := strconv.ParseFloat(f[5], 64)
		if err := errors.Join(errSize, errMicros, errBytes, errAllocs); err != nil {
			return run{}, err
		}
		r.answers = append(r.answers, strings.Join(f[:3], " "))
		i := slices.IndexFunc(r.measures, func(m measure) bool { return m.event == f[0] })
		if i < 0 {
			i = len(r.measures)
			r.measures = append(r.measures, measure{event: f[0]})
		}
		r.measures[i].moved = append(r.measures[i].moved, size)
		r.measures[i].micros = append(r.measures[i].micros, micros)
		r.measures[i].bytes = append(r.measures[i].bytes, bytes)
		r.measures[i].allocs = append(r.measures[i].allocs, allocs)
	}
	// The loading may take several steps, which make a single one here.
	if load := &r.measures[0]; load.event == "load" {
		for _, v := range []*[]float64{&load.moved, &load.micros, &load.bytes, &load.allocs} {
			*v = []float64{total(*v)}
		}
	}
	return r, nil
}

func total(values []float64) float64 {
	var sum float64
	for _, v := range values {
		sum += v
	}
	return sum
}

// summary gathers the draws of a setup. A draw gives one value by engine and event,
// the median of its steps, since these depend on each other.
type summary []*row

type row struct {
	event, engine                string
	moved, micros, bytes, allocs []float64
	held                         []float64
}

func (s *summary) add(engine string, m measure, held float64) {
	i := slices.IndexFunc(*s, func(r *row) bool { return r.event == m.event && r.engine == engine })
	if i < 0 {
		i = len(*s)
		*s = append(*s, &row{event: m.event, engine: engine})
	}
	if len(m.micros) > 0 {
		(*s)[i].moved = append((*s)[i].moved, median(m.moved))
		(*s)[i].micros = append((*s)[i].micros, median(m.micros))
		(*s)[i].bytes = append((*s)[i].bytes, median(m.bytes))
		(*s)[i].allocs = append((*s)[i].allocs, median(m.allocs))
		(*s)[i].held = append((*s)[i].held, held)
	}
}

func (s *summary) print(setup string) {
	slices.SortFunc(*s, func(a, b *row) int { return strings.Compare(a.event+" "+a.engine, b.event+" "+b.engine) })
	for _, r := range *s {
		if len(r.micros) == 0 {
			fmt.Printf("%s\t%s\t%s\n", setup, r.event, r.engine)
			continue
		}
		fmt.Printf("%s\t%s\t%s\t%.0f\t%.1f\t%.1f\t%.1f\t%.0f\t%.0f\t%.0f\n", setup, r.event, r.engine,
			median(r.moved), median(r.micros), slices.Min(r.micros), slices.Max(r.micros),
			median(r.bytes), median(r.allocs), median(r.held))
	}
}

func median(values []float64) float64 {
	v := slices.Sorted(slices.Values(values))
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}
