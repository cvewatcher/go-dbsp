// Package dbsp corrects a result when its inputs change, instead of computing
// it again.
//
// A computation is described once, as a [Circuit] of operators over streams.
// The caller then gives changes to its inputs, calls [Circuit.Step], and reads
// the change of the result from its outputs. This holds for recursive
// computations too, with [Loop].
//
// It follows DBSP, by M. Budiu, L. Ryzhyk, G. Zellweger et al., The VLDB
// Journal, 2025, https://doi.org/10.1007/s00778-025-00922-y. The comments that
// name a theorem or a proposition refer to this paper.
package dbsp
