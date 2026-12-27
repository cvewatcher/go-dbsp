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

	"github.com/cvewatcher/go-dbsp"
)

// What a circuit writes is what another reads, whatever the format and the size of
// the steps on each side.
func TestCodecChains(t *testing.T) {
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
			must(t, errors.Join(first.Build(), second.Build()))

			r := rand.New(rand.NewPCG(1, 1))
			total, all := dbsp.ZSet[fact]{}, dbsp.ZSet[fact]{}
			for range 50 {
				for range r.IntN(5) {
					must(t, from.Add(fact{r.IntN(4), r.IntN(4)}, r.Int64N(5)-2))
				}
				must(t, first.Step(t.Context(), enough, ""))
				must(t, sent.Encode(e))
				must(t, total.AddAll(sent.Change()))
			}
			raw := wire.Bytes()
			for {
				n, err := quantities.Decode(d, 7)
				must(t, err)
				must(t, second.Step(t.Context(), enough, ""))
				must(t, all.AddAll(got.Change()))
				if n < 7 {
					break
				}
			}
			want(t, all, total)

			// For a set, the last word on a record wins.
			_, d = format(bytes.NewBuffer(bytes.Clone(raw)))
			_, again := format(bytes.NewBuffer(bytes.Clone(raw)))
			last := map[fact]bool{}
			for {
				var x dbsp.Change[fact]
				if err := again.Decode(&x); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				last[x.Record] = x.Weight > 0
			}
			_, err := facts.Decode(d, math.MaxInt)
			must(t, err)
			must(t, second.Step(t.Context(), enough, ""))
			expected := dbsp.ZSet[fact]{}
			for f, there := range last {
				if there {
					expected[f] = 1
				}
			}
			want(t, present.Change(), expected)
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
func TestDecodeRefuses(t *testing.T) {
	c := dbsp.NewCircuit()
	quantities, facts := dbsp.NewInput[float64](c, "quantities"), dbsp.NewSetInput[float64](c, "facts")
	a, b := dbsp.NewOutput(quantities.Stream, "a"), dbsp.NewOutput(facts.Stream, "b")
	inputs := []decoding[float64]{quantities, facts}
	for _, in := range inputs { // still being built: nothing is taken
		d := &decoded[float64]{{1, 1}}
		if _, err := in.Decode(d, 1); !errors.Is(err, dbsp.ErrNotReady) || len(*d) != 1 {
			t.Error(err, *d)
		}
	}
	must(t, c.Build())
	must(t, errors.Join(quantities.Add(1, 1), facts.Insert(1)))
	for _, in := range inputs {
		if n, err := in.Decode(&decoded[float64]{{2, 1}, {math.NaN(), 1}}, 5); n != 0 || !errors.Is(err, dbsp.ErrRecord) {
			t.Error(n, err)
		}
		if n, err := in.Decode(json.NewDecoder(strings.NewReader(`{"record": 2, "weight": 1} {"record": 3}`)), 5); n != 0 || !errors.Is(err, dbsp.ErrWeight) {
			t.Error(n, err)
		}
		var syntax *json.SyntaxError
		if n, err := in.Decode(json.NewDecoder(strings.NewReader(`{"record": 2, "weight": 1} }`)), 5); n != 0 || !errors.As(err, &syntax) {
			t.Error(n, err)
		}
		// Cut in the middle of a change: this is not an end.
		if n, err := in.Decode(json.NewDecoder(strings.NewReader(`{"record": 2, "weight": 1} {"rec`)), 5); n != 0 || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Error(n, err)
		}
		if n, err := in.Decode(&decoded[float64]{{2, 1}}, 0); n != 0 || err != nil {
			t.Error(n, err)
		}
	}
	for _, list := range []decoded[float64]{{{1, math.MaxInt64}}, {{2, math.MaxInt64}, {2, 1}}} {
		if _, err := quantities.Decode(&list, 5); !errors.Is(err, dbsp.ErrOverflow) {
			t.Error(err)
		}
	}
	must(t, c.Step(t.Context(), enough, ""))
	want(t, a.Change(), set(1.0))
	want(t, b.Change(), set(1.0))

	full := errors.New("full")
	if err := a.Encode(refusing{full}); !errors.Is(err, full) {
		t.Error(err)
	}
}

type refusing struct{ err error }

func (r refusing) Encode(any) error { return r.err }
