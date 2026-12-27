package oracle

import (
	"math/rand/v2"
	"testing"
)

// The fuzz functions only run their corpus with go test. This one draws more, the
// same at each run.
func TestDrawnPrograms(t *testing.T) {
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
		if err != nil {
			t.Fatal(err)
		}
		done, unsettled = done+d, unsettled+u
	}
	if done < 10_000 || unsettled < 100 {
		t.Errorf("only %d steps settled, and %d did not", done, unsettled)
	}
	t.Logf("%d steps settled, %d did not", done, unsettled)
}
