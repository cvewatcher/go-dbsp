# Examples

Each example starts from a problem, turns it into a circuit, then writes the circuit in Go. They go from the simplest to the most demanding.

| Example | Question | What it shows |
|---|---|---|
| [`wordcount`](wordcount) | How many times does each word appear in documents that are edited? | the shortest circuit: `FlatMap`, `Reduce` |
| [`stock`](stock) | Which products have to be ordered again? | weights as quantities, `Join`, `Filter`, `AntiJoin` |
| [`logins`](logins) | Which addresses failed to log in too often lately? | time: a sliding window out of `Delay`, `Negate` and `Plus` |
| [`scoreboard`](scoreboard) | Who leads, when a challenge is worth less each time it is solved? | an aggregation that feeds another |
| [`permissions`](permissions) | Who can open what, when groups contain groups? | recursion: `Loop`, and facts that have several reasons |
| [`pointers`](pointers) | What may each variable of a program point to? | two relations that depend on each other, and `IndexBy` |

```sh
go run ./examples/permissions
```

## From a problem to a circuit

1. **Write the inputs as relations.** A relation is a type of record, and each line of the table is a record. If the question is about presence, it is a `SetInput`. If it is about a quantity, the quantity is the weight, and it is an `Input`.
2. **Write the result the same way**, then the sentence that links both: "a user opens a resource if one of the groups that they belong to does".
3. **Name what is in between.** Each noun of the sentence that is neither an input nor the result is a stream, e.g. "the groups that they belong to".
4. **Choose the operators.** "And", on something in common, is a `Join`. "Or" is a `Plus`. "Not" is an `AntiJoin`. "How many" or "the largest" is a `Reduce`. A relation whose definition uses itself is a variable of a `Loop`.
5. **Look for records with several reasons.** After a `Plus`, or a `Join` that forgets a field, a record weighs as many times as it was found. A `Distinct` brings it back to 1.

Changes do not appear in these steps: you describe the result, and the circuit finds how it changes.

## Reading the figures

The figures follow the [paper](https://doi.org/10.1007/s00778-025-00922-y) that defines DBSP.

| Notation | Meaning |
|---|---|
| An arrow with two heads | a stream: a change at each step |
| An arrow with three heads | a stream of streams: a change at each step, and at each iteration of the loop in it |
| ⋈ | `Join` |
| z⁻¹ | what the stream had just before: at the previous step out of a loop (`Delay`), at the previous iteration in one (`Variable`) |
| δ₀ | enters a loop: the change is there at its first iteration |
| ∫ | leaves a loop: the sum of the changes of all iterations |

`Loop` adds δ₀, ∫ and the `distinct` of its variables by itself. An orange operator remembers something: from a step to the next for most, and from an iteration to the next for z⁻¹ and ∫ in a loop, that start empty at each step. A blue one only looks at what it receives.
