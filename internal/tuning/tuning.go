// Package tuning holds what tests change to run small circuits on several goroutines.
package tuning

var (
	// Workers is how many goroutines a step may use, unless Circuit.Workers says it.
	Workers = 1

	// Worth is the number of records from which a goroutine is worth its start.
	Worth = 512
)
