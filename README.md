<div align="center">
	<h1>go-dbsp</h1>
	<p>A Golang implementation of <a href="https://doi.org/10.1007/s00778-025-00922-y">DBSP</a> from Budiu et al.</p>
	<a href="https://pkg.go.dev/github.com/rhizophora/go-dbsp"><img src="https://shields.io/badge/-reference-blue?logo=go&style=for-the-badge" alt="reference"></a>
	<a href="https://coveralls.io/github/rhizophora/go-dbsp?branch=main"><img src="https://img.shields.io/coverallsCoverage/github/rhizophora/go-dbsp?style=for-the-badge" alt="Coverage Status"></a>
	<br>
	<a href="LICENSE"><img src="https://img.shields.io/github/license/rhizophora/go-dbsp?style=for-the-badge" alt="License"></a>
	<a href="https://github.com/rhizophora/go-dbsp/actions/workflows/ci.yaml"><img src="https://img.shields.io/github/actions/workflow/status/rhizophora/go-dbsp/ci.yaml?style=for-the-badge&label=CI" alt="CI"></a>
	<a href="https://github.com/rhizophora/go-dbsp/actions/workflows/codeql-analysis.yaml"><img src="https://img.shields.io/github/actions/workflow/status/rhizophora/go-dbsp/codeql-analysis.yaml?style=for-the-badge&label=CodeQL" alt="CodeQL"></a>
	<a href="https://securityscorecards.dev/viewer/?uri=github.com/rhizophora/go-dbsp"><img src="https://img.shields.io/ossf-scorecard/github.com/rhizophora/go-dbsp?label=openssf%20scorecard&style=for-the-badge" alt="OpenSSF Scorecard"></a>
</div>

You describe a computation once, as a circuit: joins, filters, loops. You then feed it changes, and it gives back the change of the result. It works for recursive computations too, where a fact that disappears may, or may not, take others with it.

## An example

Which node reaches which? The input is a set of edges, and the result all the pairs `(x, y)` such that `x` reaches `y`. A pair is an edge, or a pair followed by an edge.

<div align="center">
	<img src="res/paths.excalidraw.svg" alt="The circuit: edges enter a loop, where each path is joined with the edges that follow it">
</div>

```go
type Edge struct{
	From, To int
}

c := dbsp.NewCircuit()
edges := dbsp.NewSetInput[Edge](c, "edges")
paths := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[Edge] {
	path := dbsp.NewVariable[Edge](l, "path")
	longer := dbsp.Join(path.Stream, edges.Stream,
		func(p Edge) int { return p.To },
		func(e Edge) int { return e.From },
		func(p, e Edge) Edge { return Edge{p.From, e.To} })
	path.Define(dbsp.Plus(edges.Stream, longer))
	return path.Result()
})
out := dbsp.NewOutput(paths, "paths")
if err := c.Build(); err != nil {
	log.Fatal(err)
}

if err := edges.Insert(Edge{1, 2}, Edge{2, 3}); err != nil {
	log.Fatal(err)
}
if err := c.Step(ctx, 1000, ""); err != nil {
	log.Fatal(err)
}
fmt.Println(out.Change()) // map[{1 2}:1 {1 3}:1 {2 3}:1]
```

The next steps give:

| Change of the edges | Change of the pairs |
|---------------------|---------------------|
| `+(1,3)`            | nothing: 1 already reached 3 |
| `+(3,1)`            | `+(1,1)` `+(2,1)` `+(2,2)` `+(3,1)` `+(3,2)` `+(3,3)` |
| `-(3,1)`            | the same six, removed |

The last one is the hard one. The graph had a cycle, and each of these pairs could be justified by the others. They all go, since nothing supports them from outside.

**[examples](examples)** goes from a problem to its circuit, then to its code, on six of them: words, a stock, failed logins, a scoreboard, permissions, pointers. It also tells how to read the figures. The [reference](https://pkg.go.dev/github.com/rhizophora/go-dbsp#pkg-examples) shows a step that is refused, and a state that is saved.

## The words

**Weight.** A relation gives each record a weight: 1 for a fact that is present. A change is a relation too, where `-1` removes. Applying a change is an addition.

**Step.** You give changes to the inputs, then call a step. The outputs then hold the change of the result, and nothing else. Add it to what you had to get the whole result.

**Budget.** Each step is told how many records it may visit. Beyond that, it stops with an error. `Stats` tells what the last step took, from which to choose the next budget. It also counts the pairs that joins met and the keys that they looked for, and `Usage` tells what each operator remembers and did.

**Distinct.** After a join, a record weighs as much as it has reasons to be there. `Distinct` brings this back to present or absent. The record leaves when its last reason does.

**Loop.** A loop starts from nothing and repeats its body until nothing moves. Its variables may have different types and depend on each other. At each turn, all of them read the previous one.

## Which operator?

| You want | Use |
|---|---|
| an input of facts, that are present or absent | `NewSetInput`: inserting twice is inserting once, and deleting what is absent does nothing |
| an input of quantities | `NewInput`: weights add up, whatever they are |
| to change, keep or multiply records one by one | `Map`, `Filter`, `FlatMap` |
| to join by a key, to exclude by a key | `Join`, `AntiJoin` |
| several joins of a stream by the same key | `IndexBy` once, then `JoinIndexed`: they share its memory |
| a union | `Plus`, then `Distinct` |
| a difference of weights | `Plus` with `Negate` |
| one result by key | `Reduce`, with `Count`, `Sum`, `Least`, `Greatest` or a function of yours |
| recursion | `Loop` |
| to compare a step with the previous one | `Delay`, `Integrate`, `Differentiate` |

## Files, topics and other streams

An input reads its changes from a decoder, and an output writes its own to an encoder. Those of `encoding/json`, `encoding/gob` and `encoding/xml` work on any `io.Reader` and `io.Writer`: a file, a pipe, a connection.

```go
from, to := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
n, err := edges.Decode(from, 1000) // {"record": {"From": 1, "To": 2}, "weight": 1}
// then a step
err = out.Encode(to)
```

- **You choose the steps.** The second argument is the largest number of changes to take. A count below it means that there are no more for now.
- **Circuits chain.** What an output writes is what an input reads.
- **Messages need a few lines.** The client of a log such as Kafka gives messages with their offsets. A decoder that gives those of a poll, then `io.EOF`, makes a step of each poll. With the last offset as its mark, the saved state tells where to start again. The [reference](https://pkg.go.dev/github.com/rhizophora/go-dbsp#example-Decoder) has this example.

A decoder may read one record of any size in memory. If you do not trust who writes, bound it, e.g. with `http.MaxBytesReader` or the largest message of your topic.

## What you can rely on

- After each step, the outputs are exact: what a computation from scratch would give now, minus what it gave before.
- The way you group changes into steps does not alter the final result. `Delay`, `Integrate` and `Differentiate` are the exception, since they speak of steps.
- The circuit remembers what the present facts need, not their history.
- A step is applied whole, or not at all. Whatever stops it, you get an error and the circuit is as it was before.
- The same change visits as many records on any machine: a budget that passes your tests passes elsewhere.

These are the properties that the [fuzz functions](CONTRIBUTING.md#tests) check, against an evaluation from scratch that shares no code with the library.

## What to know before using it

- **Your functions must be faithful.** The same record must always give the same answer. If not, a deletion will not find what the insertion had produced, and nothing will tell you. Beware of floats: `0` and `-0` are the same record for Go, and `1/x` tells them apart.
- **A loop may never settle**, e.g. if it adds 1 at each turn, or if it denies itself. The budget ends it, and the change that caused it is refused as a whole.
- **One goroutine at a time**, as with a map. A step may start others by itself: see [`Workers`](#several-goroutines).
- **Everything is in memory.** Saving is up to you, and the next section gives the means.
- **Short records are faster, and lighter.** Each record is hashed and compared several times by step. Without pointers in them, i.e. no strings, slices or interfaces, the garbage collector does not look at what the circuit remembers. If yours hold long strings, give them numbers first: on the benchmark `Records`, steps take a quarter less time with numbers.
- **`Reduce` and the operators between steps stay out of loops**, and so do other loops.

## When things go wrong

The library does not know what a crash is, nor where your facts come from. You do. Here is what it gives you to act.

**Something was refused.** Every failure is an error that you can tell with `errors.Is`, and it names the operator. What to do next is yours to decide:

| Error | Meaning | What you can do |
|---|---|---|
| `ErrBudget` | the step would visit more records than allowed | call it again with a larger budget, or `Discard` the changes and give them in smaller parts |
| `ErrOverflow` | a weight does not hold in 64 bits | bound the weights that you accept, use a `SetInput`, or put a `Distinct` before the join that multiplies them |
| `ErrRecord` | a record is not equal to itself, e.g. it holds a `NaN` | refuse this record where it comes from |
| `ErrWeight` | a change that was decoded has no weight | fix who wrote it: `Decode` took nothing, and its decoder has moved on |
| the error of the context | the step was cancelled or took too long | call it again |
| the error of your function | given to `Reduce` | as you see fit |
| `ErrState` | the state to load is of another circuit | start from a new circuit, with all the present facts |
| `ErrBuild`, `ErrNotReady` | the program is wrong | fix it |

An input refuses at once what cannot be, and keeps what waited. When a step fails, its changes still wait. If one of your functions panics, the step is undone too, and the panic goes on.

**Your program stopped.** From time to time, `Save` the circuit: it hands you each record it holds, and you write it as you like. After a crash, build the same circuit, `Load` what you wrote, and replay what came after. To know where that is, give each step a mark, such as a position in your journal: the saved state holds the last one. The outputs of the replayed steps come a second time, with the same marks.

You may also save nothing, and feed all the present facts to a new circuit. The result is the same, and only the first step is longer.

**You may have missed some facts.** Give the whole set of what is present to `Replace` of a `SetInput`. It finds what differs, and the step works on that only.

**You changed the code of a function.** Do not load an old state: the library cannot see the difference. Keep a version next to what you save.

[SECURITY.md](SECURITY.md) tells what holds when the records come from someone hostile.

## A word on performances

A change costs three things: time, memory that is allocated then thrown away, and memory that stays. The first is what you wait for, the second is work for the garbage collector, and the third decides on the size of the machine. All three are measured here.

```
goos: linux
goarch: amd64
pkg: github.com/rhizophora/go-dbsp
cpu: Intel(R) Xeon(R) Processor @ 2.30GHz
BenchmarkClosure/W1_chain           	      66	  10478219 ns/op	 2863088 B/op	     937 allocs/op
BenchmarkClosure/W2_sparse          	    5338	    124003 ns/op	   46635 B/op	      57 allocs/op
BenchmarkClosure/W3_acyclic         	   11004	     61331 ns/op	   16638 B/op	      49 allocs/op
BenchmarkClosure/W4_cyclic          	     147	   4817762 ns/op	 1314182 B/op	     470 allocs/op
BenchmarkClosure/W5_batch           	     147	   5312370 ns/op	 1986119 B/op	     546 allocs/op
BenchmarkIdle/10                    	  654857	      1332 ns/op	133.2 ns/operator	     957 B/op	       8 allocs/op
BenchmarkIdle/100000                	  607249	      1644 ns/op	0.01645 ns/operator	     958 B/op	       8 allocs/op
BenchmarkJoinLoad                   	      14	  49191662 ns/op	491.9 ns/record	30499880 B/op	    3256 allocs/op
BenchmarkRecords/numbers            	     149	   4583057 ns/op	 1764943 B/op	    2112 allocs/op
BenchmarkRecords/names              	     100	   6599228 ns/op	 2678977 B/op	    2346 allocs/op
```

An operation is one step on a graph that is loaded already, except for `JoinLoad`, which loads 100,000 records. `Idle` changes what 3 operators read, among 20 others or 200,000. `W1` cuts the middle of a chain of 200 nodes, `W2` and `W3` replace one edge out of some 2,000, and `W5` replaces 50.

- **Small changes are its strength.** The work follows the records that move, and not those that are there.
- **Large changes are not.** When a change moves much of the result, computing again is faster: from somewhere between 1 and 10 links replaced, on a graph of 500 hosts. Measure on your case, and if most of your changes are like this, start again each time.
- **The first step is slow.** With 3 million facts, given and derived, loading takes some 5 s on one goroutine. Load them by some 20,000 at a time: larger steps are no faster, and a single one takes almost three times the memory.
- **With hundreds of rules, share indexes** (`IndexBy`): it is what keeps 514 rules within the memory of 15.

### Several goroutines

```go
c := dbsp.NewCircuit()
if err := c.Workers(runtime.GOMAXPROCS(0)); err != nil {
	log.Fatal(err)
}
```

A step then uses up to this number of goroutines when it has many records to read, for the operators that do not depend on each other, and inside of each. `Load` does too. The default is 1.

- **Your functions are called by several goroutines at once.** Those that only look at their arguments are safe. A counter, a cache or a slice that serves again needs a lock.
- **Results do not depend on it**, nor do `Stats`, what is remembered, or whether a budget is enough. When it is not, a step may go a few hundred records further by operator before it stops.
- **Small steps gain nothing**: below some 1,000 records to read at once, a step stays on its goroutine.

On 2 cores, for the closure of 20,000 links between as many nodes, 2.1 million entries in all:

| `BenchmarkWorkers` | 1 goroutine | 2 goroutines |
|---|---|---|
| Loading the links | 1.85 s | 1.40 s |
| Removing a tenth of them, or putting it back | 1.76 s | 1.17 s |
| Loading the state that was saved | 0.87 s | 0.80 s |

Run it on your machine to know what more cores give.

### How it works

[HOW-IT-WORKS.md](HOW-IT-WORKS.md) explains the choices behind the code, and what each of them gives: what is remembered and how, why joins share it, why many changes are sorted first, and where the time goes.

### Comparison

The same changes go to five programs, that must give the same results: this module, `ddflow-go`, the crate `dbsp` of Feldera, Differential Dataflow, and a program written by hand that starts again each time. The length of a bar is the share of the worst program on this metric, on a log scale as wide as from 1 to 10,000: a bit longer means a lot more. The value is next to it.

**An attack graph**: 100 hosts in 4 subnetworks, 20 vulnerabilities on each.

![Time, bytes and allocations for three changes of an attack graph](res/benchmarks-attack.svg)

Over the 300 cases of a small attack graph, the module is the fastest in 278. Among the three libraries, it allocates the fewest bytes and holds the least memory in all.

**The same, on a platform**: up to 3 million facts, with rules that recurse and negate.

![Time, bytes and allocations for a change of a platform, at three sizes](res/benchmarks-platform.svg)

**Which host reaches which**: a closure, which is all that `ddflow-go` does.

![Time, bytes and allocations for three changes of a closure](res/benchmarks-closure.svg)

`ddflow-go` is the fastest in 45 of the 96 cases of closure, and this module in 31.

The memory that stays, once all is loaded:

| | **this module** | `ddflow-go` | crate `dbsp` | Differential Dataflow |
|---|---|---|---|---|
| Attack graph, 100 hosts | **1.4 MB** | | 3.0 MB | 3.0 MB |
| Closure, 500 hosts and 1,000 links | **10 MB** | 14 MB | 14 MB | 32 MB |
| Platform, 100,000 services | **168 MB** | | 228 MB | 250 MB |

The process takes more than this: garbage waits to be collected. On this platform, it went up to 0.55 GB here, and to 0.32 GB with Differential Dataflow.

These are medians, over 5 graphs for the attack graph and the closure, and over the 18 kinds of change of one graph for the platform, each engine with a single thread (Go 1.27.5, crate `dbsp` 0.401.0, Differential Dataflow 0.26.1, 29 December 2026). Bytes and allocations come from the runtime for Go, and from an allocator that counts for Rust, which slows these two by 4 to 8%. The [comparison](benchmarks/README.md) covers 102 setups, and tells how they were chosen and how to run them.

## Other implementations

| | **this module** | [`l7mp/dbsp`](https://github.com/l7mp/dbsp) | [`ddflow-go`](https://github.com/amritraj7237/ddflow-go) | [crate `dbsp`](https://github.com/feldera/feldera) | [Differential Dataflow](https://github.com/TimelyDataflow/differential-dataflow) | [`pydbsp`](https://github.com/brurucy/pydbsp) |
|---|---|---|---|---|---|---|
| Language | Go | Go | Go | Rust | Rust | Python |
| Made for | a computation inside of your program | Kubernetes controllers | the closure of a graph, and sums | the engine of Feldera, by the authors of the theory | data-parallel computations, on several machines | research |
| Records | ✅ any comparable type | 🟡 documents | ✅ any comparable type | ✅ | ✅ | ✅ |
| Recursion inside a step | ✅ one or several relations | ❌ | 🟡 closure only | ✅ and nested | ✅ and nested | ✅ |
| Exclusion by a key | ✅ | ❌ | ❌ | ✅ | ✅ | 🟡 in its Datalog |
| Limit on the work of a step | ✅ records visited, and a context | ❌ | ❌ | 🟡 the caller may pause | 🟡 the caller may pause | ❌ |
| A step that fails is undone | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Weight that does not hold in 64 bits | ✅ an error | ❌ wraps | ❌ wraps | ❌ wraps | ❌ wraps | ✅ no limit |
| Save and load the state | ✅ you write it where you like | ❌ | ❌ | ✅ in its own storage | ❌ | 🟡 storage to provide |
| Several threads for a computation | ✅ for large steps | ❌ | ❌ | ✅ | ✅ | ❌ |
| More data than memory | ❌ | ❌ | ❌ | ✅ | 🟡 storage to provide | 🟡 storage to provide |
| Query language | ❌ | ✅ SQL, aggregations | ❌ | ✅ SQL, with Feldera | ❌ | ✅ Datalog |
| Dependencies | none | 8 modules | none | 356 crates | 27 crates | none |
| License | Apache-2.0 | MIT | MIT | MIT or Apache-2.0 | MIT | MIT |

✅ yes, 🟡 in part, ❌ not found. Read in the sources on 26 December 2026.

This module brings to Go the recursion of the Rust engines, with steps that you can bound and that leave nothing behind when they fail. If your data does not hold in memory, or needs several machines, look at the two in Rust.

## Requirements

What the module has to do, where it comes from, and what checks it. The tests refer to these identifiers.

| | Requirement | Because | Checked by |
|---|---|---|---|
| F1 | A relation is a set of records with integer weights, i.e. a Z-set. A record is of any comparable type of Go | this is what the theory computes on | cases Z, `FuzzZSet` |
| F2 | A circuit is built from inputs, `Map`, `Filter`, `FlatMap`, `Plus`, `Negate`, `Join`, `AntiJoin`, `Distinct`, `Reduce` and outputs | they cover the relational algebra, with aggregates | cases O, `FuzzOperator` |
| F3 | A loop computes a fixed point from nothing, over one or several relations of different types that depend on each other | recursive questions: what reaches what, who may do what | cases R, `FuzzLoop` |
| F4 | After each step, an output gives exactly the change of the result: what an evaluation from scratch gives now, minus what it gave before | a wrong change is never corrected by the next ones | `FuzzCircuit`, `FuzzLoop` |
| F5 | How changes are grouped in steps does not alter the final result | the one who feeds the circuit chooses the steps | E7, `FuzzSplit` |
| F6 | A misuse is refused when the circuit is built if it can be seen there, and by an error of the step otherwise | a program that is wrong should not run | cases X |
| C1 | The work of a step is bounded, by a number of records and by a context | a loop may never settle, and a join may give a result for each pair | E8, V1 to V3, X10, X11 |
| C2 | A step is applied whole, or not at all. After an error, the circuit can be used | a circuit lives as long as the program that holds it | V1 to V5, `FuzzUndo` |
| C3 | The state can be saved between two steps, and a new circuit goes on from it as the first would have | programs stop | V6 to V9, `FuzzRestore` |
| C4 | An input can be told what is present, and works out the changes | facts get lost, or come twice | V10, V11 |
| Q1 | The circuit remembers what the present facts need, whatever happened before | memory would grow for ever | R2, V7, `FuzzHistory` |
| Q2 | On a change of a few records, with one thread, it is as fast as the engines in Rust | they are the reference | [benchmarks](benchmarks/README.md) |
| Q3 | A step gives the same result and visits as many records each time | a budget that passes the tests has to pass elsewhere | `Test_U_SameWorkEachTime` |
| Q4 | Several goroutines give the same results, visit as many records and remember the same as one | their number depends on the machine | P1 to P3, `FuzzWorkers`, and all the cases again with `-workers` |
| M1 | The package depends on the standard library only. Its tests may use more | what you import is what you have to trust | CI |

The cases are changes with the result that is expected each time. Their number is in the name of the test, e.g. `Test_U_R5_AnotherRoad`, next to where the case comes from: the paper, the tests of another implementation, the specification of Go, or this module.

| Cases | Assess |
|---|---|
| Z1 to Z5 | addition, opposites and copies of Z-sets |
| O1 to O14 | each operator, on the examples of the paper and on records that meet, cancel, or change on both sides at once |
| R1 to R14 | loops: cycles that lose their support, facts that have several reasons, relations that depend on each other, a loop that denies itself. R14 is the most complex one, an attack graph |
| E1 to E16 | what is valid and easily forgotten: nothing at all, the same thing twice, a deletion before its insertion, very long chains, `0` and `-0`, pointers |
| X1 to X15 | what is refused: circuits that are badly built, weights that overflow, records that are not equal to themselves, loops that never settle. X13 and X14 cannot be seen by the module, and are in [what to know](#what-to-know-before-using-it) |
| V1 to V11 | budgets, steps that are undone, states that are saved, facts that were lost |

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) explains how the code holds together and how to add an operator, and [HOW-IT-WORKS.md](HOW-IT-WORKS.md) why it is so.

The module is under [Apache-2.0](LICENSE). Some cases of the tests come from those of the crate `dbsp` of [Feldera](https://github.com/feldera/feldera), under the [MIT license](https://github.com/feldera/feldera/blob/main/LICENSE).
