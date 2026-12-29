package dbsp

import (
	"iter"
	"slices"
)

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

// between gives some of the rows, by their number.
func (t *table[T, V]) between(from, to int) iter.Seq[*row[T, V]] {
	return func(yield func(*row[T, V]) bool) {
		for _, part := range t.parts {
			for i := max(0, from); i < min(to, len(part)); i++ {
				if !yield(&part[i]) {
					return
				}
			}
			from, to = from-len(part), to-len(part)
			if to <= 0 {
				return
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
//
// In a stream that is a list, a record may come several times: see node.list.
type batch[T comparable] struct {
	table[T, int64]
	zeros  int
	list   bool
	shares bool // some of its parts belong to others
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

// add is what ZSet.Add does, for a valid record. After an error, b is to be thrown away.
func (b *batch[T]) add(h uint64, r T, w int64) (err error) {
	if b.list {
		if w != 0 {
			b.push(h, r, w)
		}
		return nil
	}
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

// summed gives the same changes, where each record comes once: in room if it needs some.
func (b *batch[T]) summed(room *batch[T]) (*batch[T], error) {
	if b == nil || !b.list || b.size <= unindexed && !b.repeats() {
		return b, nil
	}
	room.clear()
	for x := range b.all() {
		if err := room.add(x.hash, x.record, x.value); err != nil {
			return nil, err
		}
	}
	return room, nil
}

// repeats tells whether a record comes several times, in a list of a few.
func (b *batch[T]) repeats() bool {
	var hashes [unindexed]uint64
	n := 0
	for x := range b.all() {
		if slices.Contains(hashes[:n], x.hash) {
			return true
		}
		hashes[n] = x.hash
		n++
	}
	return false
}

// push is for a list too, whose parts may have any size. The first one grows, as it is the
// one that serves again.
func (b *batch[T]) push(h uint64, r T, w int64) {
	if !b.list {
		b.table.push(h, r, w)
		return
	}
	last := len(b.parts) - 1
	if last < 0 || len(b.parts[last]) == cap(b.parts[last]) && (b.shares || cap(b.parts[last]) >= partSize) {
		b.parts = append(b.parts, make([]row[T, int64], 0, min(max(4, b.size), partSize)))
		last++
	}
	b.parts[last] = append(b.parts[last], row[T, int64]{h, r, w})
	b.size++
}

// addAll adds the changes of another one. A list takes the parts of a large one without a
// copy, which has a cost for a small one: it cannot serve again.
func (b *batch[T]) addAll(other *batch[T]) error {
	if other.len() == 0 {
		return nil
	}
	if !b.list || other.size <= 8*unindexed {
		for x := range other.all() {
			if err := b.add(x.hash, x.record, x.value); err != nil {
				return err
			}
		}
		return nil
	}
	for _, part := range other.parts {
		b.parts = append(b.parts, slices.Clip(part))
	}
	b.size += other.size
	b.zeros += other.zeros
	b.shares = true
	return nil
}

func (b *batch[T]) clear() {
	if b.shares {
		b.table, b.shares = table[T, int64]{}, false
	}
	b.table.clear()
	b.zeros = 0
}
