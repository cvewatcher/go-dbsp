package dbsp_test

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rhizophora/go-dbsp"
)

// What a circuit writes is what another reads, whatever the format and the size of
// the steps on each side.
func Test_U_Codec_Chains(t *testing.T) {
	formats := map[string]func(io.ReadWriter) (dbsp.Encoder, dbsp.Decoder){
		"json": func(b io.ReadWriter) (dbsp.Encoder, dbsp.Decoder) { return json.NewEncoder(b), json.NewDecoder(b) },
		"gob":  func(b io.ReadWriter) (dbsp.Encoder, dbsp.Decoder) { return gob.NewEncoder(b), gob.NewDecoder(b) },
	}
	for name, format := range formats {
		t.Run(name, func(t *testing.T) {
			var wire bytes.Buffer
			e, d := format(&wire)
			first, second := dbsp.NewCircuit(), dbsp.NewCircuit()
			from := dbsp.NewInput[fact](first, "from")
			sent := dbsp.NewOutput(from.Stream, "sent")
			quantities, facts := dbsp.NewInput[fact](second, "quantities"), dbsp.NewSetInput[fact](second, "facts")
			got, present := dbsp.NewOutput(quantities.Stream, "got"), dbsp.NewOutput(facts.Stream, "present")
			require.NoError(t, errors.Join(first.Build(), second.Build()))

			r := rand.New(rand.NewPCG(1, 1))
			total, all := dbsp.ZSet[fact]{}, dbsp.ZSet[fact]{}
			for range 50 {
				for range r.IntN(5) {
					require.NoError(t, from.Add(fact{r.IntN(4), r.IntN(4)}, r.Int64N(5)-2))
				}
				require.NoError(t, first.Step(t.Context(), enough, ""))
				require.NoError(t, sent.Encode(e))
				require.NoError(t, total.AddAll(sent.Change()))
			}
			raw := wire.Bytes()
			for {
				n, err := quantities.Decode(d, 7)
				require.NoError(t, err)
				require.NoError(t, second.Step(t.Context(), enough, ""))
				require.NoError(t, all.AddAll(got.Change()))
				if n < 7 {
					break
				}
			}
			require.Equal(t, total, all)

			// For a set, the last word on a record wins.
			_, d = format(bytes.NewBuffer(bytes.Clone(raw)))
			_, again := format(bytes.NewBuffer(bytes.Clone(raw)))
			last := map[fact]bool{}
			for {
				var x dbsp.Change[fact]
				err := again.Decode(&x)
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err)
				last[x.Record] = x.Weight > 0
			}
			_, err := facts.Decode(d, math.MaxInt)
			require.NoError(t, err)
			require.NoError(t, second.Step(t.Context(), enough, ""))
			expected := dbsp.ZSet[fact]{}
			for f, there := range last {
				if there {
					expected[f] = 1
				}
			}
			require.Equal(t, expected, present.Change())
		})
	}
}

// decoded gives values that are already there.
type decoded[T comparable] []dbsp.Change[T]

func (d *decoded[T]) Decode(v any) error {
	if len(*d) == 0 {
		return io.EOF
	}
	*v.(*dbsp.Change[T]) = (*d)[0]
	*d = (*d)[1:]
	return nil
}

type decoding[T comparable] interface {
	Decode(d dbsp.Decoder, limit int) (int, error)
}

// Each refusal leaves what waits as it was.
func Test_U_Decode_Refuses(t *testing.T) {
	c := dbsp.NewCircuit()
	quantities, facts := dbsp.NewInput[float64](c, "quantities"), dbsp.NewSetInput[float64](c, "facts")
	a, b := dbsp.NewOutput(quantities.Stream, "a"), dbsp.NewOutput(facts.Stream, "b")
	inputs := []decoding[float64]{quantities, facts}
	for _, in := range inputs { // still being built: nothing is taken
		d := &decoded[float64]{{1, 1}}
		_, err := in.Decode(d, 1)
		require.ErrorIs(t, err, dbsp.ErrNotReady)
		require.Len(t, *d, 1)
	}
	require.NoError(t, c.Build())
	require.NoError(t, errors.Join(quantities.Add(1, 1), facts.Insert(1)))
	for _, in := range inputs {
		n, err := in.Decode(&decoded[float64]{{2, 1}, {math.NaN(), 1}}, 5)
		require.ErrorIs(t, err, dbsp.ErrRecord)
		require.Zero(t, n)

		n, err = in.Decode(json.NewDecoder(strings.NewReader(`{"record": 2, "weight": 1} {"record": 3}`)), 5)
		require.ErrorIs(t, err, dbsp.ErrWeight)
		require.Zero(t, n)

		var syntax *json.SyntaxError
		n, err = in.Decode(json.NewDecoder(strings.NewReader(`{"record": 2, "weight": 1} }`)), 5)
		require.ErrorAs(t, err, &syntax)
		require.Zero(t, n)

		// Cut in the middle of a change: this is not an end.
		n, err = in.Decode(json.NewDecoder(strings.NewReader(`{"record": 2, "weight": 1} {"rec`)), 5)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.Zero(t, n)

		n, err = in.Decode(&decoded[float64]{{2, 1}}, 0)
		require.NoError(t, err)
		require.Zero(t, n)
	}
	for _, list := range []decoded[float64]{{{1, math.MaxInt64}}, {{2, math.MaxInt64}, {2, 1}}} {
		_, err := quantities.Decode(&list, 5)
		require.ErrorIs(t, err, dbsp.ErrOverflow)
	}
	require.NoError(t, c.Step(t.Context(), enough, ""))
	require.Equal(t, set(1.0), a.Change())
	require.Equal(t, set(1.0), b.Change())

	full := errors.New("full")
	require.ErrorIs(t, a.Encode(refusing{full}), full)
}

type refusing struct{ err error }

func (r refusing) Encode(any) error { return r.err }
