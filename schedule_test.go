package dbsp

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// Numbers come out in order, whatever the one in which they came, also when some are
// added in between.
func Test_U_Queue(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 1000 {
		var q queue
		var want []int
		for range r.Intn(50) {
			if len(want) > 0 && r.Intn(3) == 0 {
				slices.Sort(want)
				require.Equal(t, want[0], q.take())
				want = want[1:]
				continue
			}
			x := r.Intn(20)
			q.add(x)
			want = append(want, x)
		}
		slices.Sort(want)
		for _, x := range want {
			require.Equal(t, x, q.take())
		}
		require.Empty(t, q)
	}
}
