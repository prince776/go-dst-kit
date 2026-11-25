package clustersim

import (
	"fmt"
	"math"
	"time"

	"github.com/prince776/go-dst-kit/check"
	"github.com/prince776/go-dst-kit/examples/raftkv"
	"github.com/prince776/go-dst-kit/sim"
)

// workload runs closed-loop clients. Each client has at most one operation
// outstanding, sends it to a random node, and gives up after ClientTimeout.
// A timed-out operation has an unknown outcome: it may still commit later,
// and the linearizability check allows for that.
type workload struct {
	s       *Sim
	rng     *sim.Rand
	clients []*client
	hist    check.History[check.KVInput, check.KVOutput]
	stats   OpStats

	stopAt     time.Duration // no new operations after this (liveness drain)
	liveness   bool
	livenessOK int
}

// OpStats counts client operations by outcome.
type OpStats struct {
	Total, OK, Failed, Unknown int
}

func (o OpStats) String() string {
	return fmt.Sprintf("ops=%d ok=%d failed=%d unknown=%d", o.Total, o.OK, o.Failed, o.Unknown)
}

type client struct {
	id       uint64
	seq      uint64
	op       int // history id of the outstanding operation, -1 if none
	read     bool
	liveness bool
}

func newWorkload(s *Sim, rng *sim.Rand) *workload {
	w := &workload{s: s, rng: rng, stopAt: math.MaxInt64}
	for i := range s.opts.Clients {
		w.clients = append(w.clients, &client{id: uint64(i + 1), op: -1})
	}
	return w
}

func (w *workload) start() {
	for _, c := range w.clients {
		w.s.loop.After(w.rng.Duration(0, w.s.opts.ClientThink), func() { w.issue(c) })
	}
}

func (w *workload) enterLiveness(stopAt time.Duration) {
	w.liveness = true
	w.stopAt = stopAt
}

func (w *workload) issue(c *client) {
	s := w.s
	if s.failure != nil || s.loop.Now() >= w.stopAt {
		return
	}
	c.seq++
	key := fmt.Sprintf("k%d", w.rng.Intn(s.opts.Keys))
	req := raftkv.Request{Client: c.id, Seq: c.seq, Key: key}
	in := check.KVInput{Key: key}
	if w.rng.Chance(s.opts.ReadRatio) {
		req.Op, in.Op = raftkv.OpGet, check.KVGet
	} else {
		// Unique values make stale reads detectable.
		req.Op, in.Op = raftkv.OpPut, check.KVPut
		req.Value = fmt.Sprintf("c%d.%d", c.id, c.seq)
		in.Value = req.Value
	}
	id := w.hist.Invoke(int(c.id-1), in, s.loop.Now())
	c.op, c.read, c.liveness = id, in.Op == check.KVGet, w.liveness
	w.stats.Total++

	target := s.nodes[1+w.rng.Intn(s.opts.Nodes)]
	s.loop.Trace("client.req", c.id, c.seq, target.id)
	// Client <-> node links are reliable but slow. A request to a crashed
	// node gets no answer.
	s.loop.After(w.rng.Duration(100*time.Microsecond, 2*time.Millisecond), func() {
		if target.node == nil || s.failure != nil {
			return
		}
		s.guard(target, func() error { return target.node.Submit(req) })
		s.observe(target)
	})
	s.loop.After(s.opts.ClientTimeout, func() {
		if c.op == id && w.hist.Abandon(id) {
			w.stats.Unknown++
			s.cover("client.timeout")
			w.next(c)
		}
	})
}

// reply is called by a node, synchronously from inside its event handling.
// The client sees it after some latency.
func (w *workload) reply(node uint64, r raftkv.Response) {
	s := w.s
	s.loop.Trace("reply", node, r.Client, r.Seq)
	s.loop.After(w.rng.Duration(100*time.Microsecond, 2*time.Millisecond), func() {
		c := w.clients[r.Client-1]
		if c.op < 0 || c.seq != r.Seq {
			return // a late reply for an operation already given up on
		}
		id := c.op
		if r.Err != "" {
			if !w.hist.Fail(id) {
				return
			}
			w.stats.Failed++
		} else {
			if !w.hist.Return(id, check.KVOutput{Value: r.Value, Found: r.Found}, s.loop.Now()) {
				return
			}
			w.stats.OK++
			s.cover("client.ok")
			if c.read {
				s.cover("client.read_ok")
			}
			if c.liveness {
				w.livenessOK++
			}
		}
		w.next(c)
	})
}

func (w *workload) next(c *client) {
	c.op = -1
	w.s.loop.After(w.rng.Duration(0, w.s.opts.ClientThink), func() { w.issue(c) })
}
