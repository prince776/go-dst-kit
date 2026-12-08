package simnet_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [power-loss-drops-held]
// Fails if: bytes a partition held from a host reach its peer after the
// host lost power and the partition healed (they lived only in the lost
// kernel's send queue); or (the negative) bytes written on an uncut link
// just before the loss, already on the wire, don't arrive.
func TestPowerLossDropsHeld(t *testing.T) {
	run := func(cut bool) string {
		sim := simworld.New(simworld.Options{Seed: 1})
		srv, cli := sim.Machine("srv"), sim.Machine("cli")
		var got []byte
		srv.Start = func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			c, _ := ln.Accept()
			b := make([]byte, 64)
			n, _ := c.Read(b)
			got = append(got, b[:n]...)
		}
		wrote := false
		cli.Start = func(w *dst.World) {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				return
			}
			for !wrote {
				w.Sleep(time.Millisecond)
				if sim.SimNet().Partitioned() == cut {
					c.Write([]byte("sent-before-power-loss"))
					wrote = true
				}
			}
			w.Sleep(time.Hour)
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			cli.Boot()
			w.Sleep(50 * time.Millisecond)
			if cut {
				sim.SimNet().Partition([]string{"cli"}, []string{"srv"})
				w.Sleep(50 * time.Millisecond)
			} else {
				for !wrote {
					w.Sleep(time.Microsecond)
				}
			}
			cli.Crash() // its kernel's send queue is gone
			w.Sleep(time.Second)
			sim.SimNet().Heal()
			w.Sleep(time.Second)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return string(got)
	}
	if got := run(true); got != "" {
		t.Errorf("bytes a partition held from a host that then lost power arrived: %q", got)
	}
	if got := run(false); got != "sent-before-power-loss" {
		t.Errorf("bytes on the wire before the power loss: got %q, want them delivered", got)
	}
}

// Verifies: [close-unread-resets]
// Fails if: a server that closes (or is killed) with the client's request
// arrived and unread lets the client read EOF, on any seed (Linux sends a
// reset, which the client sees after the response, or instead of it);
// or (the negative) a server that read the request and closes doesn't
// deliver its response and then EOF.
func TestCloseUnreadResets(t *testing.T) {
	run := func(seed uint64, how string) ([]byte, error) {
		sim := simworld.New(simworld.Options{Seed: seed})
		srv := sim.Machine("srv")
		srv.Start = func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			c, _ := ln.Accept()
			w.Sleep(100 * time.Millisecond) // the request has arrived
			if how == "read" {
				c.Read(make([]byte, 100))
			}
			c.Write([]byte("response"))
			if how == "kill" {
				w.Sleep(time.Hour) // killed with the request unread
			}
			c.Close()
		}
		var got []byte
		var err error
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			c, _ := w.Net().Dial("tcp", "srv:7")
			c.Write([]byte("request"))
			w.Sleep(150 * time.Millisecond)
			if how == "kill" {
				srv.Kill()
			}
			w.Sleep(150 * time.Millisecond)
			got, err = io.ReadAll(c)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return got, err
	}
	for seed := uint64(1); seed <= 20; seed++ {
		for _, how := range []string{"close", "kill"} {
			got, err := run(seed, how)
			if !errors.Is(err, syscall.ECONNRESET) || len(got) > 0 && string(got) != "response" {
				t.Fatalf("seed %d, %s with the request unread: client read %q, %v; want a reset", seed, how, got, err)
			}
		}
		if got, err := run(seed, "read"); err != nil || string(got) != "response" {
			t.Fatalf("seed %d, close after reading: client read %q, %v; want the response, then EOF", seed, got, err)
		}
	}
}

// Verifies: [dial-arrives-once]
// Fails if: one Dial makes more than one server-side connection when a
// Heal comes while its SYN is in flight (50 seeds), or when a partition
// dropped only its reply; or (the negatives) a dial whose SYN or reply a
// partition dropped doesn't connect at Heal.
func TestDialArrivesOnce(t *testing.T) {
	run := func(seed uint64, block [2]string, wait time.Duration) (accepted int, dialErr error) {
		sim := simworld.New(simworld.Options{Seed: seed})
		srv := sim.Machine("srv")
		sim.Machine("x")
		sim.Machine("y")
		dialErr = errors.New("the dial never returned")
		res := sim.Run(func(w *dst.World) {
			ln, _ := srv.World.Net().Listen("tcp", "srv:7")
			srv.World.Go(func() {
				for {
					if _, err := ln.Accept(); err != nil {
						return
					}
					accepted++
				}
			})
			sim.SimNet().Block(block[0], block[1])
			w.Go(func() { _, dialErr = w.Net().Dial("tcp", "srv:7") })
			w.Sleep(wait)
			sim.SimNet().Heal()
			w.Sleep(time.Second)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return accepted, dialErr
	}
	for seed := uint64(1); seed <= 50; seed++ {
		if n, err := run(seed, [2]string{"x", "y"}, 10*time.Microsecond); n != 1 || err != nil {
			t.Fatalf("seed %d: a Heal while the SYN was in flight: %d accepted, dial %v; want 1, connected", seed, n, err)
		}
	}
	if n, err := run(1, [2]string{"srv", "main"}, 100*time.Millisecond); n != 1 || err != nil {
		t.Fatalf("the reply dropped, then Heal: %d accepted, dial %v; want 1, connected", n, err)
	}
	if n, err := run(1, [2]string{"main", "srv"}, 100*time.Millisecond); n != 1 || err != nil {
		t.Fatalf("the SYN dropped, then Heal: %d accepted, dial %v; want 1, connected", n, err)
	}
}

// Verifies: [dial-dies-with-boot]
// Fails if: a dial held by a partition connects after its host lost power
// and rebooted (the listener would accept a connection nobody holds); or
// (the negative) the same dial connects when its host stays up.
func TestDialDiesWithBoot(t *testing.T) {
	run := func(crash bool) int {
		sim := simworld.New(simworld.Options{Seed: 3})
		srv, cli := sim.Machine("srv"), sim.Machine("cli")
		accepted := 0
		srv.Start = func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			for {
				if _, err := ln.Accept(); err != nil {
					return
				}
				accepted++
			}
		}
		cli.Start = func(w *dst.World) { w.Net().Dial("tcp", "srv:7") }
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			sim.Net.Block("cli", "srv")
			cli.Boot()
			w.Sleep(10 * time.Millisecond)
			if crash {
				cli.Crash()
				cli.Start = func(w *dst.World) { w.Sleep(time.Hour) } // the new boot never dials
				cli.Restart()
				w.Sleep(10 * time.Millisecond)
			}
			sim.Net.Heal()
			w.Sleep(2 * time.Second)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return accepted
	}
	if n := run(true); n != 0 {
		t.Errorf("a dial of a boot that lost power: %d accepted after the reboot and Heal, want 0", n)
	}
	if n := run(false); n != 1 {
		t.Errorf("a living host's held dial: %d accepted at Heal, want 1", n)
	}
}

// Verifies: [syn-retransmits]
// Fails if: a dial to a host that is off and back within 100ms doesn't
// connect within its 30s deadline (and within a few seconds); one to a
// host that comes back without a listener isn't refused; or one to a
// host that stays off, or behind a partition that stays, doesn't fail
// with ETIMEDOUT at 132.544s (Linux's SYN schedule: four timeouts of 1s,
// then 2s to 64s, each late by the timer wheel); or one into a
// partition healed at 20s connects before its SYN's next retransmission
// (34.752s) or later than it.
func TestSYNRetransmits(t *testing.T) {
	run := func(back, listen bool, how ...string) (err error, took time.Duration) {
		sim := simworld.New(simworld.Options{Seed: 1})
		srv := sim.Machine("srv")
		srv.Start = func(w *dst.World) {
			if !listen {
				return
			}
			ln, _ := w.Net().Listen("tcp", "srv:7")
			for {
				if _, err := ln.Accept(); err != nil {
					return
				}
			}
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			switch {
			case len(how) > 0:
				sim.Net.Block("main", "srv")
				if how[0] == "healed" {
					w.Go(func() {
						w.Sleep(20 * time.Second)
						sim.Net.Heal()
					})
				}
			default:
				srv.Crash()
			}
			if back {
				w.Go(func() {
					w.Sleep(100 * time.Millisecond)
					srv.Restart()
				})
			}
			start := w.Now()
			ctx, cancel := dst.WithTimeout(w, context.Background(), 200*time.Second)
			defer cancel()
			_, err = w.Net().DialContext(ctx, "tcp", "srv:7")
			took = w.Since(start)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return err, took
	}
	if err, took := run(true, true); err != nil || took > 2*time.Second {
		t.Errorf("a host back within 100ms: dial %v after %v; want connected after the first retransmission (1s)", err, took)
	}
	if err, _ := run(true, false); !errors.Is(err, syscall.ECONNREFUSED) {
		t.Errorf("a host back without a listener: dial %v; want refused", err)
	} else if oe := (*net.OpError)(nil); !errors.As(err, &oe) || oe.Addr == nil || oe.Addr.String() != "srv:7" {
		t.Errorf("a refused dial's OpError doesn't name the address: %#v", oe)
	}
	const giveUp = 132544 * time.Millisecond
	if err, took := run(false, true); !errors.Is(err, syscall.ETIMEDOUT) || (took-giveUp).Abs() > 100*time.Millisecond {
		t.Errorf("a host that stays off: dial %v after %v; want ETIMEDOUT at %v", err, took, giveUp)
	}
	if err, took := run(false, true, "cut"); !errors.Is(err, syscall.ETIMEDOUT) || (took-giveUp).Abs() > 100*time.Millisecond {
		t.Errorf("a partition that stays: dial %v after %v; want ETIMEDOUT at %v", err, took, giveUp)
	}
	if err, took := run(false, true, "healed"); err != nil || (took-34752*time.Millisecond).Abs() > 100*time.Millisecond {
		t.Errorf("a partition healed at 20s: dial %v after %v; want connected at the next retransmission, 34.752s", err, took)
	}
}

// Verifies: [write-window]
// Fails if: a Write to a peer across a partition that never reads takes
// more than the window, or doesn't time out at its write deadline; one
// to a peer that reads doesn't complete, or what arrives isn't exactly
// what was written; a Write blocked on a full window isn't reset when the
// peer reboots; a Write the window holds blocks; or a run's drawn window
// is outside 64KiB..4MiB, the same in every seed, or not in Describe.
func TestWriteWindow(t *testing.T) {
	const win = 64 << 10
	type out struct {
		n    int
		err  error
		took time.Duration
		got  []byte
	}
	run := func(seed uint64, window int, how string) (o out, desc string) {
		sim := simworld.New(simworld.Options{Seed: seed, Net: simnet.Options{MinLatency: 50 * time.Microsecond, MeanLatency: time.Millisecond, Window: window}})
		srv := sim.Machine("srv")
		srv.Start = func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if how == "reads" {
				o.got, _ = io.ReadAll(c)
				return
			}
			w.Sleep(time.Hour) // never reads
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				t.Fatal(err)
			}
			data := bytes.Repeat([]byte("0123456789abcdef"), 1<<19) // 8MiB
			start := w.Now()
			switch how {
			case "partition":
				sim.SimNet().Partition([]string{"main"}, []string{"srv"})
				c.SetWriteDeadline(w.Now().Add(time.Second))
			case "fits":
				sim.SimNet().Partition([]string{"main"}, []string{"srv"})
				data = data[:win]
			case "reboot":
				c.SetWriteDeadline(w.Now().Add(30 * time.Second)) // a missed reset times out, not hangs
				w.Go(func() {
					w.Sleep(500 * time.Millisecond)
					srv.Crash()
					srv.Start = func(w *dst.World) { w.Sleep(time.Hour) }
					srv.Restart()
				})
			}
			o.n, o.err = c.Write(data)
			o.took = w.Since(start)
			c.Close()
			w.Sleep(time.Second)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return o, sim.SimNet().Describe()
	}
	if o, _ := run(1, win, "partition"); o.n != win || !errors.Is(o.err, os.ErrDeadlineExceeded) {
		t.Errorf("8MiB across a partition: wrote %d, %v; want the window (%d), then a timeout", o.n, o.err, win)
	}
	if o, _ := run(1, win, "fits"); o.n != win || o.err != nil || o.took != 0 {
		t.Errorf("a Write the window holds: %d, %v after %v; want it at once", o.n, o.err, o.took)
	}
	o, _ := run(1, win, "reads")
	if o.n != 8<<20 || o.err != nil || !bytes.Equal(o.got, bytes.Repeat([]byte("0123456789abcdef"), 1<<19)) {
		t.Errorf("8MiB to a reading peer: wrote %d, %v; it read %d bytes; want all of it, exactly", o.n, o.err, len(o.got))
	}
	var ne net.Error
	if o, _ := run(1, win, "reboot"); !errors.Is(o.err, syscall.ECONNRESET) || errors.As(o.err, &ne) && ne.Timeout() {
		t.Errorf("a Write blocked on a peer that rebooted: %d, %v after %v; want a reset", o.n, o.err, o.took)
	}
	seen := map[string]bool{}
	for seed := uint64(1); seed <= 10; seed++ {
		_, desc := run(seed, 0, "fits")
		var kib int
		if _, err := fmt.Sscanf(desc, "window %dKiB", &kib); err != nil || kib < 64 || kib > 4096 {
			t.Fatalf("seed %d: Describe %q: want a window in 64KiB..4MiB", seed, desc)
		}
		seen[desc] = true
	}
	if len(seen) < 2 {
		t.Errorf("the drawn window was the same in 10 seeds: %v", seen)
	}
}

// Verifies: [conns-forgotten]
// Fails if: after 400 connections each closed at both ends, plus a dial
// that a crash cut short, the network still holds more than the one live
// connection, or the dial; or (the negatives) a connection is forgotten
// while it lives or has bytes in flight (closed, its byte held by a
// partition): the server doesn't read every closed connection's byte
// after Heal, and then the live one's.
func TestConnsForgotten(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	srv, cli := sim.Machine("srv"), sim.Machine("cli")
	var got []byte
	srv.Start = func(w *dst.World) {
		ln, _ := w.Net().Listen("tcp", "srv:7")
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			w.Go(func() {
				b, _ := io.ReadAll(c)
				got = append(got, b...)
				c.Close()
			})
		}
	}
	cli.Start = func(w *dst.World) { w.Net().Dial("tcp", "srv:7") } // held by a partition, then crashed
	var pipes, dials int
	res := sim.Run(func(w *dst.World) {
		srv.Boot()
		w.Sleep(time.Millisecond)
		live, err := w.Net().Dial("tcp", "srv:7")
		if err != nil {
			t.Fatal(err)
		}
		for range 400 {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				t.Fatal(err)
			}
			c.Write([]byte("x"))
			c.Close()
		}
		var held []net.Conn
		for range 10 {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, c)
		}
		sim.Net.Block("main", "srv")
		for _, c := range held {
			c.Write([]byte("y")) // held by the partition, closed: not over yet
			c.Close()
		}
		sim.Net.Block("cli", "srv")
		cli.Boot()
		w.Sleep(10 * time.Millisecond)
		cli.Crash()
		w.Sleep(time.Second)
		sim.Net.Heal()
		live.Write([]byte("live"))
		w.Sleep(time.Second)
		sim.Net.Heal() // the held ones are over now: the next Heal forgets them
		pipes, dials = sim.SimNet().Held()
		live.Close()
		w.Sleep(time.Second)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if pipes > 2 || dials > 0 {
		t.Errorf("after 400 finished connections and a crashed dial: %d pipes and %d dials held, want the live connection's 2 and none", pipes, dials)
	}
	if want := strings.Repeat("x", 400) + strings.Repeat("y", 10) + "live"; string(got) != want {
		t.Errorf("the server read %d bytes ending %q; want 400 x's and 10 y's (one per closed connection, the y's held by a partition until Heal), then the live one's %q", len(got), got[max(0, len(got)-20):], "live")
	}
}

// Verifies: [deadline-wins]
// Fails if: a Read (TCP) or ReadFrom (UDP) with data waiting and a read
// deadline already past returns the data, not a timeout; the data isn't
// there once the deadline is lifted (the negative: with a deadline in
// the future the same read returns it); or a Write parked on a full
// window doesn't return at once, with a timeout, when SetWriteDeadline
// moves its deadline to now.
func TestDeadlineWins(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1, Net: simnet.Options{MinLatency: 50 * time.Microsecond, MeanLatency: time.Millisecond, Window: 64 << 10}})
	srv := sim.Machine("srv")
	srv.Start = func(w *dst.World) {
		ln, _ := w.Net().Listen("tcp", "srv:7")
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("hello"))
		}
	}
	var failures []string
	fail := func(format string, args ...any) { failures = append(failures, fmt.Sprintf(format, args...)) }
	res := sim.Run(func(w *dst.World) {
		srv.Boot()
		w.Sleep(time.Millisecond)
		for _, past := range []bool{true, false} {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				t.Fatal(err)
			}
			w.Sleep(50 * time.Millisecond) // "hello" has arrived
			if past {
				c.SetReadDeadline(w.Now().Add(-time.Second))
			} else {
				c.SetReadDeadline(w.Now().Add(time.Second))
			}
			buf := make([]byte, 8)
			n, err := c.Read(buf)
			switch {
			case past && (n != 0 || !errors.Is(err, os.ErrDeadlineExceeded)):
				fail("TCP, deadline past, data waiting: %q, %v; want a timeout", buf[:n], err)
			case !past && (err != nil || string(buf[:n]) != "hello"):
				fail("TCP, deadline ahead: %q, %v; want \"hello\"", buf[:n], err)
			}
			if past {
				c.SetReadDeadline(w.Now().Add(time.Second)) // lifted past it
				if n, err := c.Read(buf); err != nil || string(buf[:n]) != "hello" {
					fail("TCP, deadline lifted: %q, %v; want \"hello\" still there", buf[:n], err)
				}
			}
			c.Close()
		}
		// UDP: a datagram sent to ourselves.
		pc, err := w.Net().ListenPacket("udp", "localhost:0")
		if err != nil {
			t.Fatal(err)
		}
		for _, past := range []bool{true, false} {
			if _, err := pc.WriteTo([]byte("dgram"), pc.LocalAddr()); err != nil {
				t.Fatal(err)
			}
			w.Sleep(50 * time.Millisecond)
			if past {
				pc.SetReadDeadline(w.Now().Add(-time.Second))
			} else {
				pc.SetReadDeadline(w.Now().Add(time.Second))
			}
			buf := make([]byte, 8)
			n, _, err := pc.ReadFrom(buf)
			switch {
			case past && !errors.Is(err, os.ErrDeadlineExceeded):
				fail("UDP, deadline past, datagram waiting: %q, %v; want a timeout", buf[:n], err)
			case !past && (err != nil || string(buf[:n]) != "dgram"):
				fail("UDP, deadline ahead: %q, %v; want \"dgram\"", buf[:n], err)
			}
			if past {
				pc.SetReadDeadline(w.Now().Add(time.Second)) // lifted past it
				if n, _, err := pc.ReadFrom(buf); err != nil || string(buf[:n]) != "dgram" {
					fail("UDP, deadline lifted: %q, %v; want \"dgram\" still there", buf[:n], err)
				}
			}
		}
		pc.Close()
		// A Write parked on a full window: srv writes "hello" and never
		// reads, so 1MiB fills the window.
		c, err := w.Net().Dial("tcp", "srv:7")
		if err != nil {
			t.Fatal(err)
		}
		type result struct {
			n   int
			err error
			at  time.Time
		}
		done := dst.MakeChan[result](w, 1)
		w.Go(func() {
			n, err := c.Write(make([]byte, 1<<20))
			done.Send(result{n, err, w.Now()})
		})
		w.Sleep(50 * time.Millisecond)
		set := w.Now()
		c.SetWriteDeadline(set)
		r, _ := done.Recv()
		if !errors.Is(r.err, os.ErrDeadlineExceeded) || r.n != 64<<10 || r.at.Sub(set) > time.Millisecond {
			fail("a Write parked on a full window, its deadline set to now: %d bytes, %v, %v later; want the window, a timeout, at once", r.n, r.err, r.at.Sub(set))
		}
		c.Close()
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	for _, f := range failures {
		t.Error(f)
	}
}
