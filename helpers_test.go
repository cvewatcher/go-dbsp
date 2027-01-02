package dbsp_test

import (
	"flag"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
	"github.com/rhizophora/go-dbsp/internal/tuning"
)

// workers runs the whole catalogue on several goroutines, however small its circuits are.
var workers = flag.Int("workers", 1, "goroutines of each step")

func TestMain(m *testing.M) {
	flag.Parse()
	if tuning.Workers = *workers; tuning.Workers > 1 {
		tuning.Worth = 1
	}
	m.Run()
}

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

// entries is the size of what a circuit remembers.
func entries(t testing.TB, c *dbsp.Circuit) int {
	t.Helper()
	s, err := c.State()
	require.NoError(t, err)
	return s.Entries
}

// snapshot is all that a circuit remembers.
func snapshot(t testing.TB, c *dbsp.Circuit) map[dbsp.Entry]bool {
	t.Helper()
	s := map[dbsp.Entry]bool{}
	require.NoError(t, c.Save(func(e dbsp.Entry) error { s[e] = true; return nil }))
	require.Len(t, s, entries(t, c), "what State announces")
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
