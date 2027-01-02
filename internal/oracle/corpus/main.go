// Command corpus writes the first inputs of the fuzz functions as ClusterFuzzLite
// expects them, since libFuzzer does not see those given to testing.F.Add: a
// file FUZZER_seed_corpus.zip for each fuzz function.
package main

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/rhizophora/go-dbsp/internal/oracle"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: corpus DIRECTORY")
	}
	// The arguments of each fuzz function, in their order.
	all := map[string][][]any{
		"FuzzZSet": {{[]byte{1, 2, 2, 255, 1, 254}, uint8(2), uint8(4)}},
	}
	add := func(function string, args ...any) { all[function] = append(all[function], args) }
	for _, b := range oracle.Operators() {
		add("FuzzOperator", b)
	}
	for _, b := range oracle.Programs() {
		add("FuzzCircuit", b)
		add("FuzzLoop", b)
		for _, loop := range []bool{true, false} {
			add("FuzzSplit", b, loop)
			add("FuzzHistory", b, loop)
			add("FuzzUndo", b, loop, uint64(1))
			add("FuzzWorkers", b, loop, uint64(1))
			add("FuzzRestore", b, loop, uint8(2))
		}
	}
	for function, seeds := range all {
		if err := write(filepath.Join(os.Args[1], function+"_seed_corpus.zip"), seeds); err != nil {
			log.Fatal(err)
		}
	}
}

func write(path string, seeds [][]any) error {
	f, err := os.Create(path) // #nosec G304 G703 -- chosen by who builds the fuzzers
	if err != nil {
		return err
	}
	z := zip.NewWriter(f)
	for i, args := range seeds {
		w, err := z.Create(fmt.Sprintf("seed-%d", i))
		if err != nil {
			return err
		}
		b, err := encode(args)
		if err != nil {
			return err
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return f.Close()
}

// encode is the converse of github.com/AdaLogics/go-fuzz-headers, with which
// go-118-fuzz-build reads the arguments of a fuzz function out of bytes.
func encode(args []any) (b []byte, err error) {
	for _, arg := range args {
		switch v := arg.(type) {
		case []byte:
			b = binary.BigEndian.AppendUint32(b, uint32(len(v))) // #nosec G115 -- small
			b = append(b, v...)
		case uint8:
			b = append(b, v)
		case bool: // an even byte is true
			b = append(b, 1)
			if v {
				b[len(b)-1] = 0
			}
		case uint64: // followed by whether it is in little endian
			b = append(binary.BigEndian.AppendUint64(b, v), 1)
		default:
			return nil, fmt.Errorf("no encoding for %T", v)
		}
	}
	return b, nil
}
