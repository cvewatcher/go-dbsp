//go:build functional

package dbsp_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The faults are planted one at a time in a copy of the module. A fuzz function
// that does not find one is itself at fault.
var faults = []struct{ what, file, old, new, target string }{
	{"a pair is given at the iteration of the change", "join.go",
		"max(i, int(m.iteration))", "i", "FuzzLoop"},
	{"a join loses the product of the two changes", "join.go",
		"err != nil || da.len() == 0 ||", "true || da.len() == 0 ||", "FuzzCircuit"},
	{"a join gives the product of the two changes twice", "schedule.go",
		"for _, n := range now {\n", "_ = c.together(now, i, true)\n\t\tfor _, n := range now {\n", "FuzzCircuit"},
	{"an index keeps its changes at iteration 0", "join.go",
		"at.addAll(at.stream.changes[i], i, nil)", "at.addAll(at.stream.changes[i], 0, nil)", "FuzzLoop"},
	{"an index gives the changes of the iteration before", "join.go",
		"at.recent.Store(nil)\n\t\treturn", "return", "FuzzLoop"},
	{"a join multiplies by one weight only", "join.go",
		"multiply(w, m.weight)", "multiply(w, 1)", "FuzzCircuit"},
	{"a distinct does not look at later iterations", "distinct.go",
		"next > i", "false", "FuzzLoop"},
	{"a distinct sums all the iterations at once", "distinct.go",
		"e.in.history(h, r, p.iteration, now)", "e.in.history(h, r, p.iteration, lastIteration)", "FuzzLoop"},
	{"a negative weight counts as present", "distinct.go",
		"weight > 0", "weight != 0", "FuzzOperator"},
	{"a distinct forgets the sums that it had reached", "distinct.go",
		"add(p.sum, sum)", "add(0, sum)", "FuzzLoop"},
	{"a distinct forgets what moved during the step", "distinct.go",
		"p.moved += w", "p.moved = w", "FuzzLoop"},
	{"a distinct forgets what it gave during the step", "distinct.go",
		"p.given += int32(gives)", "p.given = int32(gives)", "FuzzLoop"},
	{"a loop ends at the first iteration without change", "loop.go",
		"l.circuit.stats.Iterations++\n\t\t}", "l.circuit.stats.Iterations++\n\t\t} else {\n\t\t\treturn nil\n\t\t}", "FuzzLoop"},
	{"an operator does not run again for what it has to examine later", "distinct.go",
		"e.again = append(e.again, next)", "", "FuzzLoop"},
	{"an operator runs before what it reads", "schedule.go",
		"x < h[up]", "x > h[up]", "FuzzCircuit"},
	{"only the last operator that reads a stream runs", "schedule.go",
		"for _, r := range n.readers {", "for _, r := range n.readers[max(0, len(n.readers)-1):] {", "FuzzCircuit"},
	{"an operator that ran is not undone", "schedule.go",
		"n.circuit.touched = append(n.circuit.touched, n)", "if n.at%2 == 0 {\n\t\t\tn.circuit.touched = append(n.circuit.touched, n)\n\t\t}", "FuzzUndo"},
	{"an output keeps the change of the step before", "circuit.go",
		"out.clear()\n\t}\n\tc.take()", "_ = out\n\t}\n\tc.take()", "FuzzCircuit"},
	{"a set input counts an insertion twice", "io.go",
		"x.value == in.present.has(x.hash, x.record)", "!x.value && !in.present.has(x.hash, x.record)", "FuzzCircuit"},
	{"a reduce forgets to withdraw", "reduce.go",
		"change[old] = -1", "_ = old", "FuzzCircuit"},
	{"an undone step leaves its last addition", "trace.go",
		"append(t.lists, t.added) {", "append(t.lists, t.added[:max(0, len(t.added)-1)]) {", "FuzzUndo"},
	{"an undone step leaves what many changes added", "trace.go",
		"range append(t.lists, t.added) {", "range [][]addition[T]{t.added} {", "Test_U_Trace_AddAllStops"},
	{"records of the same hash are in two pieces", "trace.go",
		"!t.apart(nextPage)", "nextPage == 0", "Test_U_Trace_AddAll"},
	{"pieces lose what they have to undo", "trace.go",
		"t.lists = append(t.lists, p.lists...)", "", "Test_U_Trace_AddAllStops"},
	{"a goroutine does not say what it visited", "stream.go",
		"return part.node.tell()", "return nil", "FuzzWorkers"},
	{"a goroutine gives what it found later to no one", "stream.go",
		"for _, i := range part.node.fresh {", "for _, i := range part.node.fresh[:min(1, len(part.node.fresh))] {", "FuzzWorkers"},
	{"an error of a goroutine is lost", "parallel.go",
		"j.failed, j.err = k, err", "j.failed = k", "FuzzWorkers"},
	{"a panic of a goroutine is lost", "parallel.go",
		"j.fault = r", "_ = r", "Test_U_P3_WorkersFail"},
	{"records are loaded twice at once", "trace.go",
		"if t.latest[k].record == x.record {", "if false {", "Test_U_V8_LoadTwice"},
	{"a step that fails leaves records to examine", "distinct.go",
		"clear(e.later)", "", "FuzzUndo"},
	{"a history keeps entries of weight 0", "trace.go",
		"m.weight+w == 0", "false", "FuzzHistory"},
	{"a state is loaded at iteration 0", "trace.go",
		"t.addAll(entries, i,", "t.addAll(entries, min(i, 0),", "FuzzRestore"},
	{"the second trace of an operator is not saved", "state.go",
		"for j, t := range n.traces {", "for j, t := range n.traces[:min(1, len(n.traces))] {", "FuzzRestore"},
	{"changes that wait are lost by grouping", "io.go",
		"return in.waiting.add(", "in.waiting = &batch[T]{}\n\treturn in.waiting.add(", "FuzzSplit"},
	{"a page loses another record than the one to remove", "page.go",
		"p.records = slices.Delete(p.records, n, n+1)", "p.records = slices.Delete(p.records, max(1, n)-1, max(1, n))", "FuzzHistory"},
	{"many changes lose one that starts a page", "trace.go",
		"if here == 1 {", "if false {", "Test_U_Trace_AddAll"},
	{"many changes forget those before an error", "trace.go",
		"page.insertAll(where, fresh)", "if err != nil {\n\t\treturn err\n\t}\n\tpage.insertAll(where, fresh)", "Test_U_Trace_AddAllStops"},
	{"many new records go one entry too far", "page.go",
		"end = where[j]", "end = where[j] + j%2", "Test_U_Trace_AddAll"},
	{"many changes are told before they are done", "trace.go",
		"sum, wrong := add(was, x.weight)", "sum, wrong := was, error(nil)", "Test_U_Trace_AddAll"},
	{"a deletion that is decoded inserts", "codec.go",
		"x.Weight > 0", "x.Weight != 0", "Test_U_Codec_Chains"},
	{"a table takes another record of the same hash", "table.go",
		"t.row(int(s.row) - 1); x.hash == h && x.record == r", "t.row(int(s.row) - 1); x.hash == h", "Test_U_Batch_IsAMap"},
	{"a table forgets its index when it grows", "table.go",
		"case 2*t.size > len(t.index):\n\t\tt.reindex()", "case 2*t.size > len(t.index):\n\t\tt.index = make([]slot, 2*len(t.index))", "Test_U_Batch_IsAMap"},
	{"a batch counts the records that came back to 0", "table.go",
		"b.size - b.zeros", "b.size", "Test_U_Batch_IsAMap"},
	{"a Z-set keeps records of weight 0", "zset.go",
		"s == 0 {", "false {", "FuzzZSet"},
}

// Case X1: a join of streams whose keys have different types does not compile.
func Test_F_X1_TypesOfKeys(t *testing.T) {
	out, err := exec.Command("go", "vet", "./testdata/mistyped").CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "type func(int) string")
}

func Test_F_PlantedFaults(t *testing.T) {
	files := []string{"go.mod", "go.sum"}
	for _, pattern := range []string{"*.go", "internal/*/*.go"} {
		matches, err := filepath.Glob(pattern)
		require.NoError(t, err)
		files = append(files, matches...)
	}
	for _, f := range faults {
		t.Run(strings.ReplaceAll(f.what, " ", "_"), func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "internal", "oracle"), 0o700))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "internal", "tuning"), 0o700))
			for _, name := range files {
				b, err := os.ReadFile(name)
				require.NoError(t, err)
				s := string(b)
				if name == f.file {
					require.Equal(t, 1, strings.Count(s, f.old), "%q is not once in %s: adapt this fault to the code", f.old, name)
					s = strings.Replace(s, f.old, f.new, 1)
				}
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600))
			}

			if strings.HasPrefix(f.target, "Test") { // out of reach of the small programs of the fuzz functions
				run := exec.Command("go", "test", "-timeout", "1m", "-run", "^"+f.target+"$", ".")
				run.Dir = dir
				out, err := run.CombinedOutput()
				require.Error(t, err, "%s does not find it", f.target)
				require.Contains(t, string(out), "--- FAIL: "+f.target)
				return
			}
			build := exec.Command("go", "test", "-c", "-o", os.DevNull, "./internal/oracle")
			build.Dir = dir
			out, err := build.CombinedOutput()
			require.NoError(t, err, "the fault does not compile: %s", out)
			start := time.Now()
			fuzz := exec.Command("go", "test", "-run", "^$", "-fuzz", "^"+f.target+"$", "-fuzztime", "40s", "./internal/oracle", "-test.fuzzcachedir", t.TempDir())
			fuzz.Dir = dir
			out, err = fuzz.CombinedOutput()
			require.Contains(t, string(out), "fuzz: elapsed", "%s did not run", f.target)
			require.Error(t, err, "%s does not find it", f.target)
			require.Contains(t, string(out), "--- FAIL: "+f.target)
			t.Logf("found by %s in %v", f.target, time.Since(start).Round(time.Millisecond))
		})
	}
}
