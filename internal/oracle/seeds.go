package oracle

// Operators gives a first input of [Operator] for each operator.
func Operators() (seeds [][]byte) {
	for k := range allOps {
		p := program{ops: []op{{k, 0, 1}}}
		seeds = append(seeds, encode(p, []change{{0, fact{1, 2}, 1}, {1, fact{2, 3}, 1}}, []change{{0, fact{1, 2}, -1}}))
	}
	return seeds
}

// Streams 0 and 1 are the inputs, 2 the variable: closure of input 1.
var closureProgram = program{
	ops:       []op{{opJoin, 2, 1}, {opPlus, 1, 3}},
	variables: 1,
}

// a(x,y) if edge(x,y) and not a(y,_): it may never settle.
var denyingProgram = program{
	ops:       []op{{opSwap, 1, 0}, {opAntiJoin, 3, 2}, {opSwap, 4, 0}},
	variables: 1,
}

func edges(weight int64, pairs ...fact) (s []change) {
	for _, f := range pairs {
		s = append(s, change{1, f, weight})
	}
	return s
}

// A fact holds, and goes on holding by itself while input 1 does not deny it: a
// retraction meets what was found at other iterations.
var lastingProgram = program{
	ops:       []op{{opAntiJoin, 2, 1}, {opPlus, 1, 3}},
	variables: 1,
}

// Programs gives the first inputs of the other functions: the cases R1, R3, R5,
// R6, X11 and E15 of the catalogue, then those that the planted faults have shown
// to be needed.
func Programs() [][]byte {
	return [][]byte{
		encode(closureProgram, edges(1, fact{1, 2}), edges(1, fact{2, 3}), edges(1, fact{1, 3}), edges(1, fact{3, 1}), edges(-1, fact{3, 1}), edges(-1, fact{1, 2})),
		encode(closureProgram, edges(1, fact{1, 2}, fact{2, 3}, fact{3, 2}), edges(-1, fact{1, 2})),
		encode(closureProgram, edges(1, fact{1, 2}, fact{2, 3}, fact{3, 4}, fact{1, 4}), edges(-1, fact{1, 4}), edges(-1, fact{2, 3})),
		encode(closureProgram, edges(1, fact{0, 1}, fact{1, 2}, fact{2, 3}), edges(1, fact{3, 4})),
		encode(denyingProgram, edges(1, fact{1, 2}, fact{2, 3}), edges(1, fact{3, 1}), edges(1, fact{3, 4})),
		encode(closureProgram, edges(1, fact{0, 1}, fact{1, 2}, fact{2, 3}, fact{0, 4}, fact{1, 4}, fact{2, 4}, fact{3, 4}), edges(-1, fact{1, 4})),
		encode(lastingProgram, edges(1, fact{3, 1}), edges(-1, fact{3, 1})),
		encode(program{ops: []op{{opPlus, 0, 1}}}, []change{{0, fact{1, 2}, 2}, {0, fact{1, 2}, 3}}, []change{{0, fact{1, 2}, 1}, {0, fact{1, 2}, -1}}),
		encode(program{ops: []op{{opJoin, 0, 1}, {opAntiJoin, 2, 1}, {opCount, 3, 0}}}, edges(1, fact{1, 2}, fact{2, 1}), edges(-1, fact{2, 1})),
	}
}
