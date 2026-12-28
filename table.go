package dbsp

import "iter"

// table is the map of a step: it holds the changes of a stream, and what operators
// note of a record until the step ends.
//
// Records follow each other in a list, each with its hash. It is computed once,
// serves in all the operators that the record goes through, and says where a trace
// has the record. A Go map keeps its hashes to itself, and scatters its records.
type table[T comparable, V any] struct {
	size  int
	parts [][]row[T, V] // all of partSize but the last one, for rows to never move
	index []slot        // nil until find needs it. Its size is a power of 2
}

type row[T comparable, V any] struct {
	hash   uint64
	record T
	value  V
}

// slot gives a row, by its number plus 1, and spares a look at most of the others.
type slot struct{ high, row uint32 }

const (
	partSize  = 512 // rows
	unindexed = 8   // rows up to which reading them all is as fast as an index
)

// row gives a row by its number.
func (t *table[T, V]) row(i int) *row[T, V] {
	return &t.parts[i/partSize][i%partSize]
}

// all gives the rows in the order in which they came.
func (t *table[T, V]) all() iter.Seq[*row[T, V]] {
	return func(yield func(*row[T, V]) bool) {
		if t == nil {
			return
		}
		for _, part := range t.parts {
			for i := range part {
				if !yield(&part[i]) {
					return
				}
			}
		}
	}
}

// find returns the row of r, or nil.
func (t *table[T, V]) find(h uint64, r T) *row[T, V] {
	if t.size <= unindexed {
		for x := range t.all() {
			if x.hash == h && x.record == r {
				return x
			}
		}
		return nil
	}
	if t.index == nil {
		t.reindex()
	}
	mask := uint64(len(t.index) - 1) // #nosec G115 -- never empty here
	for at := h & mask; t.index[at].row != 0; at = (at + 1) & mask {
		if s := t.index[at]; s.high == uint32(h>>32) { // #nosec G115 -- the half that is left
			if x := t.row(int(s.row) - 1); x.hash == h && x.record == r {
				return x
			}
		}
	}
	return nil
}

// push adds a record that is known not to be there.
func (t *table[T, V]) push(h uint64, r T, v V) *row[T, V] {
	if t.size == partSize*len(t.parts) {
		room := partSize
		if t.size == 0 {
			room = 4 // it grows: most tables stay small
		}
		t.parts = append(t.parts, make([]row[T, V], 0, room))
	}
	last := &t.parts[len(t.parts)-1]
	*last = append(*last, row[T, V]{h, r, v})
	t.size++
	switch {
	case t.index == nil:
	case 2*t.size > len(t.index):
		t.reindex()
	default:
		t.enter(t.size - 1)
	}
	return &(*last)[len(*last)-1]
}

// reindex keeps between a quarter and half of the index in use.
func (t *table[T, V]) reindex() {
	size := 4 * unindexed
	for size < 2*t.size+1 {
		size *= 2
	}
	t.index = make([]slot, size)
	for i := range t.size {
		t.enter(i)
	}
}

// enter puts a row in the index, at its hash or at the first free slot after it.
func (t *table[T, V]) enter(i int) {
	h, mask := t.row(i).hash, uint64(len(t.index)-1) // #nosec G115 -- never empty here
	at := h & mask
	for t.index[at].row != 0 {
		at = (at + 1) & mask
	}
	t.index[at] = slot{uint32(h >> 32), uint32(i + 1)} // #nosec G115 -- the half that is left, and a number of rows
}

// clear empties the table, and keeps its space.
func (t *table[T, V]) clear() {
	if t.size > 0 {
		clear(t.parts[0])
		t.parts = append(t.parts[:0], t.parts[0][:0])
	}
	clear(t.index)
	t.size = 0
}

// batch holds the changes of a stream in an iteration. A record that comes back to 0 keeps
// its row, for the others to stay where they are.
type batch[T comparable] struct {
	table[T, int64]
	zeros int
}

func (b *batch[T]) len() int {
	if b == nil {
		return 0
	}
	return b.size - b.zeros
}

// all gives the records whose weight is not 0.
func (b *batch[T]) all() iter.Seq[*row[T, int64]] {
	return func(yield func(*row[T, int64]) bool) {
		if b == nil {
			return
		}
		for x := range b.table.all() {
			if x.value != 0 && !yield(x) {
				return
			}
		}
	}
}

// has tells whether the weight of r is not 0.
func (b *batch[T]) has(h uint64, r T) bool {
	if b == nil {
		return false
	}
	x := b.find(h, r)
	return x != nil && x.value != 0
}

// add is what ZSet.Add does, for a valid record. After an error, b is to be thrown away.
func (b *batch[T]) add(h uint64, r T, w int64) (err error) {
	x := b.find(h, r)
	if x == nil {
		if w != 0 {
			b.push(h, r, w)
		}
		return nil
	}
	if x.value == 0 {
		b.zeros--
	}
	if x.value, err = add(x.value, w); x.value == 0 {
		b.zeros++
	}
	return err
}

func (b *batch[T]) clear() {
	b.table.clear()
	b.zeros = 0
}
