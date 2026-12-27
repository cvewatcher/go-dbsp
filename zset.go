package dbsp

import (
	"iter"
	"maps"
	"slices"
)

// ZSet gives each record a weight. A present fact weighs 1, and its deletion is
// a change of -1. A record that is not in the map weighs 0.
type ZSet[T comparable] map[T]int64

// Add adds w to the weight of r, and drops r when its weight reaches 0. After an
// error, z is as before.
func (z ZSet[T]) Add(r T, w int64) error {
	if err := valid(r); err != nil {
		return err
	}
	if _, err := add(z[r], w); err != nil {
		return err
	}
	return z.add(r, w)
}

// add is Add for a valid record. After an error, z is to be thrown away.
func (z ZSet[T]) add(r T, w int64) error {
	n := len(z)
	z[r] += w
	if len(z) > n && w != 0 {
		return nil // a new record, looked up once
	}
	s := z[r]
	if s == 0 {
		delete(z, r)
	}
	_, err := add(s-w, w)
	return err
}

// AddAll adds the records of o to z. This is how a change is applied. After an
// error, z is as before.
func (z ZSet[T]) AddAll(o ZSet[T]) error {
	for r, w := range o {
		if err := valid(r); err != nil {
			return err
		}
		if _, err := add(z[r], w); err != nil {
			return err
		}
	}
	for r, w := range o {
		_ = z.add(r, w) // checked above
	}
	return nil
}

// Negate returns the opposite of z, which undoes it. The only weight without an
// opposite is the least integer, that no function of this package gives.
func (z ZSet[T]) Negate() (ZSet[T], error) {
	o := make(ZSet[T], len(z))
	for r, w := range z {
		if err := o.Add(r, -w); err != nil {
			return nil, err
		}
	}
	return o, nil
}

// Equal tells whether both give the same weight to every record.
func (z ZSet[T]) Equal(o ZSet[T]) bool {
	for r, w := range z {
		if o[r] != w {
			return false
		}
	}
	for r, w := range o {
		if z[r] != w {
			return false
		}
	}
	return true
}

// Sorted visits the records in the order of compare, e.g. to print them.
func (z ZSet[T]) Sorted(compare func(a, b T) int) iter.Seq2[T, int64] {
	return func(yield func(T, int64) bool) {
		for _, r := range slices.SortedFunc(maps.Keys(z), compare) {
			if !yield(r, z[r]) {
				return
			}
		}
	}
}
