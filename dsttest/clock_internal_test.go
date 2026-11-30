package dsttest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [since-is-monotonic]
// Fails if: over 20 seeds with clock.step on every few hundred
// milliseconds on two machines, w.Since of a time from the machine's own
// Now (taken before a step, read after it) differs from the local clock's
// advance; w.Until of a deadline from Now doesn't fall by it; a context
// timeout or a read deadline set from Now fires otherwise than its
// length later on the local clock; Since of the same time stripped
// (t.UTC()) or parsed isn't the wall difference; a run without
// clock.step gives Now times in time.UTC; or (against vacuity) no step
// moved Now away from the local clock in any seed.
func TestSinceIsMonotonic(t *testing.T) {
	mix := alwaysOn("clock.step").Set("clock.step", fault.Every(200*time.Millisecond, 200*time.Millisecond))
	jumped, reads := 0, 0
	for seed := uint64(1); seed <= 20; seed++ {
		res := runSeed(seed, Options{Faults: mix, FaultPhase: 5 * time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
			for _, n := range []string{"a", "b"} {
				var m *Machine
				m = h.Machine(n, func(w *dst.World) {
					local := func() time.Duration { return m.m.M.LocalNow() }
					ln, _ := w.Net().Listen("tcp", n+":1")
					w.Go(func() {
						for {
							c, err := ln.Accept()
							if err != nil {
								return
							}
							_ = c // never answers: reads from it wait for their deadline
						}
					})
					for i := 0; h.Phase() == Faulty; i++ {
						t0, l0 := w.Now(), local()
						dl := t0.Add(300 * time.Millisecond)
						parsed, _ := time.Parse(time.RFC3339Nano, t0.Format(time.RFC3339Nano))
						w.Sleep(time.Duration(50+w.Rand().IntN(400)) * time.Millisecond)
						el := local() - l0
						if got := w.Since(t0); got != el {
							h.Failf("%s: Since %v, the local clock moved %v", n, got, el)
						}
						if got := w.Until(dl); got != 300*time.Millisecond-el {
							h.Failf("%s: Until %v, want %v", n, got, 300*time.Millisecond-el)
						}
						wall := w.Now().Sub(t0)
						if got := w.Since(t0.UTC()); got != wall {
							h.Failf("%s: Since of a stripped time %v, want the wall difference %v", n, got, wall)
						}
						if got := w.Since(parsed); got != wall {
							h.Failf("%s: Since of a parsed time %v, want the wall difference %v", n, got, wall)
						}
						if wall != el {
							jumped++
						}
						// A context timeout and a read deadline, across steps.
						l1 := local()
						ctx, cancel := dst.WithTimeout(w, context.Background(), 250*time.Millisecond)
						dst.Done(ctx).Recv()
						cancel()
						if got := local() - l1; got != 250*time.Millisecond {
							h.Failf("%s: a 250ms timeout fired after %v of the local clock", n, got)
						}
						c, err := w.Net().Dial("tcp", n+":1")
						if err != nil {
							continue
						}
						l2 := local()
						c.SetReadDeadline(w.Now().Add(150 * time.Millisecond))
						_, err = c.Read(make([]byte, 1))
						if got := local() - l2; err == nil || got != 150*time.Millisecond {
							h.Failf("%s: a 150ms read deadline: %v after %v of the local clock", n, err, got)
						}
						reads++
						c.Close()
					}
				})
			}
		}, nil)
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
	}
	if jumped == 0 || reads == 0 {
		t.Fatalf("vacuous: %d steps moved Now away from the local clock, %d read deadlines checked", jumped, reads)
	}
	// Without clock.step: time.UTC, as before.
	res := runSeed(1, Options{Faults: alwaysOn("host.pause"), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		h.Machine("a", func(w *dst.World) {
			if loc := w.Now().Location(); loc != time.UTC {
				h.Fail(fmt.Errorf("without clock.step Now is in %v (%p), not time.UTC", loc, loc))
			}
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}

// Verifies: [since-is-monotonic]
// Fails if: a test's own fault stepping clocks without declaring
// fault.StepsClocks doesn't fail its run (its times carry no era, so
// Since couldn't stay monotonic), or the same fault declaring it does,
// or doesn't move Now.
func TestStepNeedsDeclaring(t *testing.T) {
	stepper := func(p ...fault.Param) fault.Fault {
		return fault.Scheduled("test.stepper", fault.Every(100*time.Millisecond, 100*time.Millisecond), fault.AnyHost(),
			func(h fault.Host, inj *fault.Injection) fault.Undo {
				h.Clock().Step(time.Hour)
				return fault.Undo{}
			}, append([]fault.Param{fault.OffShare(0)}, p...)...)
	}
	run := func(f fault.Fault) (Result, time.Duration) {
		var wallMinusLocal time.Duration
		res := runSeed(1, Options{Faults: fault.Mix{}.With(f), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
			var m *Machine
			m = h.Machine("a", func(w *dst.World) {
				t0 := w.Now()
				w.Sleep(500 * time.Millisecond)
				wallMinusLocal = w.Now().Sub(t0) - 500*time.Millisecond
			})
			_ = m
		}, nil)
		return res, wallMinusLocal
	}
	if res, _ := run(stepper()); res.Err == nil || !strings.Contains(res.Err.Error(), "fault.StepsClocks") {
		t.Fatalf("an undeclared step: %v, want the run failed naming fault.StepsClocks", res.Err)
	}
	res, jump := run(stepper(fault.StepsClocks()))
	if res.Err != nil {
		t.Fatalf("a declared step failed the run: %v", res.Err)
	}
	if jump < time.Hour {
		t.Fatalf("a declared step every 100ms moved Now by %v in 500ms, want hours", jump)
	}
}
