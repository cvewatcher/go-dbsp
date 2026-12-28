package dbsp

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
	recent *byKey[K] // changes of this iteration, when a join asked for them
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
	at := &indexed[K, T]{newTrace(n, x.key), x.stream, nil}
	n.remember = func(i int) error {
		at.recent = nil
		return at.addAll(at.stream.changes[i], i, nil)
	}
	n.forget = func() { at.recent = nil }
	x.in[c.loop] = at
	return at
}

// byKey finds the rows of a table by key: the last one, then each tells the one before.
type byKey[K comparable] struct {
	last   table[K, int]
	before []int // or -1
}

// changes gives those of an iteration by key.
func (at *indexed[K, T]) changes(i int) *byKey[K] {
	if at.recent == nil {
		z, n := at.stream.changes[i], 0
		at.recent = &byKey[K]{before: make([]int, z.size)}
		for x := range z.table.all() {
			k := at.key(x.record)
			h := at.high(k, 0)
			if last := at.recent.last.find(h, k); last != nil {
				at.recent.before[n], last.value = last.value, n
			} else {
				at.recent.before[n] = -1
				at.recent.last.push(h, k, n)
			}
			n++
		}
	}
	return at.recent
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

	// The change of a join is da*b + a*db + da*db, where a and b are what they
	// were: a join is bilinear, i.e. it behaves like a product. This is Theorem 3
	// of the paper on DBSP, https://doi.org/10.1007/s00778-025-00922-y.
	out.node.run = func(i int) error {
		da, err := a.stream.read(i)
		if err != nil {
			return err
		}
		out.node.work.Lookups += da.len()
		err = half(da, left, right, func(r A, w int64, s B, m moment) error {
			return pair(out, i, merge(r, s), w, m)
		})
		if err != nil {
			return err
		}
		db, err := b.stream.read(i)
		if err != nil {
			return err
		}
		out.node.work.Lookups += db.len()
		err = half(db, right, left, func(s B, w int64, r A, m moment) error {
			return pair(out, i, merge(r, s), w, m)
		})
		if err != nil || da.len() == 0 || db.len() == 0 {
			return err
		}
		out.node.work.Lookups += min(da.len(), db.len())
		now := int32(i) // #nosec G115 -- up to lastIteration
		if da.len() < db.len() {
			return both(db, right, da, left.changes(i), func(s B, w int64, r A, v int64) error {
				return pair(out, i, merge(r, s), w, moment{now, v})
			})
		}
		return both(da, left, db, right.changes(i), func(r A, w int64, s B, v int64) error {
			return pair(out, i, merge(r, s), w, moment{now, v})
		})
	}
	return out
}

// half meets the changes of one side with what the other had.
func half[T, U, K comparable](
	changes *batch[T],
	mine *indexed[K, T],
	theirs *indexed[K, U],
	meet func(r T, w int64, u U, m moment) error,
) error {
	for x := range changes.all() {
		k := mine.key(x.record)
		if err := valid(k); err != nil {
			return err
		}
		for u, m := range theirs.group(k) {
			if err := meet(x.record, x.value, u, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// both meets the changes of the two sides.
func both[T, U, K comparable](
	changes *batch[T],
	mine *indexed[K, T],
	others *batch[U],
	by *byKey[K],
	meet func(r T, w int64, u U, v int64) error,
) error {
	for x := range changes.all() {
		k := mine.key(x.record)
		last := by.last.find(mine.high(k, 0), k)
		if last == nil {
			continue
		}
		for n := last.value; n >= 0; n = by.before[n] {
			u := others.row(n)
			if u.value == 0 {
				continue
			}
			if err := meet(x.record, x.value, u.record, u.value); err != nil {
				return err
			}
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
