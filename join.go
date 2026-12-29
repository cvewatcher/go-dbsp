package dbsp

import (
	"sync"
	"sync/atomic"
)

// Index is a stream that is remembered by a key, for joins to find its records.
// All the joins that read the same Index share this memory, where each [Join]
// would have its own.
//
// Joins in a loop and outside of it do not share: they do not read a stream at
// the same time.
type Index[K, T comparable] struct {
	stream *Stream[T]
	key    func(T) K
	in     map[*LoopBody]*indexed[K, T]
}

// IndexBy remembers s by a key, from the first join that reads it.
func IndexBy[T, K comparable](s *Stream[T], key func(T) K) *Index[K, T] {
	s.node.require(key != nil)
	return &Index[K, T]{s, key, map[*LoopBody]*indexed[K, T]{}}
}

// indexed is an index at a place of the circuit.
type indexed[K, T comparable] struct {
	*trace[K, T]
	stream *Stream[T]
	recent atomic.Pointer[byKey[K]] // changes of this iteration, when a join asked for them
	lock   sync.Mutex               // to make recent
}

// here returns the memory for a join that is being built. It learns the changes
// of an iteration after all joins have run: until then, they read what was there
// before.
func (x *Index[K, T]) here() *indexed[K, T] {
	c := x.stream.node.circuit
	if at := x.in[c.loop]; at != nil {
		return at
	}
	n := attach(c, "index", x.stream.node)
	n.name, n.part, n.record = x.stream.node.name, x.stream.node.part, x.stream.node.record
	at := &indexed[K, T]{trace: newTrace(n, x.key), stream: x.stream}
	n.remember = func(i int) error {
		at.recent.Store(nil)
		return at.addAll(at.stream.changes[i], i, nil)
	}
	n.forget = func() { at.recent.Store(nil) }
	x.in[c.loop] = at
	return at
}

// byKey finds the rows of a table by key: the last one, then each tells the one before.
type byKey[K comparable] struct {
	last   table[K, int]
	before []int // or -1
}

// prepare puts the changes of an iteration in recent. Several joins may ask for it at once.
func (at *indexed[K, T]) prepare(i int) {
	at.lock.Lock()
	defer at.lock.Unlock()
	if at.recent.Load() != nil {
		return
	}
	changes, n := at.stream.changes[i], 0
	recent := &byKey[K]{before: make([]int, changes.size)}
	for x := range changes.table.all() {
		k := at.key(x.record)
		h := at.high(k, 0)
		if last := recent.last.find(h, k); last != nil {
			recent.before[n], last.value = last.value, n
		} else {
			recent.before[n] = -1
			recent.last.push(h, k, n)
		}
		n++
	}
	if last := &recent.last; last.index == nil && last.size > unindexed {
		last.reindex() // before several read it, as find would do it
	}
	at.recent.Store(recent)
}

// Join gives merge(a, b) for each pair of records with the same key. Its weight
// is the product of theirs.
func Join[A, B, K, C comparable](
	a *Stream[A],
	b *Stream[B],
	keyA func(A) K,
	keyB func(B) K,
	merge func(A, B) C,
) *Stream[C] {
	return JoinIndexed(IndexBy(a, keyA), IndexBy(b, keyB), merge)
}

// JoinIndexed is [Join] on streams that other joins read by the same key.
func JoinIndexed[A, B, K, C comparable](a *Index[K, A], b *Index[K, B], merge func(A, B) C) *Stream[C] {
	left, right := a.here(), b.here()
	out := newStream[C](a.stream.node.circuit, "join", a.stream.node, b.stream.node)
	out.node.require(merge != nil)
	out.node.product = true

	// The change of a join is da*b + a*db + da*db, where a and b are what they
	// were: a join is bilinear, i.e. it behaves like a product. This is Theorem 3
	// of the paper on DBSP, https://doi.org/10.1007/s00778-025-00922-y.
	flipped := func(s B, r A) C { return merge(r, s) }
	withB := func(out *Stream[C], i int, x *row[A, int64]) error { return half(out, i, x, left, right, merge) }
	withA := func(out *Stream[C], i int, x *row[B, int64]) error { return half(out, i, x, right, left, flipped) }
	fromA := func(out *Stream[C], i int, x *row[A, int64]) error { return both(out, i, x, left, right, merge) }
	fromB := func(out *Stream[C], i int, x *row[B, int64]) error { return both(out, i, x, right, left, flipped) }
	out.node.run = func(i int) error {
		da, err := a.stream.read(out.node, i)
		if err != nil {
			return err
		}
		out.node.work.Lookups += da.len()
		if err := split(out, i, da, withB); err != nil {
			return err
		}
		db, err := b.stream.read(out.node, i)
		if err != nil {
			return err
		}
		out.node.work.Lookups += db.len()
		if err := split(out, i, db, withA); err != nil || da.len() == 0 || db.len() == 0 {
			return err
		}
		out.node.work.Lookups += min(da.len(), db.len())
		if da.len() < db.len() {
			left.prepare(i)
			return split(out, i, db, fromB)
		}
		right.prepare(i)
		return split(out, i, da, fromA)
	}
	return out
}

// half joins a change of one side with what the other had.
func half[T, U, K, C comparable](
	out *Stream[C],
	i int,
	x *row[T, int64],
	mine *indexed[K, T],
	theirs *indexed[K, U],
	merge func(T, U) C,
) error {
	k := mine.key(x.record)
	if err := valid(k); err != nil {
		return err
	}
	for u, m := range theirs.group(k) {
		if err := pair(out, i, merge(x.record, u), x.value, m); err != nil {
			return err
		}
	}
	return nil
}

// both joins a change of one side with those of the other, that are prepared.
func both[T, U, K, C comparable](
	out *Stream[C],
	i int,
	x *row[T, int64],
	mine *indexed[K, T],
	theirs *indexed[K, U],
	merge func(T, U) C,
) error {
	changes, recent := theirs.stream.changes[i], theirs.recent.Load()
	k := mine.key(x.record)
	last := recent.last.find(mine.high(k, 0), k)
	if last == nil {
		return nil
	}
	for n := last.value; n >= 0; n = recent.before[n] {
		u := changes.row(n)
		if u.value == 0 {
			continue
		}
		m := moment{int32(i), u.value} // #nosec G115 -- up to lastIteration
		if err := pair(out, i, merge(x.record, u.record), x.value, m); err != nil {
			return err
		}
	}
	return nil
}

// pair joins a change of iteration i with a record of the other side. A pair
// exists once both of its records do, hence at the later iteration of the two.
func pair[C comparable](out *Stream[C], i int, r C, w int64, m moment) error {
	out.node.work.Pairs++
	p, err := multiply(w, m.weight)
	if err != nil {
		return err
	}
	return out.emitNew(max(i, int(m.iteration)), r, p)
}

// AntiJoin keeps the records of a whose key has no positive weight in b, the
// weight of a key being the sum of those of its records.
func AntiJoin[A, B, K comparable](
	a *Stream[A],
	b *Stream[B],
	keyA func(A) K,
	keyB func(B) K,
) *Stream[A] {
	c := a.node.circuit
	c.parts = "antijoin/"
	defer func() { c.parts = "" }()

	present := Distinct(Map(b, keyB))
	denied := Join(a, present, keyA, itself[K], func(r A, _ K) A { return r })
	return Plus(a, Negate(denied))
}
