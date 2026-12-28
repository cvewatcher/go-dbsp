# Word count

> How many times does each word appear in documents that are edited?

## The relations

| Relation | Record | Weight |
|---|---|---|
| `documents` | name, text | 1 when the document is there |
| `counts` | word, number | 1 |

A document gives its words. Then, for each word, one counts.

## The circuit

![The circuit](circuit.excalidraw.svg)

`FlatMap` gives several records out of one. "the cat and the dog" gives `the` with a weight of 2. `Count` sums these weights by word.

```go
words := dbsp.FlatMap(documents.Stream, func(d Document) []string { return strings.Fields(d.Text) })
counts := dbsp.Reduce(words, func(word string) string { return word }, dbsp.Count[string])
```

## What a change does

To edit a document is to delete the text that was there, and to insert the new one. When "the bird" becomes "a bird":

| Stream | Change |
|---|---|
| `documents` | -1 (b, "the bird"), +1 (b, "a bird") |
| `words` | -1 the, +1 a. The two `bird` cancel out |
| `counts` | -1 (the, 3), +1 (the, 2), +1 (a, 1) |

The other words are not counted again, however many documents there are.
