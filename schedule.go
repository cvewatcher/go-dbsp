package dbsp

import "slices"

// schedule tells which operators of a place have something to read: the others do not
// run, and cost nothing. The place is a loop, or what is outside of loops, where there is
// only iteration 0.
type schedule struct {
	nodes  []*node // in the order of their depth, once built, which is the one of execution
	turns  map[int]*turn
	coming queue   // the iterations of turns
	spares []*turn // empty, for the next iterations
}

// turn is what an iteration has to do.
type turn struct {
	next  queue   // places of the operators to run, some of them several times
	ran   []*node // those that did
	gives []*node // those whose stream has changes
}

func (s *schedule) at(i int) *turn {
	t := s.turns[i]
	if t == nil {
		if last := len(s.spares) - 1; last >= 0 {
			t, s.spares = s.spares[last], s.spares[:last]
		} else {
			t = &turn{}
		}
		if s.turns == nil {
			s.turns = map[int]*turn{}
		}
		s.turns[i] = t
		s.coming.add(i)
	}
	return t
}

func (s *schedule) end(i int) {
	t := s.turns[i]
	delete(s.turns, i)
	t.next, t.ran, t.gives = t.next[:0], t.ran[:0], t.gives[:0]
	s.spares = append(s.spares, t)
}

func (s *schedule) clear() {
	for i := range s.turns {
		s.end(i)
	}
	s.coming = s.coming[:0]
}

// wake makes the operator run at iteration i.
func (n *node) wake(i int) {
	n.place.at(i).next.add(n.at)
	if n.loop != nil && i == 0 { // its first iteration comes from outside
		n.loop.node.touch() // a step may stop before the loop runs
		n.loop.node.wake(0)
	}
}

// gives is for an operator whose stream starts to have changes at iteration i.
func (n *node) gives(i int) {
	n.touch()
	t := n.place.at(i)
	t.gives = append(t.gives, n)
	for _, r := range n.readers {
		r.wake(i)
	}
}

// touch lists the operators to commit or undo at the end of the step.
func (n *node) touch() {
	if !n.touched {
		n.touched = true
		n.circuit.touched = append(n.circuit.touched, n)
	}
}

// tells is for an operator that has run: its readers now know of its changes.
func (n *node) tells() error {
	if n.after != nil {
		n.after()
	}
	for _, i := range n.again {
		n.wake(i)
	}
	n.again = n.again[:0]
	for _, s := range n.outputs() {
		for _, i := range s.fresh {
			s.gives(i)
		}
		s.fresh = s.fresh[:0]
		if s.seen > 0 {
			if err := s.tell(); err != nil {
				return err
			}
		}
	}
	return nil
}

// outputs gives the operators whose streams this one feeds: itself only, in most cases.
func (n *node) outputs() []*node {
	if n.streams == nil {
		n.streams = []*node{n}
	}
	return n.streams
}

// sort puts the operators in the order of their depth, once all are there.
func (s *schedule) sort() {
	slices.SortStableFunc(s.nodes, func(a, b *node) int { return a.depth - b.depth })
	for at, n := range s.nodes {
		n.at = at
	}
}

// iterate runs the operators that have something to read at iteration i, then lets them
// remember. Those of the same depth do not read each other.
func (c *Circuit) iterate(s *schedule, i int) error {
	t := s.at(i)
	for len(t.next) > 0 {
		from := len(t.ran)
		for depth := s.nodes[t.next[0]].depth; len(t.next) > 0; {
			n := s.nodes[t.next[0]]
			if last := len(t.ran) - 1; last >= from && t.ran[last] == n {
				t.next.take() // several woke it
				continue
			}
			if n.depth != depth || len(t.ran) > from && (n.inner != nil || t.ran[from].inner != nil) {
				break // a loop makes others run, thus runs alone
			}
			t.next.take()
			n.touch()
			t.ran = append(t.ran, n)
		}
		now := t.ran[from:]
		c.wave = now
		if err := c.together(now, i, false); err != nil {
			return err
		}
		for _, n := range now {
			if err := n.tells(); err != nil {
				c.failed(n)
				return err
			}
		}
	}
	return c.together(t.ran, i, true)
}

// queue is a heap, that gives the least number first. The one of the standard library would
// allocate each number.
type queue []int

func (q *queue) add(x int) {
	h := append(*q, x)
	i := len(h) - 1
	for up := (i - 1) / 2; i > 0 && x < h[up]; up = (i - 1) / 2 {
		h[i] = h[up]
		i = up
	}
	h[i] = x
	*q = h
}

func (q *queue) take() int {
	h := *q
	least, x := h[0], h[len(h)-1]
	h = h[:len(h)-1]
	*q = h
	for i := 0; ; {
		down := 2*i + 1
		if down+1 < len(h) && h[down+1] < h[down] {
			down++
		}
		if down >= len(h) || x <= h[down] {
			if i < len(h) {
				h[i] = x
			}
			return least
		}
		h[i] = h[down]
		i = down
	}
}
