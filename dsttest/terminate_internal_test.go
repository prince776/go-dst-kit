package dsttest

import (
	"context"
	"fmt"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [terminate-exits], [notify-context]
// Fails if: under process.terminate (grace 300ms, downtime 200ms, on
// synchronized clocks): a process whose dst.NotifyContext sees SIGTERM
// and whose goroutines all return 100ms later doesn't go down then; one
// that ignores the context isn't killed at the grace period's end; one
// with no SIGTERM registration, or whose only one was stopped, isn't
// down at once (for grace and downtime); any of them isn't back a
// downtime after the grace period (or at the fault phase's end); a
// context registered for another signal is canceled; stop doesn't cancel
// its context; or (against vacuity) no termination of each kind
// happened.
func TestTerminateExits(t *testing.T) {
	const grace, downtime, drain = 300 * time.Millisecond, 200 * time.Millisecond, 100 * time.Millisecond
	mix := fault.Enable("process.terminate").Set("process.terminate", fault.OffShare(0),
		fault.Every(700*time.Millisecond, 700*time.Millisecond),
		fault.Size(grace, grace).PerEvent(fault.Fixed()), fault.Lasting(downtime, downtime).PerEvent(fault.Fixed()))
	type obs struct{ signaled []time.Duration }
	seen := map[string]int{}
	for seed := uint64(1); seed <= 10; seed++ {
		got := map[string]*obs{}
		var h0 *Harness
		res := runSeed(seed, Options{ExactTime: true, Faults: mix, FaultPhase: 4 * time.Second, RecoveryPhase: time.Second, Clock: ClockOptions{Synchronized: true}}, func(h *Harness) {
			h0 = h
			for _, kind := range []string{"drains", "ignores", "deaf", "stopped"} {
				o := &obs{}
				got[kind] = o
				h.Host(kind, func(w *dst.World) {
					if kind == "deaf" || kind == "stopped" {
						if kind == "stopped" { // registered, then stopped: no registration left
							_, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
							stop()
						}
						w.Go(func() { w.Sleep(time.Hour) })
						return
					}
					ctx, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
					other, stopOther := dst.NotifyContext(w, context.Background(), syscall.SIGHUP)
					stopped, stopStopped := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
					stopStopped()
					if stopped.Err() == nil {
						h.Failf("stop didn't cancel its context")
					}
					w.Go(func() {
						defer stop()
						defer stopOther()
						dst.Done(ctx).Recv()
						o.signaled = append(o.signaled, h.sim.S.Now())
						if other.Err() != nil {
							h.Failf("%s: a context registered for SIGHUP was canceled by SIGTERM", kind)
						}
						if kind == "drains" {
							w.Sleep(drain)
							return
						}
						w.Sleep(time.Hour)
					})
				})
			}
		}, nil)
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		for _, kind := range []string{"drains", "ignores", "deaf", "stopped"} {
			var m *Host
			for _, x := range h0.hosts {
				if x.Name() == kind {
					m = x
				}
			}
			down := m.m.M.Downtime()
			end := h0.inject.Start() + 4*time.Second // every undo runs by the fault phase's end
			for i, d := range down {
				var want time.Duration
				switch kind {
				case "drains", "ignores":
					if i >= len(got[kind].signaled) {
						t.Fatalf("seed %d: %s went down (%v) without its context seeing SIGTERM", seed, kind, d)
					}
					sig := got[kind].signaled[i]
					want = sig + drain
					if kind == "ignores" {
						want = sig + grace
					}
					if want > end {
						seen["ended by the phase"]++
					}
					if d.From != min(want, end) {
						t.Fatalf("seed %d: %s down at %v, want %v (signaled at %v)", seed, kind, d.From, want, sig)
					}
					if !d.Open && d.To != min(sig+grace+downtime, end) {
						t.Fatalf("seed %d: %s back at %v, want %v", seed, kind, d.To, min(sig+grace+downtime, end))
					}
				case "deaf", "stopped":
					if !d.Open && d.To != min(d.From+grace+downtime, end) {
						t.Fatalf("seed %d: deaf down %v to %v, want down at once for grace+downtime", seed, d.From, d.To)
					}
				}
				seen[kind]++
			}
		}
	}
	if seen["drains"] == 0 || seen["ignores"] == 0 || seen["deaf"] == 0 || seen["stopped"] == 0 {
		t.Fatalf("vacuous: terminations seen %v", seen)
	}
	t.Log(fmt.Sprint(seen))
}

// Verifies: [terminate-exits]
// Fails if: with MaxDown(1) and process.terminate firing every 100ms on
// three processes that ignore SIGTERM, two are ever terminating or down
// at once (a terminating process counts as down), or (against vacuity)
// fewer than two terminations happened per seed on average.
func TestTerminateCountsAsDown(t *testing.T) {
	mix := fault.Enable("process.terminate").Set("process.terminate", fault.OffShare(0),
		fault.Every(100*time.Millisecond, 100*time.Millisecond),
		fault.Size(300*time.Millisecond, 300*time.Millisecond).PerEvent(fault.Fixed())).Limit(fault.MaxDown(1))
	total := 0
	for seed := uint64(1); seed <= 10; seed++ {
		type span struct{ from, to time.Duration }
		var spans []span
		var h0 *Harness
		sigs := map[string][]time.Duration{}
		res := runSeed(seed, Options{Faults: mix, FaultPhase: 3 * time.Second, RecoveryPhase: time.Second, Clock: ClockOptions{Synchronized: true}}, func(h *Harness) {
			h0 = h
			for _, n := range []string{"a", "b", "c"} {
				h.Host(n, func(w *dst.World) {
					ctx, _ := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
					w.Go(func() {
						dst.Done(ctx).Recv()
						sigs[n] = append(sigs[n], h.sim.S.Now())
						w.Sleep(time.Hour) // ignores it: killed at the end of its grace period
					})
				})
			}
		}, nil)
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		for _, m := range h0.hosts {
			down := m.m.M.Downtime()
			for i, sig := range sigs[m.Name()] {
				if i >= len(down) {
					t.Fatalf("seed %d: %s signaled at %v, never down", seed, m.Name(), sig)
				}
				spans = append(spans, span{sig, down[i].To})
			}
		}
		_ = h0
		for i, a := range spans {
			for _, b := range spans[i+1:] {
				if a.from < b.to && b.from < a.to {
					t.Fatalf("seed %d: two terminations overlap: %v and %v", seed, a, b)
				}
			}
		}
		total += len(spans)
	}
	if total < 20 {
		t.Fatalf("vacuous: %d terminations in 10 seeds", total)
	}
}

// Verifies: [terminate-exits]
// Fails if: a termination whose grace period outlasts the fault phase
// (fired 50ms before its end, grace 300ms, on a process ignoring
// SIGTERM) doesn't end with the phase (the process killed and restarted
// then), or the process goes down again in the recovery phase.
func TestTerminateEndsWithPhase(t *testing.T) {
	mix := fault.Enable("process.terminate").Set("process.terminate", fault.OffShare(0),
		fault.Once(2950*time.Millisecond, 2951*time.Millisecond),
		fault.Size(300*time.Millisecond, 300*time.Millisecond).PerEvent(fault.Fixed()))
	var h0 *Harness
	res := runSeed(1, Options{Faults: mix, FaultPhase: 3 * time.Second, RecoveryPhase: time.Second, Clock: ClockOptions{Synchronized: true}}, func(h *Harness) {
		h0 = h
		h.Host("a", func(w *dst.World) {
			ctx, _ := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
			w.Go(func() {
				dst.Done(ctx).Recv()
				w.Sleep(time.Hour)
			})
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	end := h0.inject.Start() + 3*time.Second
	down := h0.hosts[0].m.M.Downtime()
	if len(down) != 1 || down[0].Open || down[0].From != end || down[0].To != end {
		t.Fatalf("downtime %+v, want one instant at the phase's end %v", down, end)
	}
}
