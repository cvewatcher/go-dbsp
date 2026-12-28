# Scoreboard

> Who leads a contest, when a challenge is worth less each time that a team solves it?

## The relations

| Relation | Record | Weight |
|---|---|---|
| `solves` | team, challenge | 1 |
| `values` | challenge, value | 1 |
| `points` | team, challenge, value | 1 |
| `scores` | team, total | 1 |

The value of a challenge is a function of the number of teams that solved it. The score of a team is the sum of the present values of what it solved, including what it solved long ago.

## The circuit

![The circuit](circuit.excalidraw.svg)

`solves` is read twice: to find the value of each challenge, then to give this value to each team that solved it.

```go
values := dbsp.Reduce(solves.Stream, byChallenge, func(teams dbsp.ZSet[Solve]) (int64, bool, error) {
	return max(100, 500-50*int64(len(teams)-1)), true, nil
})
points := dbsp.Join(solves.Stream, values, byChallenge, func(v Value) string { return v.Key },
	func(s Solve, v Value) Points { return Points{s.Team, s.Challenge, v.Result} })
scores := dbsp.Reduce(points, func(p Points) string { return p.Team },
	dbsp.Sum(func(p Points) int64 { return p.Value }))
```

`Count` and `Sum` are functions of the library, and the first `Reduce` shows one of ours.

## What a change does

Red and blue solved `web`, and blue solved `crypto`. Then, green solves `web`:

| Stream | Change |
|---|---|
| `solves` | +1 (green, web) |
| `values` | -1 (web, 450), +1 (web, 400) |
| `points` | red and blue lose 50 on `web`, green gets 400 |
| `scores` | -1 (red, 450), +1 (red, 400), -1 (blue, 950), +1 (blue, 900), +1 (green, 400) |

One solve moves the score of every team that has this challenge, and of no other.
