package dbsp

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

// A batch gives what a plain map does, whatever its hashes say, and once it serves again.
func Test_U_Batch_IsAMap(t *testing.T) {
	for name, weaken := range hashes {
		t.Run(name, func(t *testing.T) {
			hash := newSet[int](attach(NewCircuit(), "test")).hash
			r := rand.New(rand.NewPCG(3, 3))
			b := &batch[int]{}
			for _, records := range []int{3, unindexed, 40, 3 * partSize, 40} {
				want := map[int]int64{}
				for range 3 * records {
					x, w := r.IntN(records), int64(r.IntN(5)-2)
					require.NoError(t, b.add(weaken(hash(x)), x, w))
					if want[x] += w; want[x] == 0 {
						delete(want, x)
					}
				}
				got := map[int]int64{}
				for x := range b.all() {
					_, twice := got[x.record]
					require.False(t, twice, "%v is there twice", x.record)
					require.Equal(t, weaken(hash(x.record)), x.hash)
					got[x.record] = x.value
				}
				require.Equal(t, want, got)
				require.Equal(t, len(want), b.len())
				for x := range records + 1 {
					found := b.find(weaken(hash(x)), x)
					require.Equal(t, want[x] != 0, found != nil && found.value != 0, "%d", x)
				}
				b.clear()
				require.Zero(t, b.len())
				require.Nil(t, b.find(weaken(hash(0)), 0))
			}
		})
	}
}

func Test_U_Batch_Overflow(t *testing.T) {
	b := &batch[string]{}
	require.NoError(t, b.add(1, "x", math.MaxInt64))
	require.ErrorIs(t, b.add(1, "x", 1), ErrOverflow)
}
