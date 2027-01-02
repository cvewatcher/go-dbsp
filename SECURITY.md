# Reporting Security Issues

Please report any security issue to rhizophora-sec@protonmail.com.

We will assess the risk, and make a fix available before we publish an advisory.

The last released version receives the fixes.

## What the library protects from, and what stays with you

It runs inside your program, opens nothing, and parses nothing. It trusts the circuit and the functions that you give. It does not trust the records: they may come from systems that an attacker partly controls.

| What a hostile record can attempt | Answer |
|---|---|
| Weights that overflow, so that a fact vanishes | Arithmetic is checked. The step ends with `ErrOverflow` and is undone |
| A record that can never be deleted, e.g. one with a `NaN`, or an interface with a value that Go cannot compare | Refused with `ErrRecord`, at the inputs and at the exit of your functions |
| A loop that never ends, or a join that explodes | The budget of the step, which also bounds the memory that it adds |
| A change made to fail each time, so that nothing advances | `Discard` it, or give the changes in smaller parts to find it |

These are yours:

- **The size of the budget.** With `math.MaxInt`, there is no bound.
- **What waits in the inputs.** Records given between two steps are kept until the next one: limit what you accept.
- **The work of your functions.** The budget counts the records that they return, and not what they do before. A `FlatMap` that returns a slice of a million records has already built it.
- **The panics of your functions.** The step is undone, and the panic goes on: it is yours to catch.
- **A saved state.** `Load` checks its shape, not its origin. Sign it, or keep it where nobody else writes.

The library itself does not panic: what a record can cause is an error. An error names the operator and never the record, which may be a secret.

A flaw in one of these answers is a security issue. A program that accepts any change with an unlimited budget is not one of the library.

## Verifying a release

Each release comes with a SBOM, and with a [SLSA](https://slsa.dev) provenance that [`slsa-verifier`](https://github.com/slsa-framework/slsa-verifier) checks:

```sh
slsa-verifier verify-artifact --provenance-path multiple.intoto.jsonl \
  --source-uri github.com/rhizophora/go-dbsp --source-tag <tag> go-dbsp-<version>.tar.gz
```

## Referring to this repository

To refer to this repository using a CPE v2.3, please use `cpe:2.3:a:rhizophora:go-dbsp:*:*:*:*:*:*:*:*` with the `version` set to the tag you are using.
