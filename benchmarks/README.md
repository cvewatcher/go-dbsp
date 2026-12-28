# Comparison with other engines

Five programs maintain the same results, over the same files of changes. This is its own module, for the library to keep no dependency.

```sh
make campaign            # from the root: 5 graphs for each setup, about 25 minutes once built
make campaign DRAWS=1
make platform            # then, the large setups: 8 GB of memory
make plot                # draws both, in res/
bin/campaign -only 'closure/topology=star'   # from here, once built
```

It needs Go, and Rust from the version that the crate `dbsp` asks for. `benchmarks/results.txt` then holds the times in the format of the benchmarks of Go: [`benchstat`](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat) compares two of these files, e.g. before and after a change of the library. The medians are printed, and those that the README of the module gives are in `results/`: `2026-12-28.tsv` for the small setups, and `2026-12-28-platform.tsv` for the large ones.

| Engine | Conditions |
|---|---|
| `scratch` | what one would write by hand for this query: a traversal, then a comparison with the previous answer |
| `dbsp-go` | this library |
| `ddflow-go` | in Go, for the closure only |
| `dbsp-rust` | the crate `dbsp`, with one worker and without storage |
| `differential` | Differential Dataflow, with one worker |

## Three queries

- **Closure**: which host reaches which. The result may be as large as the square of the hosts, and a removal may, or may not, take much of it.
- **Attack**: the attack graph from a host that the attacker holds. A move goes from a held host to another, by a link and a vulnerability that runs there and is exploitable. It has four joins, a `Distinct` and a loop, with a result that grows with links times vulnerabilities.
- **Platform**: the attack graph of services made of libraries, with 14 rules and one more for each class of vulnerabilities. They are written in `engine/platform.go`. A library contains others, statements (VEX) reject vulnerabilities, policies forbid calls, and credentials open services and may be revoked. There are two recursions, one of them over three relations, and three negations.

## The setups

An engine may be good on a shape of graph and bad on another. Palma and Bonomi show it for the generation of attack graphs, on 24,000 networks: [Behind the scenes of attack graphs](https://doi.org/10.1016/j.cose.2025.104576), Computers & Security 157, 2025. The setups take their parameters, and add what changes, since these engines maintain a result.

| Parameter | Values | Why |
|---|---|---|
| Topology | star, ring, tree, power law, four subnetworks linked at 0, 25 or 50%, random, mesh | from the paper: star scales the best, mesh and random the worst |
| Links by host | 0.5 to 8, in directed random graphs | around 1, a large cycle appears: it holds 3% of the hosts at 1, 34% at 1.5 and 62% at 2 |
| Place of the change | most central host, or least central, by closeness | from the paper: what sits on central hosts costs the most |
| Change | a link, a host with all its links, a vulnerability on a host, a vulnerability everywhere | each is undone at the next step, and both ways are timed apart |
| Size of the change | 1 to 200 links replaced | where computing again becomes the faster way |
| Vulnerabilities by host | uniform, binomial, Poisson, Pareto on the central hosts, Pareto on the others | from the paper, where the last one also changes the times |
| Diversity | 0: all hosts have the same; 1: none is shared | from the paper: here, it sets how many hosts a withdrawn vulnerability touches |
| Size | 25 to 200 hosts, 4 to 80 vulnerabilities by host | |

The attack graph is measured on the three topologies that the paper finds the closest to a real network: subnetworks (linked at 25% here), random, and star. Diversity and distribution are crossed with them.

Choices of ours, where the paper leaves room or where its values would blur the comparison:

- **The mean number of vulnerabilities is the same in all distributions.** A difference then comes from how they are spread. The paper gives its Poisson distribution a parameter of 1.
- **Pareto** puts 80% of the vulnerabilities on 20% of the hosts.
- **Power law** is a preferential attachment with two links by new host, which stays sparse.
- **Subnetworks** are complete inside, and the one for the administration is linked to the three others.
- **Links go both ways**, except in the ring and in the graphs that vary the links by host.

The platform varies something else: the number of services, from 1,000 to 300,000, the number of rules, from 15 to 514, and the share of vulnerabilities that statements reject, 80% or 20%, which tells how far the attacker goes. Its events are those of a platform that lives: a statement, a policy, a call, a credential revoked, a service exposed or deployed, a dependency updated, a vulnerability published on any library or on one of the most used.

## How it is measured

- **Agreement first.** At each step, an engine prints how many records changed and a digest of them. A single difference stops the campaign.
- **Time** goes from the changes in memory to the change of the result in memory. Reading files and printing are outside. The first step, which loads everything, is the event `load`.
- **A graph gives one value by event**, the median of its steps, since they depend on each other. The table gives the median over the graphs, the lowest and the highest. The files of times also have the slowest step.
- **The same graphs** serve all the setups that share a topology and a size, for a parameter to be the only thing that differs.
- **The size of the result that moves** is given next to each time, to tell a slow engine from a large change.
- **Bytes and allocations** are those of the step, as `go test -benchmem` counts them. The engines in Go read them from the runtime. Those in Rust go through an allocator that counts (`rust/src/meter.rs`), and are 4 to 8% slower for it on the attack graph.
- **Memory** has two values. What is held is what the engine keeps after the last step: the garbage is collected before in Go, and the allocator tells it in Rust. The peak is what the process reads about itself, garbage included.
- Each run is its own process, in an order drawn from a seed. `-core` binds them to a processor, and `-timeout` ends those that take too long.

## What it shows

- **On the attack graph**, the library is the fastest in 270 cases of 300. Differential Dataflow is in the 30 others, of which 26 are in setups where all hosts have the same vulnerabilities, when one is withdrawn or published. Among the three libraries, it allocates the fewest bytes and holds the least memory in all.
- **Times follow the records that move**, and the parameters act through them. Without diversity, withdrawing a vulnerability moves 3,380 records on the subnetworks, instead of 32, and takes the library 3.2 ms instead of 0.089 ms. With most vulnerabilities on a few hosts, a link that is cut moves 10 records instead of 40.
- **On the closure**, no engine wins everywhere. `ddflow-go` is the fastest to add a link, and among the slowest to remove one from a dense graph, where it starts again from each host that reached it: 44 ms on the mesh, for 0.080 ms to put the link back. The three engines that follow the theory take close times both ways.
- **The hardest graphs have 2 to 4 links by host**, and the densest ones are easier. Paths are long there, and a link often has no substitute. At 8 links by host, cutting one takes the library less time than at 2.
- **A central host** is the worst change of all: when the center of a star leaves, all engines lose to a computation from scratch.

On the platform, when statements reject 20% of the vulnerabilities:

| Services | Facts, given and derived | Loading: `dbsp-go`, `differential`, `scratch` | Median change | Peak | Held |
|---|---|---|---|---|---|
| 10,000 | 0.3 million | 0.32 s, 0.19 s, 0.013 s | 0.047 ms, 0.86 ms, 0.74 ms | 66 MB, 42 MB, 21 MB | 17 MB, 31 MB, 4 MB |
| 100,000 | 3 million | 5.3 s, 2.9 s, 1.0 s | 0.044 ms, 0.67 ms, 316 ms | 0.54 GB, 0.33 GB, 0.16 GB | 168 MB, 251 MB, 35 MB |
| 300,000 | 10 million | 24 s, 12 s, 4.9 s | 0.042 ms, 0.94 ms, 766 ms | 1.6 GB, 1.0 GB, 0.55 GB | 488 MB, 748 MB, 101 MB |

The median is over the 18 kinds of change, each being the median of its steps.

- **The size of the consequence decides**, and not that of the platform. The library is faster than Differential Dataflow for the 18 kinds of change, at each of these sizes. When 80% are rejected, it is for all but one: a dependency updated at 100,000 services takes 1.4 ms instead of 1.2.
- **A vulnerability on a very used library** is the worst event: 0.25 s for half of them at 100,000 services, and up to 0.74 s. At 300,000, the worst took 2.7 s, against 2.5 s for Differential Dataflow. Computing again is then faster.
- **Rules cost little.** With 514 rules on 10,000 services, the median change takes 0.10 ms, against 14 ms for Differential Dataflow. The module holds 18 MB instead of 17, since the joins share their indexes.
- **The program by hand is hard to beat when the attacker goes nowhere**: it only looks at the services that he reaches. With 80% of the vulnerabilities rejected, it takes 6 ms on 100,000 services.

The other graphs hold in the memory of one processor, and the engines in Rust are made for more data and more threads than this. They pay here for what they do not use. The networks are drawn, not observed: they tell how an engine reacts to a parameter, and not what it would do on yours.
