package simnet_test

import (
	"io"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/sim"
)

// shaperSpans is one dimension's episode spans on the network's timeline
// for the link main>srv: for the tests of device.Shaper. A property's own
// periods name their fault, so they are not these.
func shaperSpans(n *simnet.Network, what string) []sim.Span {
	var out []sim.Span
	for _, p := range n.Timeline() {
		if p.What == what && p.Target == "main>srv" && p.Fault == "" {
			out = append(out, p.Span)
		}
	}
	return out
}

// echo runs a server on "srv" echoing every connection, and returns a
// round-trip measure: a fresh connection, a write, the read of the echo,
// timed.
func echo(sw *simworld.Sim, w *dst.World) func() time.Duration {
	srv := sw.Machine("srv")
	ln, err := srv.World.Net().Listen("tcp", "srv:9")
	if err != nil {
		panic(err)
	}
	srv.World.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			srv.World.Go(func() {
				defer c.Close()
				io.Copy(c, c)
			})
		}
	})
	return func() time.Duration {
		c, err := w.Net().Dial("tcp", "srv:9")
		if err != nil {
			panic(err)
		}
		defer c.Close()
		t0 := w.Now()
		if _, err := c.Write([]byte("ping")); err != nil {
			panic(err)
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(c, buf); err != nil {
			panic(err)
		}
		return w.Now().Sub(t0)
	}
}

// Verifies: [episode-window] (Shaper), [episode-skip] (Shaper), [episode-heals] (Shaper)
// Fails if: a round trip on a link a Shaper slows does not take the added
// latency once (it takes twice it: the shaping would be both ways), or
// takes it after HealSlow or StopFaults; a datagram crosses a link a
// Shaper made lossy at level 1, or one after HealLoss; a second Slow or
// Lossy on a link shaped in that dimension reports done; a span's times
// are not the shaping's and healing's, or one is left open. (Against
// vacuity: the plain link's round trip is quick and its datagrams all
// arrive, and the Slow and Lossy do report done.)
func TestNetworkShaper(t *testing.T) {
	sw := simworld.New(simworld.Options{Seed: 1, Net: simnet.Options{MinLatency: time.Millisecond, MeanLatency: time.Microsecond}})
	sw.AddMachine("main", simworld.MachineOptions{})
	sw.AddMachine("srv", simworld.MachineOptions{})
	net := sw.SimNet()
	var tSlow, tHealSlow, tLoss, tHealLoss, tSlow2, tStop time.Duration
	var slowWhile, lossWhile []sim.Span
	var slowed, resumed, last time.Duration
	var srvCount int
	res := sw.Run(func(w *dst.World) {
		start := w.Now()
		elapsed := func() time.Duration { return w.Now().Sub(start) }
		rtt := echo(sw, w)

		// A UDP listener on srv counts datagrams; main sends them.
		pk, err := sw.Machine("srv").World.Net().ListenPacket("udp", "srv:9")
		if err != nil {
			t.Errorf("listen udp: %v", err)
			return
		}
		sw.Machine("srv").World.Go(func() {
			buf := make([]byte, 64)
			for {
				if _, _, err := pk.ReadFrom(buf); err != nil {
					return
				}
				srvCount++
			}
		})
		upc, err := w.Net().ListenPacket("udp", "main:0")
		if err != nil {
			t.Errorf("listen udp: %v", err)
			return
		}
		send := func(n int) {
			for range n {
				upc.WriteTo([]byte("x"), udpAddr("srv:9"))
			}
		}

		// Heals on links no episode shapes are no-ops.
		net.HealSlow("srv", "main")
		net.HealLoss("main", "srv")

		// The plain link: quick round trips, every datagram through.
		for range 5 {
			if d := rtt(); d > 20*time.Millisecond {
				t.Errorf("a round trip on the plain link took %v", d)
			}
		}
		send(10)
		w.Sleep(300 * time.Millisecond)
		if srvCount != 10 {
			t.Errorf("the plain link delivered %d of 10 datagrams", srvCount)
		}

		// A slow episode: one way, and healed.
		tSlow = elapsed()
		if !net.Slow("main", "srv", 200*time.Millisecond) {
			t.Errorf("Slow on the plain link reported nothing done")
		}
		if net.Slow("main", "srv", time.Second) {
			t.Errorf("a second Slow on a link an episode slows reported done")
		}
		slowWhile = shaperSpans(net, "slow")
		slowed = rtt()
		if slowed < 200*time.Millisecond {
			t.Errorf("a round trip on a link shaped +200ms took %v", slowed)
		}
		if slowed >= 400*time.Millisecond {
			t.Errorf("a round trip took %v: the shaping went both ways, or compounded", slowed)
		}
		tHealSlow = elapsed()
		net.HealSlow("main", "srv")
		net.HealSlow("main", "srv") // once more: a no-op
		resumed = rtt()
		if resumed > 20*time.Millisecond {
			t.Errorf("after HealSlow a round trip took %v", resumed)
		}

		// A lossy episode: datagrams gone while it runs, through after.
		tLoss = elapsed()
		if !net.Lossy("main", "srv", 1.0) {
			t.Errorf("Lossy on the plain link reported nothing done")
		}
		if net.Lossy("main", "srv", 0.5) {
			t.Errorf("a second Lossy on a link an episode loses on reported done")
		}
		lossWhile = shaperSpans(net, "lossy")
		send(10)
		w.Sleep(300 * time.Millisecond)
		if srvCount != 10 {
			t.Errorf("%d datagrams crossed a link losing all of them", srvCount-10)
		}
		tHealLoss = elapsed()
		net.HealLoss("main", "srv")
		net.HealLoss("main", "srv") // once more: a no-op
		send(10)
		w.Sleep(300 * time.Millisecond)
		if srvCount != 20 {
			t.Errorf("after HealLoss only %d of 20 datagrams arrived", srvCount)
		}

		// StopFaults ends episodes too, and closes their spans.
		tSlow2 = elapsed()
		if !net.Slow("main", "srv", 200*time.Millisecond) || !net.Lossy("main", "srv", 1.0) {
			t.Errorf("Slow or Lossy after the heals reported nothing done")
		}
		w.Sleep(50 * time.Millisecond) // the episodes run, open on the timeline
		tStop = elapsed()
		net.StopFaults()
		last = rtt()
		send(10)
		w.Sleep(300 * time.Millisecond)
		if srvCount != 30 {
			t.Errorf("after StopFaults only %d of 30 datagrams arrived", srvCount)
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if last > 20*time.Millisecond {
		t.Errorf("after StopFaults a round trip took %v", last)
	}
	if len(slowWhile) != 1 || !slowWhile[0].Open {
		t.Errorf("while the first episode shapes the link the timeline shows %v, want one open span", slowWhile)
	}
	if len(lossWhile) != 1 || !lossWhile[0].Open {
		t.Errorf("while the lossy episode shapes the link the timeline shows %v, want one open span", lossWhile)
	}
	sp := shaperSpans(net, "slow")
	if len(sp) != 2 {
		t.Fatalf("the timeline shows %v slow spans, want 2", sp)
	}
	if sp[0] != (sim.Span{From: tSlow, To: tHealSlow}) {
		t.Errorf("the first slow span is %v, want %v to %v (Slow's and HealSlow's times)", sp[0], tSlow, tHealSlow)
	}
	if sp[1] != (sim.Span{From: tSlow2, To: tStop}) {
		t.Errorf("the second slow span is %v, want %v to %v (its Slow's and StopFaults' times)", sp[1], tSlow2, tStop)
	}
	if lp := shaperSpans(net, "lossy"); len(lp) != 2 || lp[0] != (sim.Span{From: tLoss, To: tHealLoss}) || lp[1] != (sim.Span{From: tSlow2, To: tStop}) {
		t.Errorf("the lossy spans are %v, want %v to %v then %v to %v", lp, tLoss, tHealLoss, tSlow2, tStop)
	}
}

// Verifies: [episode-skip] (Shaper)
// Fails if: a link slow by the link.slow property or lossy by the
// link.lossy property takes a Shaper's Slow or Lossy, compounding the
// two. (Against vacuity: TestNetworkShaper's plain link takes both.)
func TestNetworkShaperRefusesProperty(t *testing.T) {
	mix := injector.Exactly(fault.Mix{}, "link.slow", 1, fault.Size(5*time.Millisecond, 5*time.Millisecond))
	mix = injector.Exactly(mix, "link.lossy", 1, fault.Level(0.3, 0.3))
	sw := simworld.New(simworld.Options{Seed: 2, Faults: mix})
	sw.AddMachine("main", simworld.MachineOptions{})
	sw.AddMachine("srv", simworld.MachineOptions{})
	net := sw.SimNet()
	var slowRefused, lossRefused bool
	var episodes int
	res := sw.Run(func(w *dst.World) {
		slowRefused = !net.Slow("main", "srv", time.Second)
		lossRefused = !net.Lossy("main", "srv", 0.5)
		episodes = len(shaperSpans(net, "slow")) + len(shaperSpans(net, "lossy"))
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if !slowRefused {
		t.Errorf("Slow on a link.slow link reported done")
	}
	if !lossRefused {
		t.Errorf("Lossy on a link.lossy link reported done")
	}
	if episodes != 0 {
		t.Errorf("the refused shapes left %d episode spans on the timeline", episodes)
	}
}
