package devicetest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/sim"
)

// A LifecycleCheck holds a simulated network to what the runner tells it
// (device.Network): partitions and their heal, a host's power loss, a
// process's death. Setup adds the hosts it needs and returns the check,
// which runs in the fault phase of the run, from a workload goroutine of
// the test's host ("test", which never crashes); it fails by panicking
// with a Failure.
type LifecycleCheck struct {
	Name  string
	Setup func(h *dsttest.Harness) func(w *dst.World)
}

// NetLifecycle runs the lifecycle checks against a simulated network, each
// in a run whose network newNet makes, with no faults, for 20 seeds.
// Failures are reported as Net's are.
func NetLifecycle(t testing.TB, newNet func(env sim.Env) device.Network) {
	t.Helper()
	for _, c := range netLifecycleChecks {
		opts := inProcess(dsttest.Options{Network: newNet, Seeds: netSeeds, FirstSeed: 1, FaultPhase: time.Minute, RecoveryPhase: time.Second, KeepGoing: true})
		rep := dsttest.Sweep(t, opts, func(h *dsttest.Harness) {
			fn := c.Setup(h)
			done := false
			h.Go(func(w *dst.World) {
				fn(w)
				done = true
			})
			h.Final("the check finished", func(*dst.World) error {
				if !done {
					return errors.New("it never returned")
				}
				return nil
			})
		})
		for _, r := range rep.Failed {
			t.Errorf("%s (seed %d): %v", c.Name, r.Seed, r.Err)
		}
	}
}

// server is a host "b" listening on b:7 whose connections' input is
// appended to *got (each boot listens anew); greet, if set, is written
// to each connection first.
func server(h *dsttest.Harness, got *[]byte, greet string) *dsttest.Host {
	return h.Host("b", func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "b:7")
		if err != nil {
			panic(err)
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			w.Go(func() {
				if greet != "" {
					c.Write([]byte(greet))
				}
				buf := make([]byte, 256)
				for {
					n, err := c.Read(buf)
					*got = append(*got, buf[:n]...)
					if err != nil {
						return
					}
				}
			})
		}
	})
}

// dialB connects to b, which may not be listening yet: the hosts start
// together, in any order.
func dialB(w *dst.World) net.Conn {
	ctx, cancel := dst.WithTimeout(w, context.Background(), 5*time.Second)
	defer cancel()
	for {
		c, err := w.Net().DialContext(ctx, "tcp", "b:7")
		if err == nil {
			return c
		}
		if !errors.Is(err, syscall.ECONNREFUSED) || ctx.Err() != nil {
			failf("dial b:7: %v", err)
		}
		w.Sleep(time.Millisecond)
	}
}

// readErr is the error a Read gets within d (nil: it read something).
func readErr(w *dst.World, c net.Conn, d time.Duration) error {
	c.SetReadDeadline(w.Now().Add(d))
	_, err := c.Read(make([]byte, 64))
	return err
}

// netLifecycleChecks are the checks of the runner's side of a network.
var netLifecycleChecks = []LifecycleCheck{
	{"lifecycle/partition-holds", partitionHolds},
	{"lifecycle/power-loss-is-silent", powerLossIsSilent},
	{"lifecycle/kill-sends-fin", killSendsFIN},
	{"lifecycle/loopback-is-local", loopbackIsLocal},
	{"lifecycle/unaccepted-at-power-loss-and-kill", unacceptedConns},
	{"lifecycle/nothing-crosses-boots", nothingCrossesBoots},
	{"lifecycle/senders-power-loss-drops-held", sendersPowerLossDropsHeld},
	{"lifecycle/frozen-host-answers-nothing", frozenAnswersNothing},
}

// A host frozen whole (Host.Pause, host.pause: sim.Host's Paused) answers
// nothing: a dial to it neither connects nor is refused while it is
// frozen; a connection to it isn't reset; and once it runs again, what
// was written to it during the freeze is read in order and a dial
// connects.
func frozenAnswersNothing(h *dsttest.Harness) func(w *dst.World) {
	var got []byte
	b := server(h, &got, "")
	return func(w *dst.World) {
		c := dialB(w)
		w.Sleep(100 * time.Millisecond)
		b.Pause()
		c.Write([]byte("held, "))
		c.Write([]byte("in order"))
		ctx, cancel := dst.WithTimeout(w, context.Background(), time.Second)
		c2, err := w.Net().DialContext(ctx, "tcp", "b:7")
		cancel()
		switch {
		case err == nil:
			c2.Close()
			failf("a dial to a frozen host connected: its kernel answers no SYN")
		case errors.Is(err, syscall.ECONNREFUSED):
			failf("a dial to a frozen host was refused: its kernel answers nothing")
		}
		if err := readErr(w, c, 100*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
			failf("a read from a frozen host: %v, want silence", err)
		}
		b.Resume()
		ctx, cancel = dst.WithTimeout(w, context.Background(), 30*time.Second)
		defer cancel()
		c3, err := w.Net().DialContext(ctx, "tcp", "b:7")
		if err != nil {
			failf("a dial to a host that runs again: %v", err)
		}
		c3.Close()
		w.Sleep(time.Second)
		if string(got) != "held, in order" {
			failf("after the freeze the host read %q, want %q", got, "held, in order")
		}
	}
}

// A partition holds what is written across it, and Heal delivers it, in
// order.
func partitionHolds(h *dsttest.Harness) func(w *dst.World) {
	var got []byte
	server(h, &got, "")
	return func(w *dst.World) {
		c := dialB(w)
		h.Partition([]string{"test"}, []string{"b"})
		c.Write([]byte("held, "))
		c.Write([]byte("in order"))
		w.Sleep(time.Second)
		if len(got) > 0 {
			failf("%q crossed a partition", got)
		}
		h.Heal()
		w.Sleep(3 * time.Second) // a network may deliver at the sender's next retransmission
		if string(got) != "held, in order" {
			failf("after Heal the peer read %q, want %q", got, "held, in order")
		}
	}
}

// A powered-off host is silent: its peer's read times out (no EOF, no
// reset) until the host is back, when its next write draws a reset.
func powerLossIsSilent(h *dsttest.Harness) func(w *dst.World) {
	var got []byte
	b := server(h, &got, "")
	return func(w *dst.World) {
		c := dialB(w)
		w.Sleep(100 * time.Millisecond)
		b.PowerOff()
		if err := readErr(w, c, time.Second); !errors.Is(err, os.ErrDeadlineExceeded) {
			failf("a read from a powered-off host: %v, want silence until the deadline", err)
		}
		b.PowerOn()
		w.Sleep(100 * time.Millisecond)
		c.Write([]byte("are you there?"))
		if err := readErr(w, c, 5*time.Second); !errors.Is(err, syscall.ECONNRESET) {
			failf("a write to a host that lost power and came back: then %v, want a reset", err)
		}
	}
}

// A server bound to a loopback address is its own host's: that host's
// dials reach it, another's are refused, as for a port nobody listens on;
// and its datagram sockets get no other host's datagrams.
func loopbackIsLocal(h *dsttest.Harness) func(w *dst.World) {
	addrs := []string{"localhost:7", "127.0.0.1:8", "[::1]:9"}
	var (
		done, datagrams bool
		why             string
		got             []string // what b's loopback socket received
	)
	h.Host("b", func(w *dst.World) {
		for _, addr := range addrs {
			ln, err := w.Net().Listen("tcp", addr)
			if err != nil {
				why, done = fmt.Sprintf("listen on %s: %v", addr, err), true
				return
			}
			w.Go(func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					c.Close()
				}
			})
			c, err := w.Net().Dial("tcp", addr)
			if err != nil {
				why, done = fmt.Sprintf("its own host's dial of %s: %v", addr, err), true
				return
			}
			c.Close()
		}
		pc, err := w.Net().ListenPacket("udp", "127.0.0.1:10")
		if errors.Is(err, errors.ErrUnsupported) {
			done = true
			return
		}
		if err != nil {
			why, done = fmt.Sprintf("listen on udp 127.0.0.1:10: %v", err), true
			return
		}
		own, err := w.Net().Dial("udp", "127.0.0.1:10")
		if err != nil {
			why, done = fmt.Sprintf("its own host's dial of udp 127.0.0.1:10: %v", err), true
			return
		}
		own.Write([]byte("own"))
		datagrams, done = true, true
		buf := make([]byte, 16)
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			got = append(got, string(buf[:n]))
		}
	})
	return func(w *dst.World) {
		for !done {
			w.Sleep(time.Millisecond)
		}
		if why != "" {
			failf("a server bound to loopback: %s", why)
		}
		for _, port := range []string{"7", "8", "9"} {
			ctx, cancel := dst.WithTimeout(w, context.Background(), 5*time.Second)
			c, err := w.Net().DialContext(ctx, "tcp", "b:"+port)
			cancel()
			if err == nil {
				c.Close()
			}
			if !errors.Is(err, syscall.ECONNREFUSED) {
				failf("another host's dial of port %s, bound to loopback: %v, want connection refused", port, err)
			}
		}
		if !datagrams {
			return
		}
		c, err := w.Net().Dial("udp", "b:10")
		if err != nil {
			failf("dial udp b:10: %v", err)
		}
		defer c.Close()
		c.Write([]byte("remote"))
		w.Sleep(time.Second)
		if !slices.Equal(got, []string{"own"}) {
			failf("a datagram socket bound to loopback received %q, want its own host's %q only", got, "own")
		}
	}
}

// A connection still waiting to be accepted is a connection: a power
// loss says nothing to its peer, and a kill (the kernel lives on, and
// closes the listener) resets it.
func unacceptedConns(h *dsttest.Harness) func(w *dst.World) {
	b := h.Host("b", func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "b:7")
		if err != nil {
			panic(err)
		}
		defer ln.Close()
		w.Sleep(time.Hour) // busy: it never accepts
	})
	return func(w *dst.World) {
		c := dialB(w)
		w.Sleep(100 * time.Millisecond)
		b.PowerOff()
		if err := readErr(w, c, time.Second); !errors.Is(err, os.ErrDeadlineExceeded) {
			failf("a read of a connection not yet accepted, its host powered off: %v, want silence until the deadline", err)
		}
		c.Close()
		b.PowerOn()
		c = dialB(w)
		w.Sleep(100 * time.Millisecond)
		b.Kill()
		if err := readErr(w, c, time.Second); !errors.Is(err, syscall.ECONNRESET) {
			failf("a read of a connection not yet accepted, its process killed: %v, want a reset", err)
		}
	}
}

// A killed process's peer reads what it wrote, then EOF, at once, and a
// dial to its port is refused.
func killSendsFIN(h *dsttest.Harness) func(w *dst.World) {
	var got []byte
	b := server(h, &got, "bye")
	return func(w *dst.World) {
		c := dialB(w)
		w.Sleep(100 * time.Millisecond)
		b.Kill()
		c.SetReadDeadline(w.Now().Add(time.Second))
		all, err := io.ReadAll(c)
		if err != nil || string(all) != "bye" {
			failf("after the peer's kill: read %q, %v; want %q, then EOF", all, err, "bye")
		}
		ctx, cancel := dst.WithTimeout(w, context.Background(), time.Second)
		defer cancel()
		if _, err := w.Net().DialContext(ctx, "tcp", "b:7"); !errors.Is(err, syscall.ECONNREFUSED) {
			failf("a dial to a killed process's port: %v, want connection refused", err)
		}
	}
}

// What a partition held for a host's boot never reaches its next boot:
// the connection is reset instead.
func nothingCrossesBoots(h *dsttest.Harness) func(w *dst.World) {
	var got []byte
	b := server(h, &got, "")
	return func(w *dst.World) {
		c := dialB(w)
		h.Partition([]string{"test"}, []string{"b"})
		c.Write([]byte("for the old boot"))
		w.Sleep(100 * time.Millisecond)
		b.PowerOff()
		b.PowerOn()
		w.Sleep(100 * time.Millisecond)
		h.Heal()
		w.Sleep(time.Second)
		if len(got) > 0 {
			failf("%q, written to a boot that lost power, reached the next", got)
		}
		// The reset is reported once, to whichever comes first: the
		// Write, if a retransmission already drew it, or the Read.
		_, werr := c.Write([]byte("again"))
		if rerr := readErr(w, c, 5*time.Second); !errors.Is(werr, syscall.ECONNRESET) && !errors.Is(rerr, syscall.ECONNRESET) {
			failf("a connection to a boot that lost power: a write then %v, a read %v; want a reset from one", werr, rerr)
		}
	}
}

// What a partition held of a host's writes dies with the host's power.
func sendersPowerLossDropsHeld(h *dsttest.Harness) func(w *dst.World) {
	var got []byte
	server(h, &got, "")
	wrote := false
	cut := false
	a := h.Host("a", func(w *dst.World) {
		c := dialB(w)
		for !cut {
			w.Sleep(time.Millisecond)
		}
		c.Write([]byte("held"))
		wrote = true
		w.Sleep(time.Hour)
	})
	return func(w *dst.World) {
		w.Sleep(100 * time.Millisecond)
		h.Partition([]string{"a"}, []string{"b"})
		cut = true
		for !wrote {
			w.Sleep(time.Millisecond)
		}
		a.PowerOff()
		h.Heal()
		w.Sleep(time.Second)
		if len(got) > 0 {
			failf("%q, held by a partition, arrived after its sender lost power", got)
		}
	}
}
