package dbsp

import (
	"errors"
	"fmt"
	"io"
)

// Change is a record and what to add to its weight, as it travels out of a
// circuit.
type Change[T comparable] struct {
	Record T     `json:"record"`
	Weight int64 `json:"weight"`
}

// Decoder reads values one after the other, until [io.EOF]. Those of
// encoding/json, encoding/gob and encoding/xml are, on any [io.Reader]. For
// messages, write one that gives the next of those you received.
type Decoder interface {
	Decode(v any) error
}

// Encoder writes values one after the other. Those of encoding/json,
// encoding/gob and encoding/xml are, on any [io.Writer].
type Encoder interface {
	Encode(v any) error
}

// decode reads at most limit changes. A weight of 0 is most likely a field that
// is missing: to ignore it would lose the change without a word.
func decode[T comparable](n *node, d Decoder, limit int) ([]Change[T], error) {
	var list []Change[T]
	for len(list) < limit {
		var x Change[T]
		if err := d.Decode(&x); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("%v: %w", n, err)
		}
		if x.Weight == 0 {
			return nil, fmt.Errorf("%v: %w: %v", n, ErrWeight, x.Record)
		}
		list = append(list, x)
	}
	return list, nil
}

// Decode adds the next changes that d gives, each a [Change], and returns how
// many. There are fewer than limit when d has no more for now. After an error,
// what waits is as before, but d has moved on.
func (in *Input[T]) Decode(d Decoder, limit int) (int, error) {
	if err := in.node.circuit.idle(); err != nil {
		return 0, err // before anything is taken from d
	}
	list, err := decode[T](in.node, d, limit)
	if err != nil {
		return 0, err
	}
	sum := ZSet[T]{}
	for _, x := range list {
		if err := sum.Add(x.Record, x.Weight); err != nil {
			return 0, fmt.Errorf("%v: %w", in.node, err)
		}
	}
	if err := in.AddAll(sum); err != nil {
		return 0, err
	}
	return len(list), nil
}

// Decode takes the next changes that d gives, each a [Change], and returns how
// many. A weight above 0 inserts the record, and one below deletes it. There are
// fewer than limit when d has no more for now. After an error, what waits is as
// before, but d has moved on.
func (in *SetInput[T]) Decode(d Decoder, limit int) (int, error) {
	if err := in.node.circuit.idle(); err != nil {
		return 0, err // before anything is taken from d
	}
	list, err := decode[T](in.node, d, limit)
	if err != nil {
		return 0, err
	}
	for _, x := range list {
		if err := valid(x.Record); err != nil {
			return 0, fmt.Errorf("%v: %w", in.node, err)
		}
	}
	for _, x := range list {
		in.waiting[x.Record] = x.Weight > 0
	}
	return len(list), nil
}

// Encode gives each [Change] of the last step to e, in any order. An input can
// read them. After an error, some may have been written: to write all of them
// again is right for a [SetInput], and counts them twice for an [Input].
func (out *Output[T]) Encode(e Encoder) error {
	for r, w := range out.change {
		if err := e.Encode(Change[T]{r, w}); err != nil {
			return fmt.Errorf("%v: %w", out.node, err)
		}
	}
	return nil
}
