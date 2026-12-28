package dbsp

// schedule tells which operators of a place have something to read: the others do not
// run, and cost nothing. The place is a loop, or what is outside of loops, where there is
// only iteration 0.
type schedule struct {
	nodes  []*node // in the order of their construction, which is the one of execution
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

// iterate runs the operators that have something to read at iteration i, then lets them
// remember. An operator that is a loop makes others run.
func (c *Circuit) iterate(s *schedule, i int) error {
	t := s.at(i)
	for last := -1; len(t.next) > 0; {
		at := t.next.take()
		if at == last {
			continue
		}
		last = at
		n := s.nodes[at]
		n.touch()
		t.ran = append(t.ran, n)
		c.running = n
		if err := n.run(i); err != nil {
			return err
		}
	}
	for _, n := range t.ran {
		c.running = n
		if err := n.remember(i); err != nil {
			return err
		}
	}
	return nil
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
