# Pointers

> What may each variable of a program point to, while someone edits it?

This is a [pointer analysis](https://en.wikipedia.org/wiki/Pointer_analysis).

## The relations

Each line of the program is a record of one of four relations:

| Relation | Line of the program |
|---|---|
| `new` | `left = new right` |
| `assign` | `left = right` |
| `load` | `left = *right` |
| `store` | `*left = right` |

Two others follow from them: `points(v, o)` when the variable `v` may hold the address of `o`, and `holds(o, q)` when the object `o` may hold the address of `q`.

```
points(v, o) :- new(v, o).
points(v, o) :- assign(v, w), points(w, o).
points(v, q) :- load(v, w), points(w, o), holds(o, q).
holds(o, q)  :- store(v, w), points(v, o), points(w, q).
```

Each needs the other: they are two variables of the same loop.

## The circuit

![The circuit](circuit.excalidraw.svg)

- A rule with three relations is two joins, one after the other.
- `store` meets `points` twice, for two questions. With `*p = a`, the first join looks for what `p` points to, i.e. the box to write in. The second one looks for what `a` points to, i.e. the cat to write there.
- Four joins look for what a variable points to. `IndexBy` makes them share a memory, where each `Join` would have its own.

```go
byVariable := dbsp.IndexBy(points.Stream, from)
assigned := dbsp.JoinIndexed(dbsp.IndexBy(assigns.Stream, right), byVariable,
	func(l Line, p Points) Points { return Points{l.Left, p.To} })
```

## What a change does

```c
p = new box; q = p; a = new cat; *p = a; b = *q;
```

`b` points to the cat, through the box that `p` and `q` share. When the line `q = p` is removed, `q` points to nothing, and so does `b`. What `p` and `a` point to is not computed again.
