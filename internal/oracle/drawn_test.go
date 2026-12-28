package oracle

import (
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

// The fuzz functions only run their corpus with go test. This one draws more, the
// same at each run.
func Test_U_DrawnPrograms(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	done, unsettled := 0, 0
	for i := range 4000 {
		b := make([]byte, 30+r.IntN(MaxSize-30))
		for j := range b {
			b[j] = byte(r.Uint32())
		}
		loop, kinds := i%2 == 0, allOps
		if loop {
			kinds = loopOps
		}
		p, steps, ok := decode(b, kinds, 6, loop)
		if !ok {
			continue
		}
		d, u, err := follow(p, steps)
		require.NoError(t, err)
		done, unsettled = done+d, unsettled+u
	}
	require.Greater(t, done, 10_000, "steps that settle")
	require.Greater(t, unsettled, 100, "steps that do not")
}
