package dbsp_test

import (
	"context"
	"io"
	"testing"

	"github.com/cvewatcher/go-dbsp"
)

// enough is a budget for every test that settles. It bounds the memory that a
// faulty library may take.
const enough = 5_000_000

type fact struct{ A, B int }

func byA(f fact) int         { return f.A }
func byB(f fact) int         { return f.B }
func keep(f fact) bool       { return f.A != f.B }
func compose(f, g fact) fact { return fact{f.A, g.B} }

// set is a relation whose records all weigh 1.
func set[T comparable](records ...T) dbsp.ZSet[T] {
	z := dbsp.ZSet[T]{}
	for _, r := range records {
		_ = z.Add(r, 1)
	}
	return z
}

// opposite is what undoes z.
func opposite[T comparable](z dbsp.ZSet[T]) dbsp.ZSet[T] {
	n, err := z.Negate()
	if err != nil {
		return nil // the tests that use it have small weights
	}
	return n
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// entries is the size of what a circuit remembers.
func entries(t testing.TB, c *dbsp.Circuit) int {
	t.Helper()
	s, err := c.State()
	must(t, err)
	return s.Entries
}

func want[T comparable](t *testing.T, got, want dbsp.ZSet[T]) {
	t.Helper()
	if !got.Equal(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func mustBuild(t testing.TB, c *dbsp.Circuit) {
	t.Helper()
	if err := c.Build(); err != nil {
		t.Fatal(err)
	}
}

func mustStep(t testing.TB, c *dbsp.Circuit) {
	t.Helper()
	must(t, c.Step(context.Background(), enough, ""))
}

// snapshot is all that a circuit remembers.
func snapshot(t testing.TB, c *dbsp.Circuit) map[dbsp.Entry]bool {
	t.Helper()
	s := map[dbsp.Entry]bool{}
	must(t, c.Save(func(e dbsp.Entry) error { s[e] = true; return nil }))
	if n := entries(t, c); n != len(s) {
		t.Fatalf("State announces %d entries, Save gives %d", n, len(s))
	}
	return s
}

// reader gives entries as a decoder would.
func reader(entries map[dbsp.Entry]bool) func() (dbsp.Entry, error) {
	var list []dbsp.Entry
	for e := range entries {
		list = append(list, e)
	}
	return func() (dbsp.Entry, error) {
		if len(list) == 0 {
			return dbsp.Entry{}, io.EOF
		}
		e := list[0]
		list = list[1:]
		return e, nil
	}
}
