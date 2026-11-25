// Package simnet is a simulated packet network between numbered nodes. It
// delivers opaque payloads with seeded latency, loss, duplication and
// reordering, and it can partition nodes, symmetrically or in one direction
// only.
//
// Payloads are copied when sent, so nodes can never share memory through the
// network. Sharing memory is a classic way for a simulation to lie about a
// distributed system.
//
// The network has no connections, ordering or retransmission. It behaves
// like UDP between processes. A component that needs ordered delivery must
// build it, as real protocols do on top of a real network.
//
// Children: Net
// Depends on: sim (Loop, Rand), platform
package simnet

import (
	"slices"
	"time"

	"github.com/prince776/go-dst-kit/platform"
	"github.com/prince776/go-dst-kit/sim"
)

// Options configure the network's faults. A harness usually picks different
// values per seed (swarm testing).
type Options struct {
	MinLatency  time.Duration // every packet takes at least this long
	MeanLatency time.Duration // mean latency, with an exponential tail above MinLatency
	LossProb    float64       // chance a packet is dropped
	DupProb     float64       // chance a packet is delivered twice
}

// DeliverFunc receives a packet. The network calls it from a loop event.
type DeliverFunc func(from, to uint64, p []byte)

// Net is a simulated network between nodes 1..N. It is not safe for
// concurrent use.
//
// Verified:
//   - [delivers-a-copy] A delivered payload equals what was sent, and
//     changing the sender's buffer after Send doesn't change it.
//   - [latency-bounds] A packet is delivered no sooner than MinLatency
//     after it was sent.
//   - [partition-drops] While from->to is blocked, no packet from->to is
//     delivered, including ones already in flight when the partition began.
//     Packets in the other direction are unaffected by an asymmetric
//     partition.
//   - [heal-restores] After Heal, packets are subject only to loss and
//     duplication again.
//   - [no-faults-no-loss] With LossProb and DupProb zero and no partition,
//     every packet is delivered exactly once.
type Net struct {
	loop    *sim.Loop
	rng     *sim.Rand
	Opts    Options
	n       int
	blocked [][]bool // blocked[from][to]
	deliver DeliverFunc

	// Counters, for coverage and reports.
	Sent, Delivered, Dropped, Duplicated uint64
}

// New returns a network between nodes 1..n that delivers through deliver.
func New(loop *sim.Loop, rng *sim.Rand, n int, opts Options, deliver DeliverFunc) *Net {
	b := make([][]bool, n+1)
	for i := range b {
		b[i] = make([]bool, n+1)
	}
	return &Net{loop: loop, rng: rng, Opts: opts, n: n, blocked: b, deliver: deliver}
}

// Send schedules delivery of a copy of p from one node to another, subject
// to the network's faults. It panics if either node is out of range.
func (nw *Net) Send(from, to uint64, p []byte) {
	nw.Sent++
	if nw.blocked[from][to] || nw.rng.Chance(nw.Opts.LossProb) {
		nw.Dropped++
		return
	}
	copies := 1
	if nw.rng.Chance(nw.Opts.DupProb) {
		copies = 2
		nw.Duplicated++
	}
	for range copies {
		c := slices.Clone(p)
		d := nw.rng.Exp(nw.Opts.MinLatency, nw.Opts.MeanLatency)
		nw.loop.After(d, func() {
			if nw.blocked[from][to] {
				nw.Dropped++
				return
			}
			nw.Delivered++
			nw.deliver(from, to, c)
		})
	}
}

// Endpoint returns node from's view of the network, as a platform.Transport.
func (nw *Net) Endpoint(from uint64) platform.Transport { return endpoint{nw, from} }

type endpoint struct {
	nw   *Net
	from uint64
}

func (e endpoint) Send(to uint64, p []byte) { e.nw.Send(e.from, to, p) }

// Partition blocks traffic between the nodes in side and all other nodes.
// If symmetric is false, only traffic leaving side is blocked (as with a
// dead transmit queue). Partitions add up until Heal.
func (nw *Net) Partition(side []uint64, symmetric bool) {
	in := make([]bool, nw.n+1)
	for _, id := range side {
		in[id] = true
	}
	for i := 1; i <= nw.n; i++ {
		for j := 1; j <= nw.n; j++ {
			if in[i] != in[j] && (in[i] || symmetric) {
				nw.blocked[i][j] = true
			}
		}
	}
}

// Block blocks the single direction from->to.
func (nw *Net) Block(from, to uint64) { nw.blocked[from][to] = true }

// Heal removes every partition.
func (nw *Net) Heal() {
	for i := range nw.blocked {
		clear(nw.blocked[i])
	}
}

// Partitioned reports whether any direction is blocked.
func (nw *Net) Partitioned() bool {
	for i := range nw.blocked {
		if slices.Contains(nw.blocked[i], true) {
			return true
		}
	}
	return false
}
