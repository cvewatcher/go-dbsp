package dbsp

import (
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/cvewatcher/go-dbsp/internal/tuning"
)

// Workers sets how many goroutines a step may use at once, 1 by default. Results do not
// depend on it.
//
// With several, the functions given to the operators are called from several goroutines
// at once: they must be safe for it, which they are if they only look at their
// arguments. A step whose changes are few still runs alone, as handing them over would
// cost more. A step that spends its budget may visit a few hundred records more by
// operator before it stops. Goroutines end with the step.
func (c *Circuit) Workers(n int) error {
	if c.phase == stepping {
		return c.idle()
	}
	c.workers = max(1, n)
	c.helpers.most = c.workers - 1
	return nil
}

// share does n pieces of work, on this goroutine and on those that are free, or that
// become so before the end. It gives the error of the first piece that has one. If a
// piece panics, so does share, once the others are done.
func (c *Circuit) share(n int, do func(k int) error) error {
	if c.workers <= 1 || n <= 1 {
		for k := range n {
			if err := do(k); err != nil {
				return err
			}
		}
		return nil
	}
	j := &job{do: do, pieces: int64(n), failed: int64(n)}
	c.helpers.open(j, min(n, c.workers)-1)
	func() {
		defer j.others.Wait()
		defer c.helpers.close(j)
		j.work()
	}()
	if j.fault != nil {
		panic(j.fault)
	}
	if j.exits {
		runtime.Goexit()
	}
	return j.err
}

// job is a work in pieces, that goroutines take one by one.
type job struct {
	do     func(k int) error
	pieces int64
	next   atomic.Int64
	others sync.WaitGroup

	lock   sync.Mutex
	failed int64 // the first piece that did
	err    error
	fault  any
	exits  bool
}

func (j *job) work() {
	done := false
	defer func() {
		if done {
			return
		}
		j.next.Store(j.pieces)
		j.lock.Lock()
		defer j.lock.Unlock()
		if r := recover(); r != nil {
			j.fault = r
		} else {
			j.exits = true // as a test that fails does
		}
	}()
	for k := j.next.Add(1) - 1; k < j.pieces; k = j.next.Add(1) - 1 {
		if err := j.do(int(k)); err != nil {
			j.next.Store(j.pieces)
			j.lock.Lock()
			if k < j.failed {
				j.failed, j.err = k, err
			}
			j.lock.Unlock()
		}
	}
	done = true
}

// helpers are the goroutines that a step has besides its own. One that is done with a
// job looks for another, since an operator may start when all are busy.
type helpers struct {
	lock sync.Mutex
	busy int
	most int
	jobs []*job
}

func (h *helpers) open(j *job, wanted int) {
	h.lock.Lock()
	defer h.lock.Unlock()
	h.jobs = append(h.jobs, j)
	for ; wanted > 0 && h.busy < h.most; wanted-- {
		h.busy++
		go h.help()
	}
}

func (h *helpers) close(j *job) {
	h.lock.Lock()
	defer h.lock.Unlock()
	n := slices.Index(h.jobs, j)
	h.jobs = slices.Delete(h.jobs, n, n+1)
}

func (h *helpers) help() {
	defer func() { // even if a function given to an operator ends the goroutine
		h.lock.Lock()
		defer h.lock.Unlock()
		h.busy--
	}()
	for j := h.pick(); j != nil; j = h.pick() {
		func() {
			defer j.others.Done()
			j.work()
		}()
	}
}

// pick gives the last job that has something left to do, or nil.
func (h *helpers) pick() *job {
	h.lock.Lock()
	defer h.lock.Unlock()
	for _, j := range slices.Backward(h.jobs) {
		if j.next.Load() < j.pieces {
			j.others.Add(1) // it is open: nobody waits yet
			return j
		}
	}
	return nil
}

// pieces tells in how many to cut a work on n records, 1 when it is too small. They are more than the
// goroutines, since some take longer than others.
func (c *Circuit) pieces(n int) int {
	if c.workers <= 1 || n < 2*tuning.Worth {
		return 1
	}
	return max(1, min(n/tuning.Worth, 4*c.workers))
}

// together makes operators that do not depend on each other run, or remember what they
// read. Those with the most to read come first.
func (c *Circuit) together(nodes []*node, i int, remember bool) error {
	total, busy := 0, 0
	if c.workers > 1 && len(nodes) > 1 {
		for _, n := range nodes {
			n.weight = n.load(i)
			total += n.weight
			if n.weight > 0 {
				busy++
			}
		}
	}
	if busy < 2 || total < 2*tuning.Worth {
		for _, n := range nodes {
			if err := n.turn(i, remember); err != nil {
				c.failed(n)
				return err
			}
		}
		return nil
	}
	order := slices.Clone(nodes)
	slices.SortStableFunc(order, func(a, b *node) int { return b.weight - a.weight })
	errs := make([]error, len(order))
	err := c.share(len(order), func(k int) error {
		errs[k] = order[k].turn(i, remember)
		return errs[k]
	})
	for k, one := range errs {
		if one != nil {
			c.failed(order[k])
			break
		}
	}
	return err
}

func (n *node) turn(i int, remember bool) error {
	if remember {
		return n.remember(i)
	}
	return n.run(i)
}

// failed keeps the operator that failed, and not the loop that ran it.
func (c *Circuit) failed(n *node) {
	if c.running == nil {
		c.running = n
	}
}

// load is the number of records that the operator reads at an iteration.
func (n *node) load(i int) int {
	if n.asks != nil {
		return n.asks()
	}
	sum := 0
	for _, in := range n.inputs {
		if in.size != nil {
			sum += in.size(i)
		}
	}
	return sum
}
