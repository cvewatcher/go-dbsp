package dbsp

import "errors"

var (
	// ErrBuild is returned for a circuit that is not well built.
	ErrBuild = errors.New("invalid circuit")

	// ErrNotReady is returned when the circuit is still being built, or is
	// already in a step.
	ErrNotReady = errors.New("circuit not ready")

	// ErrBudget is returned when a step would visit more records than allowed.
	ErrBudget = errors.New("budget spent")

	// ErrOverflow is returned when a weight does not hold in 64 bits.
	ErrOverflow = errors.New("weight overflow")

	// ErrRecord is returned for a record, or a key, that is not equal to
	// itself: it could never be deleted. It holds a NaN, or an interface with a
	// value that Go cannot compare, such as a slice.
	ErrRecord = errors.New("record not equal to itself")

	// ErrWeight is returned by Decode for a change whose weight is 0, or missing.
	ErrWeight = errors.New("change without weight")

	// ErrState is returned by Load when the state is not one of this circuit.
	ErrState = errors.New("state of another circuit")
)

// valid tells whether r can be found again once in a map.
func valid[T comparable](r T) (err error) {
	defer func() {
		// Go panics when an interface holds a value that it cannot compare.
		if recover() != nil {
			err = ErrRecord
		}
	}()
	if r != r { //nolint:staticcheck // true for NaN, and for what holds one
		return ErrRecord
	}
	return nil
}
