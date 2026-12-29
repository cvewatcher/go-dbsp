package dbsp

// Group is the result of a [Reduce] for one key.
type Group[K, R comparable] struct {
	Key    K
	Result R
}

// Reduce gives one result per key, computed by f from the records of this key.
// f is called again for each key that changes, on all its records, and there is
// no result when it returns false. It must not depend on the order of the
// records. Its error ends the step, which returns it.
//
// A key has no result once none of its records has a weight.
func Reduce[T, K, R comparable](
	s *Stream[T],
	key func(T) K,
	f func(ZSet[T]) (R, bool, error),
) *Stream[Group[K, R]] {
	out := newStream[Group[K, R]](s.node.circuit, "reduce", s.node)
	out.node.require(key != nil && f != nil)
	out.node.refuseInLoop()
	in := newTrace(out.node, key)
	given := newTrace(out.node, func(g Group[K, R]) K { return g.Key })

	out.node.run = func(int) error {
		changes, err := s.read(out.node, 0)
		if err != nil {
			return err
		}
		changed := map[K]struct{}{}
		for x := range changes.all() {
			k := key(x.record)
			if err := valid(k); err != nil {
				return err
			}
			changed[k] = struct{}{}
		}
		if err := in.addAll(changes, 0, nil); err != nil {
			return err
		}
		for k := range changed {
			records := ZSet[T]{}
			for r, m := range in.group(k) {
				records[r] = m.weight
			}
			if err := out.node.visit(len(records)); err != nil {
				return err
			}
			if err := reduce(k, records, f, given, out); err != nil {
				return err
			}
		}
		return nil
	}
	return out
}

// reduce replaces the result of a key by that of its present records.
func reduce[T, K, R comparable](
	k K,
	records ZSet[T],
	f func(ZSet[T]) (R, bool, error),
	given *trace[K, Group[K, R]],
	out *Stream[Group[K, R]],
) error {
	change := ZSet[Group[K, R]]{}
	for old := range given.group(k) {
		change[old] = -1
	}
	if len(records) > 0 {
		result, ok, err := f(records)
		if err != nil {
			return err
		}
		if err := valid(result); err != nil {
			return err
		}
		if ok {
			_ = change.add(Group[K, R]{k, result}, 1) // from -1 or 0
		}
	}
	for g, w := range change {
		h := given.hash(g)
		if _, err := given.add(h, g, 0, w); err != nil {
			return err
		}
		if err := out.emitOnce(0, h, g, w); err != nil {
			return err
		}
	}
	return nil
}

// Count sums the weights of a group.
func Count[T comparable](records ZSet[T]) (int64, bool, error) {
	return Sum(func(T) int64 { return 1 })(records)
}

// Sum sums a value of the records of a group, each times its weight.
func Sum[T comparable](value func(T) int64) func(ZSet[T]) (int64, bool, error) {
	return func(records ZSet[T]) (n int64, ok bool, err error) {
		for r, w := range records {
			p, err := multiply(value(r), w)
			if err != nil {
				return 0, false, err
			}
			if n, err = add(n, p); err != nil {
				return 0, false, err
			}
		}
		return n, true, nil
	}
}

// Least gives the first of the records of positive weight in the order of
// compare, which must give 0 for equal records only. A group without any has no
// result.
func Least[T comparable](compare func(a, b T) int) func(ZSet[T]) (T, bool, error) {
	return func(records ZSet[T]) (least T, ok bool, err error) {
		for r, w := range records {
			if w > 0 && (!ok || compare(r, least) < 0) {
				least, ok = r, true
			}
		}
		return least, ok, nil
	}
}

// Greatest is Least in the opposite order.
func Greatest[T comparable](compare func(a, b T) int) func(ZSet[T]) (T, bool, error) {
	return Least(func(a, b T) int { return compare(b, a) })
}
