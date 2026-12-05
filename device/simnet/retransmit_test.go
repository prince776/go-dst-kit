package simnet_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// giveUp is when Linux's retransmission timer ends a connection whose
// data nobody acknowledges, after the data was first sent: tcp_retries2
// = 15, retransmissions after 200ms (a tail loss probe), then 200ms
// doubling to 120s, each late by the timer wheel's rounding (HZ=1000),
// at 0.208s, 0.416s, 0.824s, 1.656s, 3.32s, 6.584s, 13.24s, 26.552s,
// 52.664s, 105.912s, 212.408s, then 122.88s apart to 826.808s; the
// next firing is the first 924.6s or more after the first
// retransmission, and ends it. (A real kernel: 948.6s.)
const giveUp = 949688 * time.Millisecond

// retransmitCase is one connection from main to srv (srv reads and
// writes nothing back after its first byte), then what happens to srv
// or the link, then a Write of main's, and the result of a Read blocked
// at main from before.
type retransmitCase struct {
	name string
	set  func(c net.Conn) error
	// then is what happens, 2s after the exchange; it may sleep; the
	// write follows it unless it wrote itself.
	then  func(w *dst.World, sim *simworld.Sim, srv *simworld.Machine, c net.Conn)
	wrote bool
	// The Read's error (nil: still waiting after wait), and how long after
	// the write it returns.
	want  error
	after time.Duration
	// What srv must have read by the end.
	got string
	// srvKeepAlive leaves keep-alive on at srv's end (off otherwise, so
	// srv's own timer doesn't end the connection first).
	srvKeepAlive bool
}

// Verifies: [retransmission-timeout]
// Fails if: a Read blocked on a connection with data written to a peer
// that never acknowledges it (its host lost power, or is frozen whole,
// or the link is cut either way: towards it, or only its ACKs back)
// doesn't fail with ETIMEDOUT 949.688s after the write, to 100ms, even
// with keep-alive off; or the error isn't a timeout to net.Error, or a
// later Read doesn't say EOF or a later Write EPIPE; or it fails at all when the peer
// acknowledges in time: a process of its host only paused, a freeze or
// a cut that ends before the timer gives up (and then what was written
// isn't read by the peer, once); or a retransmission reaching the
// peer's host after it rebooted doesn't end the Read with ECONNRESET at
// that retransmission's time (26.552s after the write, the first after
// a reboot at 20s); or a cut healed after the timer gave up revives the
// connection; or data reaching an end its kernel already ended (its own
// keep-alive timed out) isn't answered with a reset.
func TestRetransmissionTimeout(t *testing.T) {
	off := func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { srv.Crash() }
	cut := func(_ *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
		sim.SimNet().Partition([]string{"main"}, []string{"srv"})
	}
	write := func(c net.Conn) { c.Write([]byte("void")) }
	cases := []retransmitCase{
		{name: "power off", then: off, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "power off, keep-alive off", set: func(c net.Conn) error { return dst.SetKeepAlive(c, false) },
			then: off, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "partition", then: cut, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "cut towards the peer only", then: func(_ *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Block("main", "srv")
		}, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "cut from the peer only (the ACKs)", then: func(_ *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Block("srv", "main")
		}, want: syscall.ETIMEDOUT, after: giveUp, got: "void"},
		{name: "frozen whole", then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { freeze(srv) },
			want: syscall.ETIMEDOUT, after: giveUp},
		{name: "power off with the write on the wire", wrote: true, then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, c net.Conn) {
			write(c) // the peer answers when it is sent; it loses power before it arrives
			srv.Crash()
		}, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "frozen with the write on the wire", wrote: true, then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, c net.Conn) {
			write(c)
			freeze(srv)
		}, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "partitioned with the write on the wire", wrote: true, then: func(_ *dst.World, sim *simworld.Sim, srv *simworld.Machine, c net.Conn) {
			write(c)
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
		}, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "a paused process", then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { srv.Pause() }},
		{name: "frozen for 600s", wrote: true, then: func(w *dst.World, _ *simworld.Sim, srv *simworld.Machine, c net.Conn) {
			freeze(srv)
			write(c)
			w.Sleep(600 * time.Second)
			thaw(srv)
		}, got: "void"},
		{name: "partition healed at 800s", wrote: true, then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, c net.Conn) {
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			write(c)
			w.Sleep(800 * time.Second) // the last retransmission, at 826.808s, gets through
			sim.SimNet().Heal()
		}, got: "void"},
		{name: "ACKs cut, healed at 800s", wrote: true, then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, c net.Conn) {
			sim.SimNet().Block("srv", "main")
			write(c)
			w.Sleep(800 * time.Second)
			sim.SimNet().Heal()
		}, got: "void"},
		{name: "partition healed after the last retransmission", wrote: true, then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, c net.Conn) {
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			write(c)
			w.Sleep(900 * time.Second) // nothing is sent again: the timer's next firing gives up
			sim.SimNet().Heal()
		}, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "partition healed after the timer gave up", wrote: true, then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, c net.Conn) {
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			write(c)
			w.Sleep(960 * time.Second)
			sim.SimNet().Heal()
		}, want: syscall.ETIMEDOUT, after: giveUp},
		{name: "healed after the peer's keep-alive ended its end", srvKeepAlive: true, wrote: true,
			then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, c net.Conn) {
				sim.SimNet().Partition([]string{"main"}, []string{"srv"})
				write(c)
				w.Sleep(800 * time.Second) // srv's end timed out at 153.6s: its kernel answers the retransmission at 826.808s with a reset
				sim.SimNet().Heal()
			}, want: syscall.ECONNRESET, after: 826808 * time.Millisecond},
		{name: "rebooted", wrote: true, then: func(w *dst.World, _ *simworld.Sim, srv *simworld.Machine, c net.Conn) {
			srv.Crash()
			write(c)
			w.Sleep(20 * time.Second) // retransmissions to 13.24s unanswered; the one at 26.552s finds the new boot
			srv.Restart()
		}, want: syscall.ECONNRESET, after: 26552 * time.Millisecond},
	}
	const wait = 1000 * time.Second
	for _, tc := range cases {
		for seed := uint64(1); seed <= 3; seed++ {
			sim := simworld.New(simworld.Options{Seed: seed, MaxTime: 30 * time.Minute})
			srv := sim.Machine("srv")
			var got []byte
			srv.Start = func(w *dst.World) {
				ln, err := w.Net().Listen("tcp", "srv:7")
				if err != nil {
					panic(err)
				}
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					if !tc.srvKeepAlive {
						dst.SetKeepAlive(c, false)
					}
					w.Go(func() {
						c.Write([]byte("k"))
						buf := make([]byte, 16)
						for {
							n, err := c.Read(buf)
							got = append(got, buf[:n]...)
							if err != nil {
								return
							}
						}
					})
				}
			}
			var failure string
			res := sim.Run(func(w *dst.World) {
				srv.Boot()
				w.Sleep(time.Millisecond)
				c, err := w.Net().Dial("tcp", "srv:7")
				if err != nil {
					failure = fmt.Sprint("dial: ", err)
					return
				}
				if tc.set != nil {
					if err := tc.set(c); err != nil {
						failure = fmt.Sprint("set: ", err)
						return
					}
				}
				if _, err := c.Read(make([]byte, 1)); err != nil {
					failure = fmt.Sprint("the first read: ", err)
					return
				}
				var rerr error
				var at time.Duration
				done := false
				var wrote time.Time
				w.Go(func() {
					_, rerr = c.Read(make([]byte, 1))
					at, done = w.Since(wrote), true
				})
				w.Sleep(2 * time.Second)
				wrote = w.Now()
				tc.then(w, sim, srv, c)
				if !tc.wrote {
					write(c)
				}
				w.Sleep(wait - w.Since(wrote))
				switch {
				case tc.want == nil && done:
					failure = fmt.Sprintf("the Read returned %v after %v; want it still waiting after %v", rerr, at, wait)
				case tc.want == nil:
				case !done:
					failure = fmt.Sprintf("the Read is still waiting after %v; want %v after %v", wait, tc.want, tc.after)
				case !errors.Is(rerr, tc.want) || (at-tc.after).Abs() > 100*time.Millisecond:
					failure = fmt.Sprintf("the Read returned %v after %v; want %v after %v", rerr, at, tc.want, tc.after)
				default:
					var ne net.Error
					if tc.want == syscall.ETIMEDOUT && (!errors.As(rerr, &ne) || !ne.Timeout()) {
						failure = fmt.Sprintf("%v isn't a timeout to net.Error", rerr)
					}
					// The kernel reports the error once ([error-once]).
					if _, err := c.Read(make([]byte, 1)); err != io.EOF {
						failure = fmt.Sprintf("a later Read: %v, want EOF", err)
					}
					if _, err := c.Write([]byte("x")); !errors.Is(err, syscall.EPIPE) {
						failure = fmt.Sprintf("a later Write: %v, want EPIPE", err)
					}
				}
				if failure == "" && string(got) != tc.got {
					failure = fmt.Sprintf("srv read %q, want %q", got, tc.got)
				}
				c.Close()
			})
			if res.Err != nil {
				t.Fatalf("%s, seed %d: %v", tc.name, seed, res.Err)
			}
			if failure != "" {
				t.Fatalf("%s, seed %d: %s", tc.name, seed, failure)
			}
		}
	}
}
