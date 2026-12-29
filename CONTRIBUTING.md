# Contributing

Issues and pull requests are welcome.

- If necessary, [open an issue](https://github.com/cvewatcher/go-dbsp/issues/new) first.
- A pull request comes with its tests, and keeps the package on the standard library alone. Tests use [`testify`](https://github.com/stretchr/testify).
- For a wrong result, the best report is the input that a fuzz function wrote under `internal/oracle/testdata/fuzz`, or the test case that ClusterFuzzLite attached to its run.

Please report security issues as [SECURITY.md](SECURITY.md) says.

## How the code holds together

[HOW-IT-WORKS.md](HOW-IT-WORKS.md) tells why the code is so, with figures. Here is what to know before changing it.

A **stream** carries the changes of a relation during a step. An **operator** reads streams and emits on its own. Operators run once per step, or once per iteration in a loop, after those that they read. Those of the same depth do not read each other: they form a wave.

**An iteration is the only time that is kept.** DBSP gives two times to a change, its step and its iteration. The next step only compares with the present, so that past steps are summed. The iteration has to stay: when an edge disappears, a pair found at iteration 2 through it may still be found at iteration 5 by another road. A record thus has a **history**: its weights by iteration, most often a single one. Outside of loops, the iteration is always 0, and the operators are the same.

Two rules follow, and most of the difficulty is there:

- A join of records found at iterations 2 and 5 gives a record of iteration 5, when both exist.
- When a record changes at iteration 2, whether it is present at iteration 5 may change too. `Distinct` looks at it again there.

**What an operator remembers is in a trace**, and nowhere else. A trace notes what a step adds. This is what undoes a step that fails, and what `Save` reads.

**A trace is sorted, in small pages.** Its entries follow a hash of the key, then of the record, and each field has its column, as in the [arrangements](https://doi.org/10.14778/3401960.3401974) of Differential Dataflow. A circuit has a single reader, which only looks at the present: pages thus change in place, and are split when they are full. Two records may have the same hash, so that finding one always ends with a comparison.

**Many changes are added together** (`addAll`): sorted by hash, those of a page follow each other, while this page is in the caches of the processor. The programs of the fuzz functions are too small for it: to fuzz this path, set `few` to 1 in `trace.go`.

**The changes of a step are in tables** (`table.go`), and not in Go maps. A table keeps the hash of each record, which follows it from operator to operator and up to its place in a trace: an operator that gives a record as it came passes its hash too. `emitOnce` is for operators that cannot give a record twice, and spares a search. To fuzz tables that grow, lower `partSize` and `unindexed`.

**Goroutines only share what does not change** (`parallel.go`). The operators of a wave run together. Each writes its own streams and traces, and its readers are woken once the wave is over (`tells`). Inside an operator, a work is cut in pieces: some changes for `split`, a range of pages for `addPieces`, a range of hashes for `runTogether`. Each piece has its own place to write to, and the pieces are put together in their order: this is why results and `Stats` do not depend on who did what. Whatever a piece stops on, the others end before the step does.

**A join reads what was there before the iteration**, plus the changes of the other side. Indexes learn these changes once all operators have run (`remember`). This is what lets several joins share an `Index`.

## Adding an operator

Start from the change. If your operator gives the same result on a sum as on its parts separately, like a filter, it needs no memory: apply it to the change. If it has two inputs and behaves like a product, look at `Join`. Otherwise it has to remember, like `Distinct`.

1. Write it in the evaluator of the tests (`op.apply` in `internal/oracle/program.go`), from its definition, in the plainest way.
2. Add its cases, retractions first.
3. Write the operator. `newStream` gives it a place in the circuit, and `run` receives the iteration. Read with `read`, give with `emit`, remember with `newTrace`, or `newSet` when a record is its own key. Whatever comes from a function of the caller goes through `emitNew` or `valid`. Return the errors, and do not undo anything: the step does.
4. Let the fuzz functions draw it: add its kind to the list of `internal/oracle/program.go`, before `loopOps` if a loop accepts it.
5. Break it on purpose, add the fault to `functional_test.go`, and see it found.

## Tests

```sh
make test        # Test_U_: cases, corpus of the fuzz functions, and programs drawn at random
make fuzz        # each fuzz function, 30 seconds (FUZZ_TIME=10m for more)
make functional  # Test_F_: plants faults in copies of the module, and checks that they are found
make bench
```

The name of a test starts with what it needs:

- `Test_U_`, unit tests: the code alone. They run on any computer, without network nor files.
- `Test_F_`, functional tests: more than that, here the Go toolchain and temporary directories. They have the build tag `functional`.

Then comes the identifier of the case, if it has one, as in `Test_U_R5_AnotherRoad`. The [README](README.md#requirements) lists the requirements and the cases that assess them.

In CI, the coverage of the module adds up three runs: the unit tests on one goroutine, then on several, and the engine of the [benchmarks](benchmarks), built with [`-cover`](https://go.dev/doc/build-cover), while its results are compared with those of other programs.

The cases run twice, the second time with `-args -workers 4`. The circuits are small: `internal/tuning` then has them shared from the first record. With `-race`, this is what finds a goroutine that writes where another one reads.

The fuzz functions draw a circuit and its changes from bytes, and compare it with an evaluation from scratch that shares no code with the library. When one fails, Go writes the input under `internal/oracle/testdata/fuzz`. Keep this file: it is a test from now on.

In CI, [ClusterFuzzLite](https://google.github.io/clusterfuzzlite/) runs the same functions, on each pull request and each night. It compiles `internal/oracle/fuzz_test.go` alone, with a `testing` package of its own: this file only holds the fuzz functions, and what they call returns errors. Their first inputs are written by `internal/oracle/corpus`. The corpus is kept in `cvewatcher/fuzzing`, for which the secret `PERSONAL_ACCESS_TOKEN` gives access.

| Function | What always holds |
|---|---|
| `FuzzZSet` | the laws of addition, and a plain map gives the same |
| `FuzzOperator` | one operator gives what its definition gives |
| `FuzzCircuit`, `FuzzLoop` | after each step, the outputs are those of an evaluation from scratch. A loop that never settles spends its budget |
| `FuzzSplit` | how changes are grouped in steps does not alter their sum |
| `FuzzHistory` | the circuit remembers what a new one would, given the present facts |
| `FuzzUndo` | a step that fails moves nothing, and then succeeds for the same work |
| `FuzzWorkers` | the same as `FuzzUndo`, and a circuit on 4 goroutines is always like one that has a single one |
| `FuzzRestore` | a circuit saved and loaded goes on like the first |
