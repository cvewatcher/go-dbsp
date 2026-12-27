# How it works

Why the code is made as it is, and what each choice gives. [CONTRIBUTING.md](CONTRIBUTING.md) tells how to change it.

 - [In short](#in-short)
 - [A step](#a-step)
 - [One time out of two](#one-time-out-of-two)
 - [What an operator remembers](#what-an-operator-remembers)
 - [Joins](#joins)
 - [Many changes at once](#many-changes-at-once)
 - [All or nothing](#all-or-nothing)
 - [Fewer allocations](#fewer-allocations)
 - [Where the time goes](#where-the-time-goes)
 - [Measuring it again](#measuring-it-again)

## In short

The theory says what to compute. It leaves open what to remember, and how. This is where time and memory go, and each choice below was kept because a measure showed what it gives.

The table takes a choice away, and measures the module without it. The program is the `platform` of the [benchmarks](benchmarks): 100,000 services, 3 million facts given and derived, 15 rules.

| Without | Median change | Mean change | Loading | Memory held |
|---|---|---|---|---|
| *nothing: the module as it is* | *0.060 ms* | *34 ms* | *7.0 s* | *165 MB* |
| [sorted pages](#what-an-operator-remembers), with Go maps instead | 0.052 ms | 63 ms | 10.9 s | 873 MB |
| [columns left out](#what-an-operator-remembers) | 0.066 ms | 42 ms | 8.5 s | 251 MB |
| [pages that grow little](#what-an-operator-remembers), doubling instead | 0.061 ms | 38 ms | 7.8 s | 232 MB |
| [shared indexes](#joins) | 0.069 ms | 46 ms | 8.3 s | 172 MB |
| [adding changes together](#many-changes-at-once) | 0.061 ms | 40 ms | 11.7 s | 166 MB |
| [the undo of a step](#all-or-nothing) | 0.058 ms | 38 ms | 8.0 s | 162 MB |

Each line is a single run, and two runs of the same code may differ by some 15%: read the large differences, and not the small ones. The median is that of a small change. The mean is driven by the few that move hundreds of thousands of records.

No choice makes everything better. Go maps are faster for a small change, and take five times the memory.

## A step

![A step](res/step.excalidraw.svg)

An operator receives a change and gives a change. What this saves depends on the operator:

- **Linear ones** (`Map`, `Filter`, `Plus`...) give the same on a sum as on its parts. They apply their definition to the change, and remember nothing.
- **`Join`** needs what the other side already had. It remembers both.
- **`Distinct` and `Reduce`** need the past of the records, or of the keys, that change. They remember what they received.

The work of a step then follows the records that move, and not those that are there. When a link is cut in the attack graph of a hundred hosts, 40 records move out of thousands. The step takes 0.047 ms, and a computation from scratch 16 ms.

This is also the limit. When most of the result moves, all this bookkeeping costs more than starting again: the center of a star of 100 hosts leaves in 11 ms, against 0.8 ms from scratch.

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
- **Columns left out.** Most relations are sets, whose weights are all 1, and most operators are out of loops, where iterations are all 0. These columns only exist in the pages that need them. Without this, memory goes from 165 to 251 MB.
- **Little spare room.** `append` doubles a slice. A page grows by an eighth instead, since there are many of them. Doubling takes 232 MB.
- **Changed in place.** The [arrangements](https://doi.org/10.14778/3401960.3401974) of Differential Dataflow, where the sorted columns come from, are never modified: several readers look at them, at different times, and a background work merges them. With a single reader that only looks at the present, a page can change in place, and there is no such work.
- **No pointer added.** If your records have none, the garbage collector skips the pages.

**The size of a page** is a compromise. To insert an entry moves half of a page, and short pages make a longer list of pages to search and to update:

| Entries in a page | Attack graph, median change | 100,000 services: median, mean, loading |
|---|---|---|
| 64 | 0.036 ms | 0.067 ms, 48 ms, 9.7 s |
| 128 | 0.048 ms | 0.057 ms, 37 ms, 7.8 s |
| **512** | **0.050 ms** | **0.060 ms, 34 ms, 7.0 s** |
| 2,048 | 0.053 ms | 0.067 ms, 36 ms, 7.3 s |
| 8,192 | 0.088 ms | 0.096 ms, 46 ms, 8.1 s |

From 128 to 2,048 the difference is within the noise at scale. A circuit that stays small would prefer 64.

**What it costs.** To find a key is a search in the list of pages, then in one, where a map jumps. On small states, a map is faster: 0.036 ms instead of 0.050 on the attack graph of a hundred hosts, for 8.1 MB instead of 1.4.

## Joins

When both sides change, by Δa and Δb, a join changes by Δa ⋈ b + a ⋈ Δb + Δa ⋈ Δb (Theorem 3 of the [paper](https://doi.org/10.1007/s00778-025-00922-y)), where a and b are what they were.

![A join](res/join.excalidraw.svg)

One could also let a side learn its change first: the third term would then come with the second one. But the memory of this side would be different before and after the join has run, and would thus belong to this join alone. Here, a join reads what was there before the iteration, and indexes learn once all operators have run. The third term is computed apart, and **any number of joins may read the same index**.

**What it gives** depends on how many rules read the same relation. With 514 rules on 10,000 services:

| | Median change | Mean change | Memory held |
|---|---|---|---|
| Shared indexes | 0.14 ms | 9.2 ms | 19 MB |
| An index for each join | 0.19 ms | 59 ms | 84 MB |

With 15 rules, there is little to share, and little to gain. You choose, with `IndexBy`, since only you know that two functions give the same key.

## Many changes at once

Changes arrive in the order of a Go map, i.e. in none. Added one by one, each needs a page of its own, that the processor fetches from memory, and moves half of its entries.

![Many changes at once](res/bulk.excalidraw.svg)

From 256 changes, they are sorted first. The hashes are spread evenly: their first bits tell in which bucket a change goes, and only a few changes are left to sort in each. Then, all those of a page are added together. Its entries move once, starting from the end.

**What it gives.** Loading takes 7.0 s instead of 11.7. Small changes do not take this road, and do not pay for it.

**Why 256.** Below, the pages often are in the caches already, and sorting is not worth it.

## All or nothing

A step may fail in its middle: the budget is spent, a weight overflows, a function of yours returns an error or panics. The circuit then has to be what it was.

Each trace notes what it adds: the record, its iteration, its weight. To undo is to add the opposites. This works even if a sum has overflowed on the way, since integers that wrap still form a group.

**What it costs.** A copy of each change until the end of the step. Without it, changes on the attack graph take 0.044 ms instead of 0.050. This is the price for a budget to be safe: a loop that never settles is stopped, and leaves nothing behind.

## Fewer allocations

A change on the attack graph takes 41 allocations and 10 kB. Part of it is the result itself, which belongs to you.

- **Types, not interfaces.** An operator is generic: records are kept by value in the pages, and never boxed one by one.
- **Maps that serve again.** An iteration needs a map for the changes of each operator, and there may be hundreds of iterations. The map of the previous one is cleared and used again, up to 512 records. To clear a map costs its capacity, whatever it holds: beyond this size, a single large iteration would make all the next ones pay. On a ring of hosts, where a change takes many short iterations, this brings the allocations from 2,782 to 1,039 for each change, and bytes from 2.1 to 1.5 MB. The time does not change by more than the noise.
- **Nothing kept from a large step.** What a first loading needed is released, unless the next steps have a use for it.

## Where the time goes

From the profile of `BenchmarkClosure/W3_acyclic`, a small change in a graph of 1,000 nodes that takes 0.06 ms:

| Part | Share |
|---|---|
| finding the place of an entry | 30%, of which 8 points are hashes of records |
| Go maps, that carry the changes of a step | 26% |
| inserting in pages, and removing | 18% |
| other hashes | 6% |
| allocating | 5% |
| garbage collection | 1% |

The rest is the logic of the operators, and what the runtime does around.

Two consequences for whoever uses the module:

- **Short records matter.** A record is hashed each time that one looks for it. On `BenchmarkRecords`, the same query takes 6 ms on numbers and 14 ms on names of 40 characters. If your facts are known by long names, give them numbers first.
- **The maps of changes are the next thing to improve.** They are what makes loading slower than in the engines in Rust.

### Memory held, memory taken

A process takes more memory than what the module holds. Go lets garbage grow up to the size of what is alive before collecting it, by default, and a loading makes a lot of it. With 100,000 services:

| | Held after the last change | Most that the process took |
|---|---|---|
| this module | 169 MB | 580 MB |
| Differential Dataflow | 248 MB | 310 MB |

The [guide of the garbage collector](https://go.dev/doc/gc-guide) explains `GOGC` and `GOMEMLIMIT`, which are yours to set.

## Measuring it again

```sh
go test -run '^$' -bench Closure/W3 -cpuprofile cpu.out .
go tool pprof -http : cpu.out
```

To know what a choice gives, change it and compare. The constants `largestPage`, `few` and `reusable` are made for that, and [`benchstat`](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat) tells a difference from the noise. The [benchmarks](benchmarks) compare the module with other engines.
