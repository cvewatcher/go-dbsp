# Permissions

> Who can open what, when groups are members of other groups?

## The relations

| Relation | Record | Weight |
|---|---|---|
| `members` | who, group | 1 |
| `grants` | who, resource | 1 |
| `belongs` | who, group | 1, directly or not |
| `access` | who, resource | 1 |

As rules, where `:-` reads "if" and the comma "and":

```
belongs(x, g) :- members(x, g).
belongs(x, g) :- belongs(x, h), members(h, g).
access(x, r)  :- grants(x, r).
access(x, r)  :- belongs(x, g), grants(g, r).
```

The second rule uses `belongs` to define it: this is a loop.

## The circuit

![The circuit](circuit.excalidraw.svg)

In the loop, z⁻¹ is the variable: `belongs`, as the previous iteration left it. Each iteration goes one group further, until none is new. Groups may even contain each other, since a pair that is already known adds nothing.

```go
belongs := dbsp.Loop(c, func(l *dbsp.LoopBody) *dbsp.Stream[Member] {
	belongs := dbsp.NewVariable[Member](l, "belongs")
	through := dbsp.Join(belongs.Stream, members.Stream,
		func(b Member) string { return b.Group },
		func(m Member) string { return m.Who },
		func(b, m Member) Member { return Member{b.Who, m.Group} })
	belongs.Define(dbsp.Plus(members.Stream, through))
	return belongs.Result()
})
inherited := dbsp.Join(belongs, grants.Stream,
	func(b Member) string { return b.Group },
	func(g Grant) string { return g.Who },
	func(b Member, g Grant) Grant { return Grant{b.Who, g.Resource} })
access := dbsp.Distinct(dbsp.Plus(grants.Stream, inherited))
```

## What a change does

Ada is a developer and is on call. Both groups are part of the staff, which opens the wiki.

- **She is not on call any more.** Nothing changes in `access`: she still is a developer. The pair (ada, staff) had two reasons, and loses one.
- **Developers are not staff any more.** Ada and the developers lose the wiki. Nothing had to list what ada could open, nor to look at the other users.
