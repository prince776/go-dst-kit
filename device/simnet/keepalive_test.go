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

// Verifies: [keep-alive]
// Fails if: a Read blocked on a connection whose peer's host lost power,
// or was cut off (both ways, or either way alone), with nothing sent
// since the peer last answered, doesn't fail with ETIMEDOUT 150s after it
// last heard from the peer, to 100ms (Go's defaults: probes after 15s idle
// and every 15s, 9 unanswered); or fails at all when the peer answers:
// its host only paused, the cut healed before the ninth probe went
// unanswered, or keep-alive off (SetKeepAlive(false), SetKeepAliveConfig
// without Enable); or doesn't follow SetKeepAlivePeriod (the idle time
// alone) and SetKeepAliveConfig (idle, interval, count; zero the default,
// negative unchanged); or a probe that reaches the host after it rebooted
// doesn't end the Read with ECONNRESET at that probe's time; or a
// connection with unacknowledged data in flight to a dead host times out
// by keep-alive (the kernel leaves it to retransmission); or the error
// isn't a timeout to net.Error; or a later Read or Write succeeds.
func TestKeepAlive(t *testing.T) {
	cut := func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
		sim.SimNet().Partition([]string{"main"}, []string{"srv"})
	}
	off := func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { srv.Crash() }
	cases := []keepAliveCase{
		{name: "power off", then: off, want: syscall.ETIMEDOUT, after: 150 * time.Second},
		{name: "partition", then: cut, want: syscall.ETIMEDOUT, after: 150 * time.Second},
		{name: "cut towards the peer only", then: func(_ *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Block("main", "srv")
		}, want: syscall.ETIMEDOUT, after: 150 * time.Second},
		{name: "cut from the peer only", then: func(_ *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Block("srv", "main")
		}, want: syscall.ETIMEDOUT, after: 150 * time.Second},
		{name: "paused", then: func(_ *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) { srv.Pause() }},
		{name: "healed before the last probe", then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			w.Sleep(130 * time.Second) // 8 probes unanswered (at 15s..120s); the ninth, at 135s, is answered
			sim.SimNet().Heal()
		}},
		{name: "healed after the last probe", then: func(w *dst.World, sim *simworld.Sim, _ *simworld.Machine, _ net.Conn) {
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			w.Sleep(140 * time.Second) // all 9 unanswered: nothing is sent again before the timer gives up
			sim.SimNet().Heal()
		}, want: syscall.ETIMEDOUT, after: 150 * time.Second},
		{name: "keep-alive off", set: func(c net.Conn) error { return dst.SetKeepAlive(c, false) }, then: off},
		{name: "config without Enable", set: func(c net.Conn) error { return dst.SetKeepAliveConfig(c, net.KeepAliveConfig{}) }, then: off},
		{name: "off, then on again", set: func(c net.Conn) error {
			return errors.Join(dst.SetKeepAlive(c, false), dst.SetKeepAlive(c, true))
		}, then: off, want: syscall.ETIMEDOUT, after: 150 * time.Second},
		{name: "period 30s", set: func(c net.Conn) error { return dst.SetKeepAlivePeriod(c, 30*time.Second) },
			then: off, want: syscall.ETIMEDOUT, after: 30*time.Second + 9*15*time.Second},
		{name: "period rounds up to a second", set: func(c net.Conn) error { return dst.SetKeepAlivePeriod(c, 2500*time.Millisecond) },
			then: off, want: syscall.ETIMEDOUT, after: 3*time.Second + 9*15*time.Second},
		{name: "config 5s, 2s, 3 probes", set: func(c net.Conn) error {
			return dst.SetKeepAliveConfig(c, net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 2 * time.Second, Count: 3})
		}, then: off, want: syscall.ETIMEDOUT, after: 11 * time.Second},
		{name: "config zero and negative", set: func(c net.Conn) error {
			// 5s, 2s, 3; then Idle unchanged (negative), Interval and Count the defaults (zero).
			return errors.Join(dst.SetKeepAliveConfig(c, net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 2 * time.Second, Count: 3}),
				dst.SetKeepAliveConfig(c, net.KeepAliveConfig{Enable: true, Idle: -1}))
		}, then: off, want: syscall.ETIMEDOUT, after: 5*time.Second + 9*15*time.Second},
		{name: "rebooted", then: func(w *dst.World, _ *simworld.Sim, srv *simworld.Machine, _ net.Conn) {
			srv.Crash()
			w.Sleep(20 * time.Second) // the probe at 15s goes unanswered; the one at 30s finds the new boot
			srv.Restart()
		}, want: syscall.ECONNRESET, after: 30 * time.Second},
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
					if _, err := c.Read(make([]byte, 1)); !errors.Is(err, tc.want) {
						failure = fmt.Sprintf("a later Read: %v, want %v", err, tc.want)
					}
					if _, err := c.Write([]byte("x")); !errors.Is(err, tc.want) {
						failure = fmt.Sprintf("a later Write: %v, want %v", err, tc.want)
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
