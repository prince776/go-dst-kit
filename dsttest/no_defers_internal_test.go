package dsttest

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [killed-runs-no-defers] (sched), for every way a process dies
// Fails if: a goroutine of a process that dies (killed by process.kill;
// its host's power lost or crashed, by host.power-loss, host.crash, or
// host.mass-restart in either mode; its host lost, by host.lose; its host
// losing power inside the goroutine's own I/O call, CrashSelf by
// disk.power-loss-in-io; killed at the end of its SIGTERM grace, or at
// once by a SIGTERM with no handler), or still blocked when the run ends,
// or parked or holding the baton when the watchdog gives up, or stopped
// by its own misuse (which fails the run), runs a
// deferred function that writes a shared value: checked when Run and
// Shutdown have returned, and again later. Against vacuity, a case fails
// if its way of dying never happened (its log line, the watchdog's
// failure) or no goroutine with the defer ever started; and, the
// positive control, a process whose goroutines return when SIGTERM comes
// (its own shutdown) doesn't run their defers.
func TestNoDefersWithoutReturn(t *testing.T) {
	type mode int
	const (
		noHandler mode = iota // no SIGTERM registration
		handler               // a registration whose goroutines never return
		returns               // a registration whose goroutines return when it fires
	)
	cases := []struct {
		name string
		mix  fault.Mix
		mode mode
		want []string // a log line with one of these: the way of dying happened
		ran  bool     // the positive control: the defers must run
	}{
		{"process.kill", alwaysOn("process.kill"), noHandler, []string{"inject: kill "}, false},
		{"host.power-loss", alwaysOn("host.power-loss"), noHandler, []string{"inject: power off "}, false},
		{"host.crash", alwaysOn("host.crash"), noHandler, []string{"inject: power off ", "inject: kill "}, false},
		{"host.mass-restart power loss", fault.Enable("host.mass-restart").Set("host.mass-restart", fault.OffShare(0), fault.Level(0, 0)), noHandler, []string{"inject: power off "}, false},
		{"host.mass-restart kills", fault.Enable("host.mass-restart").Set("host.mass-restart", fault.OffShare(0), fault.Level(1, 1)), noHandler, []string{"inject: kill "}, false},
		{"host.lose", alwaysOn("host.lose"), noHandler, []string{"inject: lose "}, false},
		{"CrashSelf", alwaysOn("disk.power-loss-in-io").Set("disk.power-loss-in-io", fault.Chance(0.2, 0.2)), noHandler, []string{"lost power inside an I/O call"}, false},
		{"SIGTERM past its grace", alwaysOn("process.terminate"), handler, []string{"killed at the end of its grace period"}, false},
		{"SIGTERM with no handler", alwaysOn("process.terminate"), noHandler, []string{"no SIGTERM handler, it dies"}, false},
		{"end of the run", fault.Mix{}, noHandler, nil, false},
		{"SIGTERM handled: goroutines return", alwaysOn("process.terminate"), returns, []string{"exited"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var started, wrote atomic.Int32
			happened := c.want == nil
			opts := Options{Faults: c.mix, FaultPhase: 3 * time.Second, RecoveryPhase: time.Second}
			for seed := uint64(1); seed <= 8 && !(happened && started.Load() > 0); seed++ {
				var log []string
				r := runSeed(seed, opts, func(h *Harness) {
					h.OnLoss(func(*Host) bool { return true }, nil)
					for _, n := range []string{"a", "b"} {
						h.Machine(n, func(w *dst.World) {
							ctx := context.Background()
							if c.mode != noHandler {
								ctx, _ = dst.NotifyContext(w, ctx, syscall.SIGTERM)
							}
							started.Add(2)
							w.Go(func() {
								defer wrote.Add(1)
								if c.mode == returns {
									dst.Done(ctx).Recv()
									return
								}
								dst.MakeChan[int](w, 0).Recv() // parked for good
							})
							defer wrote.Add(1)
							for c.mode != returns || ctx.Err() == nil {
								dst.WriteFile(w.FS(), "f", []byte("x"), 0o644) // I/O, for CrashSelf
								w.Sleep(10 * time.Millisecond)
							}
						})
					}
				}, func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) })
				if r.Err != nil {
					t.Fatalf("seed %d: %v", seed, r.Err)
				}
				if !c.ran && wrote.Load() != 0 {
					t.Fatalf("seed %d: %d deferred writes ran, want none", seed, wrote.Load())
				}
				for _, l := range log {
					for _, w := range c.want {
						happened = happened || strings.Contains(l, w)
					}
				}
			}
			if !happened || started.Load() == 0 {
				t.Fatalf("vacuous: the way of dying happened %v, goroutines with the defer started %d", happened, started.Load())
			}
			runtime.GC()
			time.Sleep(50 * time.Millisecond)
			if got := wrote.Load(); c.ran && got == 0 {
				t.Fatal("a SIGTERM handler's goroutines returned but none ran its defer")
			} else if !c.ran && got != 0 {
				t.Fatalf("%d deferred writes ran after the run, want none", got)
			}
		})
	}
	t.Run("a misuse stops its goroutine", func(t *testing.T) {
		var started, wrote atomic.Int32
		sim := simworld.New(simworld.Options{Seed: 1})
		r := sim.Run(func(w *dst.World) {
			w.Go(func() {
				defer wrote.Add(1)
				started.Add(1)
				sim.S.Misuse("planted misuse")
			})
			w.Sleep(time.Second)
		})
		if r.Err == nil || !strings.Contains(r.Err.Error(), "planted misuse") || started.Load() != 1 {
			t.Fatalf("vacuous: got %v, want the planted misuse; started %d", r.Err, started.Load())
		}
		if wrote.Load() != 0 {
			t.Fatalf("%d deferred writes ran, want none", wrote.Load())
		}
	})
	t.Run("watchdog gives up", func(t *testing.T) {
		var parked, holder, wrote atomic.Int32
		sim := simworld.New(simworld.Options{Seed: 1, Watchdog: 200 * time.Millisecond, StallWarn: -1})
		r := sim.Run(func(w *dst.World) {
			w.Go(func() {
				defer wrote.Add(1)
				parked.Add(1)
				dst.MakeChan[int](w, 0).Recv()
			})
			w.Sleep(time.Millisecond)
			w.GoNamed("holder", func() {
				defer wrote.Add(1)
				holder.Add(1)
				for sim.S.Err() == nil { // outside the World until the watchdog fails the run
					time.Sleep(5 * time.Millisecond)
				}
				w.Gosched() // its next World operation: it halts here
			})
			w.Sleep(time.Second)
		})
		if r.Err == nil || !strings.Contains(r.Err.Error(), "holder") || parked.Load() != 1 || holder.Load() != 1 {
			t.Fatalf("vacuous: got %v (want the watchdog's failure naming the holder), started %d parked, %d holder", r.Err, parked.Load(), holder.Load())
		}
		if wrote.Load() != 0 {
			t.Fatalf("%d deferred writes ran by the time Run returned, want none", wrote.Load())
		}
		time.Sleep(400 * time.Millisecond)
		if wrote.Load() != 0 {
			t.Fatalf("%d deferred writes ran after Run returned, want none", wrote.Load())
		}
	})
}
