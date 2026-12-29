package oracle

import "testing"

// ClusterFuzzLite compiles this file alone, with a testing package of its own:
// it only holds the fuzz functions, and the rest of the package is not in tests.

func FuzzZSet(f *testing.F) {
	f.Add([]byte{1, 2, 2, 255, 1, 254}, uint8(2), uint8(4))
	f.Fuzz(func(t *testing.T, b []byte, i, j uint8) {
		if err := ZSet(b, i, j); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzOperator(f *testing.F) {
	for _, b := range Operators() {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if err := Operator(b); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzCircuit(f *testing.F) {
	for _, b := range Programs() {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if err := Circuit(b); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzLoop(f *testing.F) {
	for _, b := range Programs() {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if err := Loop(b); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzSplit(f *testing.F) {
	for _, b := range Programs() {
		f.Add(b, true)
		f.Add(b, false)
	}
	f.Fuzz(func(t *testing.T, b []byte, loop bool) {
		if err := Split(b, loop); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzHistory(f *testing.F) {
	for _, b := range Programs() {
		f.Add(b, true)
		f.Add(b, false)
	}
	f.Fuzz(func(t *testing.T, b []byte, loop bool) {
		if err := History(b, loop); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzUndo(f *testing.F) {
	for _, b := range Programs() {
		f.Add(b, true, uint64(1))
		f.Add(b, false, uint64(1))
	}
	f.Fuzz(func(t *testing.T, b []byte, loop bool, seed uint64) {
		if err := Undo(b, loop, seed); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzWorkers(f *testing.F) {
	for _, b := range Programs() {
		f.Add(b, true, uint64(1))
		f.Add(b, false, uint64(1))
	}
	f.Fuzz(func(t *testing.T, b []byte, loop bool, seed uint64) {
		if err := Workers(b, loop, seed); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzRestore(f *testing.F) {
	for _, b := range Programs() {
		f.Add(b, true, uint8(2))
		f.Add(b, false, uint8(2))
	}
	f.Fuzz(func(t *testing.T, b []byte, loop bool, at uint8) {
		if err := Restore(b, loop, at); err != nil {
			t.Fatal(err)
		}
	})
}
