package dstkit_test

import (
	"fmt"
	"time"

	"github.com/prince776/go-dst-kit"
	"github.com/prince776/go-dst-kit/platform"
	"github.com/prince776/go-dst-kit/sim"
	"github.com/prince776/go-dst-kit/simnet"
)

// counter is a tiny component written the simulatable way: no goroutines,
// no clock; it acts only through a platform.Transport.
type counter struct {
	id   uint64
	net  platform.Transport
	seen map[string]bool
	n    int
}

// Receive counts each distinct message once and acknowledges it.
func (c *counter) Receive(from uint64, p []byte) {
	if string(p) == "ack" {
		return
	}
	if !c.seen[string(p)] {
		c.seen[string(p)] = true
		c.n++
	}
	c.net.Send(from, []byte("ack"))
}

// run is a harness: build a world from the seed, run it, check it.
func run(seed uint64) dstkit.Outcome {
	r := sim.NewRand(seed)
	loop := sim.NewLoop()
	nodes := map[uint64]*counter{}
	net := simnet.New(loop, r.Fork(), 2, simnet.Options{
		MinLatency: time.Millisecond, MeanLatency: 20 * time.Millisecond,
		LossProb: 0.1, DupProb: 0.2, // a lossy, duplicating network
	}, func(from, to uint64, p []byte) {
		loop.TraceBytes("deliver", p)
		nodes[to].Receive(from, p)
	})
	for id := uint64(1); id <= 2; id++ {
		nodes[id] = &counter{id: id, net: net.Endpoint(id), seen: map[string]bool{}}
	}
	for i := range 100 {
		loop.At(time.Duration(i)*time.Millisecond, func() { net.Send(1, 2, fmt.Appendf(nil, "m%d", i)) })
	}
	loop.RunUntil(time.Minute, nil)

	out := dstkit.Outcome{Seed: seed, Fingerprint: loop.Fingerprint(), Checkpoints: loop.Checkpoints(),
		Steps: loop.Steps(), SimTime: loop.Now()}
	// The oracle: duplicates must never be counted twice.
	if got := nodes[2].n; got > 100 || got != len(nodes[2].seen) {
		out.Err = fmt.Errorf("counted %d distinct messages out of 100", got)
	}
	if net.Duplicated > 0 {
		out.Coverage.Hit("duplicate delivered")
	}
	return out
}

func ExampleSweep() {
	rep := dstkit.Sweep(run, dstkit.SweepOptions{Start: 1, Count: 200, CheckDeterminism: true})
	fmt.Println("seeds:", rep.Runs, "failed:", len(rep.Failed), "nondeterministic:", len(rep.Nondeterministic))
	fmt.Println("duplicates exercised:", rep.Coverage.Count("duplicate delivered") > 0)
	// Output:
	// seeds: 200 failed: 0 nondeterministic: 0
	// duplicates exercised: true
}
