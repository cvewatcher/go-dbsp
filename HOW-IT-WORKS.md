# How it works

Why the code is made as it is, and what each choice gives. [CONTRIBUTING.md](CONTRIBUTING.md) tells how to change it.

 - [In short](#in-short)
 - [A step](#a-step)
 - [One time out of two](#one-time-out-of-two)
 - [What an operator remembers](#what-an-operator-remembers)
 - [Joins](#joins)
 - [Many changes at once](#many-changes-at-once)
 - [All or nothing](#all-or-nothing)
 - [The changes of a step](#the-changes-of-a-step)
 - [Fewer allocations](#fewer-allocations)
 - [Where the time goes](#where-the-time-goes)
 - [Measuring it again](#measuring-it-again)

## In short

The theory says what to compute. It leaves open what to remember, and how. This is where time and memory go, and each choice below was kept because a measure showed what it gives.

The table takes a choice away, and measures the module without it. The program is the `platform` of the [benchmarks](benchmarks): 100,000 services, 3 million facts given and derived, 15 rules.

| Without | Median change | Mean change | Loading | Memory held |
|---|---|---|---|---|
| *nothing: the module as it is* | *0.065 ms* | *30 ms* | *4.7 s* | *164 MB* |
| [sorted pages](#what-an-operator-remembers), with Go maps instead | 0.050 ms | 43 ms | 7.5 s | 1,365 MB |
| [columns left out](#what-an-operator-remembers) | 0.071 ms | 33 ms | 5.6 s | 250 MB |
| [pages that grow little](#what-an-operator-remembers), doubling instead | 0.059 ms | 26 ms | 5.0 s | 230 MB |
| [shared indexes](#joins) | 0.069 ms | 33 ms | 4.8 s | 171 MB |
| [adding changes together](#many-changes-at-once) | 0.057 ms | 34 ms | 8.5 s | 168 MB |
| [the undo of a step](#all-or-nothing) | 0.064 ms | 32 ms | 5.0 s | 163 MB |
| [tables](#the-changes-of-a-step), with Go maps instead | 0.067 ms | 38 ms | 7.5 s | 165 MB |

Each line is a single run, and two runs of the same code may differ by some 15%: read the large differences, and not the small ones. The median is that of a small change. The mean is driven by the few that move hundreds of thousands of records.

No choice makes everything better. To remember records in Go maps is faster for a small change, and takes eight times the memory.

## A step

![A step](res/step.excalidraw.svg)

An operator receives a change and gives a change. What this saves depends on the operator:

- **Linear ones** (`Map`, `Filter`, `Plus`...) give the same on a sum as on its parts. They apply their definition to the change, and remember nothing.
- **`Join`** needs what the other side already had. It remembers both.
- **`Distinct` and `Reduce`** need the past of the records, or of the keys, that change. They remember what they received.

A stream that has changes wakes the operators that read it, and only these run. A change that concerns 3 operators costs the same in a circuit of 10 and in one of 100,000.

The work of a step then follows the records that move, and not those that are there. When a link is cut in the attack graph of a hundred hosts, 40 records move out of thousands. The step takes 0.04 ms, and a computation from scratch 16 ms.

This is also the limit. When most of the result moves, all this bookkeeping costs more than starting again: the center of a star of 100 hosts leaves in 7.6 ms, against 0.9 ms from scratch.

z⁻¹ is linear too, and yet is memory by definition: it gives what it received just before. `Delay` holds the change of a step until the next one. In a loop, a variable holds the change of an iteration until the next one, then lets it go: this memory lives within a step, and there is nothing of it to save.

## One time out of two

DBSP gives two times to a change in a loop: the step that brought it, and the iteration that found it. An engine that keeps both needs to merge old steps, or its memory grows for ever.

Nobody asks this module for a past step: the next one only compares with the present. Steps are thus summed as they come, and only the iteration stays.

![The history of a record](res/history.excalidraw.svg)

The iteration cannot go. When an edge disappears, a pair that was found through it at iteration 1 may still be found at iteration 3 by another road. The operator has to know both to tell whether the pair stays.

**What it gives.** Memory depends on the present facts, and not on how they came. We loaded a random graph of 1,800 edges, replaced one of them 100,000 times, then put the first graph back. The circuit had 26,887 entries after the first step, and 26,887 after the last one.

**What it costs.** Past steps are gone. A circuit cannot answer for yesterday, and has a single reader.

## What an operator remembers

An operator has to find all the records of a key, or a given record, among millions. A map does this in one jump, and was the first idea. But a map of slices spends memory on its empty places and on a header for each key, and each of its keys may hold pointers that the garbage collector follows.

A trace keeps its entries sorted instead, in pages of less than 512:

![A trace](res/trace.excalidraw.svg)

- **Sorted by a hash.** Records have no order that Go would know: they are only comparable. The hash of the key comes first, for its records to follow each other. The hash of the record comes next. Two records may have the same, thus finding one ends with a comparison.
- **One column for each field.** To search, one only reads the hashes, 4 bytes each, and sixteen fit in a line of the cache.
- **Columns left out.** Most relations are sets, whose weights are all 1, and most operators are out of loops, where iterations are all 0. These columns only exist in the pages that need them. Without this, memory goes from 164 to 250 MB.
- **Little spare room.** `append` doubles a slice. A page grows by an eighth instead, since there are many of them. Doubling takes 230 MB.
- **Changed in place.** The [arrangements](https://doi.org/10.14778/3401960.3401974) of Differential Dataflow, where the sorted columns come from, are never modified: several readers look at them, at different times, and a background work merges them. With a single reader that only looks at the present, a page can change in place, and there is no such work.
- **No pointer added.** If your records have none, the garbage collector skips the pages.

**The size of a page** is a compromise. To insert an entry moves half of a page, and short pages make a longer list of pages to search and to update:

| Entries in a page | Attack graph, median change | 100,000 services: median, mean, loading |
|---|---|---|
| 64 | 0.033 ms | 0.060 ms, 37 ms, 6.8 s |
| 128 | 0.034 ms | 0.058 ms, 31 ms, 5.4 s |
| **512** | **0.039 ms** | **0.065 ms, 30 ms, 4.7 s** |
| 2,048 | 0.041 ms | 0.070 ms, 28 ms, 4.6 s |
| 8,192 | 0.066 ms | 0.141 ms, 36 ms, 4.8 s |

From 128 to 2,048 the difference is within the noise at scale. A circuit that stays small would prefer 64.

**What it costs.** To find a key is a search in the list of pages, then in one, where a map jumps. On small states, a map is faster: 0.031 ms instead of 0.035 on the attack graph of a hundred hosts, for 6.5 MB instead of 1.4.

## Joins

When both sides change, by Δa and Δb, a join changes by Δa ⋈ b + a ⋈ Δb + Δa ⋈ Δb (Theorem 3 of the [paper](https://doi.org/10.1007/s00778-025-00922-y)), where a and b are what they were.

![A join](res/join.excalidraw.svg)

One could also let a side learn its change first: the third term would then come with the second one. But the memory of this side would be different before and after the join has run, and would thus belong to this join alone. Here, a join reads what was there before the iteration, and indexes learn once all operators have run. The third term is computed apart, and **any number of joins may read the same index**.

**What it gives** depends on how many rules read the same relation. With 514 rules on 10,000 services:

| | Median change | Mean change | Memory held |
|---|---|---|---|
| Shared indexes | 0.11 ms | 5.6 ms | 17 MB |
| An index for each join | 0.13 ms | 31 ms | 36 MB |

With 15 rules, there is little to share, and little to gain. You choose, with `IndexBy`, since only you know that two functions give the same key.

## Many changes at once

Changes arrive in the order in which operators gave them, which says nothing of their place in a trace. Added one by one, each needs a page of its own, that the processor fetches from memory, and moves half of its entries.

![Many changes at once](res/bulk.excalidraw.svg)

From 256 changes, they are sorted first. The hashes are spread evenly: their first bits tell in which bucket a change goes, and only a few changes are left to sort in each. Then, all those of a page are added together. Its entries move once, starting from the end.

**What it gives.** Loading takes 4.7 s instead of 8.5. Small changes do not take this road, and do not pay for it.

**Why 256.** Below, the pages often are in the caches already, and sorting is not worth it.

## All or nothing

A step may fail in its middle: the budget is spent, a weight overflows, a function of yours returns an error or panics. The circuit then has to be what it was.

Each trace notes what it adds: the record, its iteration, its weight. To undo is to add the opposites. This works even if a sum has overflowed on the way, since integers that wrap still form a group.

**What it costs.** A copy of each change until the end of the step. Without it, changes on the attack graph take 0.037 ms instead of 0.039, and loading does not change. This is the price for a budget to be safe: a loop that never settles is stopped, and leaves nothing behind.

## The changes of a step

Between two operators, a stream carries the changes of an iteration: records and their weights, where a record that comes twice is summed. A Go map does this, and was the first idea. When a hundred thousand records are loaded, it is slow for two reasons. It hashes a record again in each operator that the record goes through, since it does not tell the hashes that it computes. And it moves records each time it grows.

A table (`table.go`) keeps the hash next to the record:

- **A hash is computed once**, when a record is made. It follows the record from operator to operator, then tells its place in the traces.
- **Records never move.** They are in a list of parts of 512, and only a small index is made again when the table grows.
- **The index comes when it is needed.** An operator such as `Filter` cannot give a record twice, and reading a list takes no index. Up to 8 records, there is none at all.

**What it gives.** Loading takes 4.7 s instead of 7.5, and allocates 2.6 GB instead of 3.6. On the closure of 500 hosts, a change goes from 2.7 to 2.1 ms. Changes of a few records take the same time.

**A list, when nobody needs the sums.** A `Distinct` and a trace sum what they read. If all those that read a join or a `Map` end up there, through operators that treat each record alone, then to sum before is to do it twice. `Build` finds these streams (`lists`): their changes are lists, where a record may come several times. A `Plus` then takes the lists of its inputs as they are, without a copy. On the rules of an attack graph, when 50,000 facts out of 190,000 leave then come back, this takes 11% less time and 24% fewer bytes. Changes of a few records take the same time.

**What it costs.** 250 lines, i.e. an eighth of the module, and hashes that go along with records in the code of the operators. Giving Go maps their size in advance takes three lines, and gives nothing: loading took 7.4 s instead of 7.1.

## Several goroutines

With [`Workers`](README.md#several-goroutines), a large step is shared in two ways.

**Operators that do not depend on each other run together.** Each has a depth: one more than the deepest of those that it reads. Those of the same depth form a wave. What an operator gives is known by its readers once the wave is over, and traces learn what changed once all have run, as they do on one goroutine.

This is not enough. Most circuits are deeper than wide, and one operator often has most of the work: alone, this gives 7 to 13% on 2 cores.

**An operator cuts its own work in pieces.**

- A `Map` or a join gives some changes to each piece, which has a list of its own for its results. They are put together after.
- A trace is sorted, thus a range of its pages is a trace too. Each piece adds its changes to its pages, and undoing works as before. The cuts are where no two records on both sides have the same hash.
- What a `Distinct` knows of the step is divided by the first bits of the hash, for each piece to look after its records.

A goroutine that has nothing left to do joins the last job that was opened. An operator that starts when all are busy thus gets help later: without it, half of the gain is lost.

**What it gives.** On 2 cores, on the rules of an attack graph, changing 10,000 or 50,000 facts out of 190,000 takes 21 to 30% less time, and loading them 28%. A change also allocates a quarter more bytes, for the results of the pieces.

**What stays on one goroutine**: giving the results of the pieces to the next operators, which is some 20% of the step here. More cores bring less and less, and this part alone bounds the gain to a factor of 5 on such a circuit. It has been measured on 2 cores only.

**Why 512 records.** This is the least that a piece has (`internal/tuning`), and an operator with less than twice as many stays whole. On changes of 1,000 facts, 256 and 1,024 give the same. With 64, a change allocates 40 to 60% more bytes for nothing. With 4,096, half of the gain is lost.

## Loading a state

`Load` reads entries in any order. Each needs its place among millions, thus a page that is not in the caches. `Load` waits to have 262,144 of them, then adds them as a step adds many changes: sorted, a trace after the other, or several at once with `Workers`. For 2.3 million entries of an attack graph, this takes 0.54 s instead of 0.90, and 0.41 s on 2 goroutines. `Save` takes 0.08 s, plus what you do of each entry.

## Fewer allocations

A change on the attack graph takes 43 allocations and 15 kB. Part of it is the result itself, which belongs to you.

- **Types, not interfaces.** An operator is generic: records are kept by value in the pages, and never boxed one by one.
- **Tables that serve again.** An iteration needs a table for the changes of each operator, and there may be hundreds of iterations. The table of the previous one is cleared and used again, up to 512 records. To clear an index costs its capacity, whatever it holds: beyond this size, a single large iteration would make all the next ones pay. On a ring of hosts, where a change takes many short iterations, this brings the allocations from 2,700 to 1,078 for each change, and bytes from 2.6 to 1.6 MB. The time does not change by more than the noise.
- **Nothing kept from a large step.** What a first loading needed is released, unless the next steps have a use for it.

## Where the time goes

From the profile of `BenchmarkClosure/W3_acyclic`, a small change in a graph of 1,000 nodes that takes 0.057 ms:

| Part | Share |
|---|---|
| finding the place of an entry | 34%, of which 5 points are hashes of records |
| inserting in pages, and removing | 19% |
| tables, that carry the changes of a step | 17% |
| Go maps: tables by iteration, and the result | 13% |
| allocating | 7% |
| garbage collection | 3% |
| other hashes | 2% |

Some of these overlap, e.g. a table that allocates. The rest is the logic of the operators, and what the runtime does around.

A consequence for whoever uses the module: **short records matter.** On `BenchmarkRecords`, the same query takes 5.0 ms on numbers and 6.9 ms on names of 40 characters. If your facts are known by long names, give them numbers first.

### Memory held, memory taken

A process takes more memory than what the module holds. Go lets garbage grow up to the size of what is alive before collecting it, by default, and a loading makes a lot of it. With 100,000 services:

| | Held after the last change | Most that the process took |
|---|---|---|
| this module | 168 MB | 551 MB |
| Differential Dataflow | 250 MB | 319 MB |

The [guide of the garbage collector](https://go.dev/doc/gc-guide) explains `GOGC` and `GOMEMLIMIT`, which are yours to set.

## Measuring it again

```sh
go test -run '^$' -bench Closure/W3 -cpuprofile cpu.out .
go tool pprof -http : cpu.out
```

To know what a choice gives, change it and compare. The constants `largestPage`, `few` and `reusable` are made for that, and [`benchstat`](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat) tells a difference from the noise. The [benchmarks](benchmarks) compare the module with other engines.
