package simnet_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// keepAliveCase is one connection from main to srv (which echoes
// nothing, only reads), a byte exchanged at "heard", then what happens to
// srv or the link, and the blocked Read's result at main.
type keepAliveCase struct {
	name string
	// set changes the connection's keep-alive before anything happens.
	set func(c net.Conn) error
	// then is what happens, 2s after the exchange; it may sleep.
	then func(w *dst.World, sim *simworld.Sim, srv *simworld.Machine, c net.Conn)
	// The Read's error (nil: it must still be waiting after wait), and
	// how long after the exchange it returns.
	want  error
	after time.Duration
}

// freeze stops a whole host, kernel included (host.pause), as the harness
// does it: its processes paused, then its components told. thaw ends it.
func freeze(m *simworld.Machine) {
	m.Pause()
	m.Freeze()
}

func thaw(m *simworld.Machine) {
	m.Unfreeze()
	m.Resume()
}

// Verifies: [keep-alive] [freeze-answers-nothing]
// Fails if: a Read blocked on a connection whose peer's host lost power,
// or was cut off (both ways, or either way alone), with nothing sent
// since the peer last answered, doesn't fail with ETIMEDOUT 153.6s after it
// last heard from the peer, to 100ms (Go's defaults: probes after 15s idle
// and every 15s, 9 unanswered); or doesn't when the peer's host is frozen
// whole for longer than that (and resumed after or never), or does when
// it is frozen for less; or fails at all when the peer answers: only a
// process of its host paused, the cut healed before the ninth probe went
// unanswered, or keep-alive off (SetKeepAlive(false), SetKeepAliveConfig
// without Enable); or doesn't follow SetKeepAlivePeriod (the idle time
// alone) and SetKeepAliveConfig (idle, interval, count; zero the default,
// negative unchanged); or a probe that reaches the host after it rebooted
// doesn't end the Read with ECONNRESET at that probe's time; or a
// connection with unacknowledged data in flight to a dead host times out
// by keep-alive (the kernel leaves it to retransmission); or the error
// isn't a timeout to net.Error; or it is reported more than once: a
// later Read must say EOF and a later Write EPIPE.
func TestKeepAlive(t *testing.T) {
	// A kernel timer fires late by its timer wheel's granularity: one of
	// 15s after 15.36s, 30s after 30.208s, 5s after 5.12s, 3s after
	// 3.008s, 2s after 2.048s. Go's defaults (15s idle, 9 probes 15s
	// apart) give up after 10 of them.
	const probe = 15360 * time.Millisecond
	const timedOut = 10 * probe
	cut := func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
		sim.SimNet().Partition([]string{"main"}, []string{"srv"})
	}
	off := func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { srv.Crash() }
	cases := []keepAliveCase{
		{name: "power off", then: off, want: syscall.ETIMEDOUT, after: timedOut},
		{name: "partition", then: cut, want: syscall.ETIMEDOUT, after: timedOut},
		{name: "cut towards the peer only", then: func(_ *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Block("main", "srv")
		}, want: syscall.ETIMEDOUT, after: timedOut},
		{name: "cut from the peer only", then: func(_ *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Block("srv", "main")
		}, want: syscall.ETIMEDOUT, after: timedOut},
		{name: "a paused process", then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { srv.Pause() }},
		{name: "frozen whole", then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { freeze(srv) },
			want: syscall.ETIMEDOUT, after: timedOut},
		{name: "frozen, with data written into the freeze", then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, c net.Conn) {
			freeze(srv)
			c.Write([]byte("held, unacknowledged")) // no probes while it is: the retransmission timer's case
		}},
		{name: "frozen for 100s", then: func(w *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) {
			freeze(srv)
			w.Sleep(100 * time.Second) // the probes to 92.16s go unanswered; the one at 107.52s is answered
			thaw(srv)
		}},
		{name: "frozen for 200s", then: func(w *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) {
			freeze(srv)
			w.Sleep(200 * time.Second)
			thaw(srv)
		}, want: syscall.ETIMEDOUT, after: timedOut},
		{name: "healed before the last probe", then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			w.Sleep(130 * time.Second) // 8 probes unanswered (to 122.88s); the ninth, at 138.24s, is answered
			sim.SimNet().Heal()
		}},
		{name: "healed after the last probe", then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			w.Sleep(140 * time.Second) // all 9 unanswered: nothing is sent again before the timer gives up
			sim.SimNet().Heal()
		}, want: syscall.ETIMEDOUT, after: timedOut},
		{name: "keep-alive off", set: func(c net.Conn) error { return dst.SetKeepAlive(c, false) }, then: off},
		{name: "config without Enable", set: func(c net.Conn) error { return dst.SetKeepAliveConfig(c, net.KeepAliveConfig{}) }, then: off},
		{name: "off, then on again", set: func(c net.Conn) error {
			return errors.Join(dst.SetKeepAlive(c, false), dst.SetKeepAlive(c, true))
		}, then: off, want: syscall.ETIMEDOUT, after: timedOut},
		{name: "period 30s", set: func(c net.Conn) error { return dst.SetKeepAlivePeriod(c, 30*time.Second) },
			then: off, want: syscall.ETIMEDOUT, after: 30208*time.Millisecond + 9*probe},
		{name: "period rounds up to a second", set: func(c net.Conn) error { return dst.SetKeepAlivePeriod(c, 2500*time.Millisecond) },
			then: off, want: syscall.ETIMEDOUT, after: 3008*time.Millisecond + 9*probe},
		{name: "config 5s, 2s, 3 probes", set: func(c net.Conn) error {
			return dst.SetKeepAliveConfig(c, net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 2 * time.Second, Count: 3})
		}, then: off, want: syscall.ETIMEDOUT, after: 5120*time.Millisecond + 3*2048*time.Millisecond},
		{name: "config zero and negative", set: func(c net.Conn) error {
			// 5s, 2s, 3; then Idle unchanged (negative), Interval and Count the defaults (zero).
			return errors.Join(dst.SetKeepAliveConfig(c, net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 2 * time.Second, Count: 3}),
				dst.SetKeepAliveConfig(c, net.KeepAliveConfig{Enable: true, Idle: -1}))
		}, then: off, want: syscall.ETIMEDOUT, after: 5120*time.Millisecond + 9*probe},
		{name: "rebooted", then: func(w *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) {
			srv.Crash()
			w.Sleep(20 * time.Second) // the probe at 15s goes unanswered; the one at 30s finds the new boot
			srv.Restart()
		}, want: syscall.ECONNRESET, after: 2 * probe},
		{name: "unacknowledged data", then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, c net.Conn) {
			srv.Crash()
			c.Write([]byte("into the void"))
		}},
	}
	const wait = 400 * time.Second
	for _, tc := range cases {
		for seed := uint64(1); seed <= 3; seed++ {
			sim := simworld.New(simworld.Options{Seed: seed, MaxTime: 20 * time.Minute})
			srv := sim.Machine("srv")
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
					w.Go(func() {
						c.Write([]byte("k"))
						io.Copy(io.Discard, c)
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
				// The exchange: main last hears from srv when the byte
				// arrives (srv's write needs no answer of main's that
				// could come later).
				if _, err := c.Read(make([]byte, 1)); err != nil {
					failure = fmt.Sprint("the first read: ", err)
					return
				}
				heard := w.Now()
				var got error
				var at time.Duration
				done := false
				w.Go(func() {
					_, got = c.Read(make([]byte, 1))
					at, done = w.Since(heard), true
				})
				w.Sleep(2 * time.Second)
				tc.then(w, sim, srv, c)
				w.Sleep(wait - w.Since(heard))
				switch {
				case tc.want == nil && done:
					failure = fmt.Sprintf("the Read returned %v after %v; want it still waiting after %v", got, at, wait)
				case tc.want == nil:
				case !done:
					failure = fmt.Sprintf("the Read is still waiting after %v; want %v after %v", wait, tc.want, tc.after)
				case !errors.Is(got, tc.want) || (at-tc.after).Abs() > 100*time.Millisecond:
					// (To 100ms: the kernel's timer runs on true time, the
					// test measures on main's clock, which drifts.)
					failure = fmt.Sprintf("the Read returned %v after %v; want %v after %v", got, at, tc.want, tc.after)
				default:
					var ne net.Error
					if tc.want == syscall.ETIMEDOUT && (!errors.As(got, &ne) || !ne.Timeout()) {
						failure = fmt.Sprintf("%v isn't a timeout to net.Error", got)
					}
					// The kernel reports the error once ([error-once]).
					if _, err := c.Read(make([]byte, 1)); err != io.EOF {
						failure = fmt.Sprintf("a later Read: %v, want EOF", err)
					}
					if _, err := c.Write([]byte("x")); !errors.Is(err, syscall.EPIPE) {
						failure = fmt.Sprintf("a later Write: %v, want EPIPE", err)
					}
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

// Verifies: [freeze-answers-nothing]
// Fails if: while a host is frozen whole, a dial to it connects or is
// refused (it must wait: its context's deadline ends it), what is
// written to it is lost, reordered or reset, or anything of it is read
// by the frozen host's processes; or after the host resumes, what was
// written doesn't arrive in order, or the dial that waited doesn't
// connect within its SYN's next retransmission (4s).
func TestFreezeAnswersNothing(t *testing.T) {
	for seed := uint64(1); seed <= 5; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed, MaxTime: time.Minute})
		srv := sim.Machine("srv")
		var got []byte
		conns := 0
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
				conns++
				w.Go(func() {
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
		fail := func(format string, args ...any) {
			if failure == "" {
				failure = fmt.Sprintf(format, args...)
			}
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				fail("dial: %v", err)
				return
			}
			c.Write([]byte("a"))
			w.Sleep(100 * time.Millisecond)
			freeze(srv)
			for _, s := range []string{"b", "c"} {
				if _, err := c.Write([]byte(s)); err != nil {
					fail("a write to a frozen host: %v", err)
				}
			}
			ctx, cancel := dst.WithTimeout(w, context.Background(), 500*time.Millisecond)
			_, err = w.Net().DialContext(ctx, "tcp", "srv:7")
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, os.ErrDeadlineExceeded) {
				fail("a dial to a frozen host: %v, want it to wait for its deadline", err)
			}
			var dialed time.Duration
			start := w.Now()
			done := false
			w.Go(func() {
				c2, err := w.Net().Dial("tcp", "srv:7")
				if err != nil {
					fail("the dial that waited: %v", err)
				} else {
					c2.Close()
				}
				dialed, done = w.Since(start), true
			})
			w.Sleep(2 * time.Second)
			if string(got) != "a" || conns != 1 || done {
				fail("while frozen: the host read %q on %d connections, the dial done: %v", got, conns, done)
			}
			thaw(srv)
			w.Sleep(5 * time.Second)
			if string(got) != "abc" {
				fail("after the freeze the host read %q, want abc", got)
			}
			if !done || dialed > 2*time.Second+4*time.Second+100*time.Millisecond {
				fail("the dial that waited: done %v after %v, want within a SYN retransmission of the resume", done, dialed)
			}
			if _, err := c.Write([]byte("d")); err != nil {
				fail("a write after the freeze: %v", err)
			}
			c.Close()
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		if failure != "" {
			t.Fatalf("seed %d: %s", seed, failure)
		}
	}
}
