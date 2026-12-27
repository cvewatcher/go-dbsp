//go:build functional

package dbsp_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The faults are planted one at a time in a copy of the module. A fuzz function
// that does not find one is itself at fault.
var faults = []struct{ what, file, old, new, target string }{
	{"a pair is given at the iteration of the change", "join.go",
		"max(i, int(m.iteration))", "i", "FuzzLoop"},
	{"a join loses the product of the two changes", "join.go",
		"if err != nil || len(da) == 0", "if true || len(da) == 0", "FuzzCircuit"},
	{"a join gives the product of the two changes twice", "circuit.go",
		"if err := n.run(i); err != nil {\n\t\t\treturn err\n\t\t}\n\t}\n\tfor _, n := range nodes {\n\t\tc.running = n\n", "if err := n.run(i); err != nil {\n\t\t\treturn err\n\t\t}\n", "FuzzCircuit"},
	{"an index keeps its changes at iteration 0", "join.go",
		"at.addAll(at.stream.changes[i], i, nil)", "at.addAll(at.stream.changes[i], 0, nil)", "FuzzLoop"},
	{"an index gives the changes of the iteration before", "join.go",
		"at.recent = nil\n\t\treturn", "return", "FuzzLoop"},
	{"a join multiplies by one weight only", "join.go",
		"multiply(w, m.weight)", "multiply(w, 1)", "FuzzCircuit"},
	{"a distinct does not look at later iterations", "distinct.go",
		"next > i", "false", "FuzzLoop"},
	{"a distinct sums all the iterations at once", "distinct.go",
		"d.in.history(r, p.iteration, now)", "d.in.history(r, p.iteration, lastIteration)", "FuzzLoop"},
	{"a negative weight counts as present", "distinct.go",
		"weight > 0", "weight != 0", "FuzzOperator"},
	{"a distinct forgets the sums that it had reached", "distinct.go",
		"d.reached[r] = p", "d.reached[r] = progress{iteration: now, moved: p.moved, given: p.given}", "FuzzLoop"},
	{"a distinct forgets what moved during the step", "distinct.go",
		"p.moved += w", "p.moved = w", "FuzzLoop"},
	{"a distinct forgets what it gave during the step", "distinct.go",
		"p.given += give", "p.given = give", "FuzzLoop"},
	{"a loop ends at the first iteration without change", "loop.go",
		"l.circuit.stats.Iterations++\n\t\t}", "l.circuit.stats.Iterations++\n\t\t} else {\n\t\t\treturn nil\n\t\t}", "FuzzLoop"},
	{"a set input counts an insertion twice", "io.go",
		"wanted == in.present.has(r)", "!wanted && !in.present.has(r)", "FuzzCircuit"},
	{"a reduce forgets to withdraw", "reduce.go",
		"change[old] = -1", "_ = old", "FuzzCircuit"},
	{"an undone step leaves its last addition", "trace.go",
		"range t.added {", "range t.added[:max(0, len(t.added)-1)] {", "FuzzUndo"},
	{"a step that fails leaves records to examine", "distinct.go",
		"clear(d.later)", "", "FuzzUndo"},
	{"a history keeps entries of weight 0", "trace.go",
		"m.weight+w == 0", "false", "FuzzHistory"},
	{"a state is loaded at iteration 0", "trace.go",
		"t.change(r, int32(i), w); was", "t.change(r, 0, w); was", "FuzzRestore"},
	{"the second trace of an operator is not saved", "state.go",
		"for j, t := range n.traces {", "for j, t := range n.traces[:min(1, len(n.traces))] {", "FuzzRestore"},
	{"changes that wait are lost by grouping", "io.go",
		"in.waiting.Add(r, w); err != nil", "error(nil); func() bool { in.waiting[r] = w; return false }()", "FuzzSplit"},
	{"a page loses another record than the one to remove", "page.go",
		"p.records = slices.Delete(p.records, n, n+1)", "p.records = slices.Delete(p.records, max(1, n)-1, max(1, n))", "FuzzHistory"},
	{"many changes lose one that starts a page", "trace.go",
		"if here < 2 {", "if here = max(here, 1); false {", "TestAddAll"},
	{"many changes forget those before an error", "trace.go",
		"page.insertAll(where, fresh, now)", "if err != nil {\n\t\treturn err\n\t}\n\tpage.insertAll(where, fresh, now)", "TestAddAllStops"},
	{"many new records go one entry too far", "page.go",
		"end = where[j]", "end = where[j] + j%2", "TestAddAll"},
	{"many changes are told before they are done", "trace.go",
		"list[j].sum, err = add(was, x.weight)", "list[j].sum, err = was, nil", "TestAddAll"},
	{"a deletion that is decoded inserts", "codec.go",
		"x.Weight > 0", "x.Weight != 0", "TestCodecChains"},
	{"a Z-set keeps records of weight 0", "zset.go",
		"s == 0 {", "false {", "FuzzZSet"},
}

// Case X1: a join of streams whose keys have different types does not compile.
func TestX1TypesOfKeys(t *testing.T) {
	out, err := exec.Command("go", "vet", "./testdata/mistyped").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "type func(int) string") {
		t.Fatalf("got %v: %s", err, out)
	}
}

func TestPlantedFaults(t *testing.T) {
	files := []string{"go.mod"}
	for _, pattern := range []string{"*.go", "internal/oracle/*.go"} {
		matches, err := filepath.Glob(pattern)
		must(t, err)
		files = append(files, matches...)
	}
	for _, f := range faults {
		t.Run(strings.ReplaceAll(f.what, " ", "_"), func(t *testing.T) {
			dir := t.TempDir()
			must(t, os.MkdirAll(filepath.Join(dir, "internal", "oracle"), 0o700))
			for _, name := range files {
				b, err := os.ReadFile(name)
				must(t, err)
				s := string(b)
				if name == f.file {
					if strings.Count(s, f.old) != 1 {
						t.Fatalf("%q is not once in %s: adapt this fault to the code", f.old, name)
					}
					s = strings.Replace(s, f.old, f.new, 1)
				}
				must(t, os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600))
			}

			if strings.HasPrefix(f.target, "Test") { // out of reach of the small programs of the fuzz functions
				run := exec.Command("go", "test", "-timeout", "1m", "-run", "^"+f.target+"$", ".")
				run.Dir = dir
				if out, err := run.CombinedOutput(); err == nil || !strings.Contains(string(out), "--- FAIL: "+f.target) {
					t.Fatalf("%s does not find it: %s", f.target, out)
				}
				return
			}
			build := exec.Command("go", "test", "-c", "-o", os.DevNull, "./internal/oracle")
			build.Dir = dir
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("the fault does not compile: %s", out)
			}
			start := time.Now()
			fuzz := exec.Command("go", "test", "-run", "^$", "-fuzz", "^"+f.target+"$", "-fuzztime", "40s", "./internal/oracle", "-test.fuzzcachedir", t.TempDir())
			fuzz.Dir = dir
			out, err := fuzz.CombinedOutput()
			if !strings.Contains(string(out), "fuzz: elapsed") {
				t.Fatalf("%s did not run: %s", f.target, out)
			}
			if err == nil {
				t.Fatalf("%s does not find it", f.target)
			}
			if !strings.Contains(string(out), "--- FAIL: "+f.target) {
				t.Fatalf("failed for another reason: %s", out)
			}
			t.Logf("found by %s in %v", f.target, time.Since(start).Round(time.Millisecond))
		})
	}
}
