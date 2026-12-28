# Failed logins

> Which addresses failed to log in at least 5 times in the last 3 minutes?

## The relations

| Relation | Record | Weight |
|---|---|---|
| `failures` | address | how many times it failed |
| `suspects` | address | 1 when it failed too often |

A step is a minute here. The step gives the failures of this minute only, and the past ones have to leave by themselves.

## The circuit

![The circuit](circuit.excalidraw.svg)

`Delay` gives what a stream had at the previous step, thus three of them give what failed three minutes ago. The window is what enters it, minus what leaves it:

```go
old := failures.Stream
for range window {
	old = dbsp.Delay(old)
}
recent := dbsp.Plus(failures.Stream, dbsp.Negate(old))
```

The rest counts by address, as in [`wordcount`](../wordcount), then keeps those that reach 5.

## What time does

| Minute | `failures` of 192.0.2.7 | Enters or leaves the window | In the window | `suspects` |
|---|---|---|---|---|
| 0 | 3 | +3 | 3 | |
| 1 | 4 | +4 | 7 | +1 |
| 2 | | | 7 | |
| 3 | | -3 | 4 | -1 |

At minute 3, nothing failed and the result still changes. The circuit has to be stepped each minute, even without any change to give.

`Delay` counts steps, not minutes: it is up to you to call them on time. It is also why the way you group changes into steps matters here, when it does not in the other examples.
