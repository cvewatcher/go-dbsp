package dbsp

import "math"

// Go wraps on overflow: the weight of a present fact could become negative, and
// the fact vanish. Weights are thus only computed by these functions. The least
// integer is refused as well, so that every weight has an opposite.

func add(a, b int64) (int64, error) {
	s := a + b
	if b > 0 && s < a || b < 0 && s > a || s == math.MinInt64 {
		return 0, ErrOverflow
	}
	return s, nil
}

func multiply(a, b int64) (int64, error) {
	p := a * b
	if b != 0 && p/b != a || p == math.MinInt64 {
		return 0, ErrOverflow
	}
	return p, nil
}
