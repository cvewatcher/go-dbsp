# Stock

> Which products have to be ordered again?

## The relations

| Relation | Record | Weight |
|---|---|---|
| `products` | name, minimum | 1 when the shop sells it |
| `units` | name | how many units are there |
| `low` | name, minimum | 1 when there are fewer units than the minimum |

A unit is like another: there is no need for a record by unit, nor for a field with a quantity. The weight of a name is the number of units, and selling 30 bolts is `Add("bolt", -30)`.

## The circuit

![The circuit](circuit.excalidraw.svg)

The first idea is to compare the level of each product with its minimum, and to keep those that are below. It misses a case: a product that ran out has no unit, hence no level, and the join gives nothing. The circuit thus looks for the products that have enough, and takes the others.

```go
levels := dbsp.Reduce(units.Stream, func(name string) string { return name }, dbsp.Count[string])
shelves := dbsp.Join(products.Stream, levels, name, func(l Level) string { return l.Key },
	func(p Product, l Level) Shelf { return Shelf{p.Name, l.Result, p.Minimum} })
enough := dbsp.Filter(shelves, func(s Shelf) bool { return s.Held >= s.Minimum })
low := dbsp.AntiJoin(products.Stream, enough, name, func(s Shelf) string { return s.Name })
```

## What a change does

There are 500 bolts and 120 nuts, for a minimum of 100. Then, 30 of each are sold:

| Stream | Change |
|---|---|
| `units` | -30 bolt, -30 nut |
| `levels` | -1 (bolt, 500), +1 (bolt, 470), -1 (nut, 120), +1 (nut, 90) |
| `enough` | the same for bolts, and -1 (nut, 120, 100) |
| `low` | +1 nut. Bolts still have enough, and nothing is said about them |
