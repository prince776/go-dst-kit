package dsttest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/sim"
)

func spin(w *dst.World) {
	for {
		w.Sleep(time.Millisecond)
	}
}

var quiet = Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}

func runOK(t *testing.T, o Options, setup func(h *Harness)) Result {
	t.Helper()
	r := runSeed(1, o, setup, nil)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	return r
}

// Verifies: [host-pause-holds]
// A sidecar paused by process.pause, then its host frozen and thawed:
// the sidecar stays paused, and the main process runs. While the host is
// frozen, the sidecar's pause, kill and termination are refused. A
// sidecar killed before the freeze and restarted during it starts
// frozen, and runs once the host thaws. Fails if a thaw resumes what it
// didn't pause, a process action goes through on a frozen host, a
// process restarted then runs, or (against vacuity) the freeze or the
// first pause is refused.
func TestHostPauseHolds(t *testing.T) {
	var bad []string
	runOK(t, quiet, func(h *Harness) {
		b := h.Host("b", spin)
		side := h.Process(b, "side", spin)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			if !(procT{side}).Pause() || !(hostT{b}).Pause() {
				bad = append(bad, "the pause or the freeze was refused")
				return
			}
			if (procT{side}).Kill() || (procT{side}).Terminate(time.Second) {
				bad = append(bad, "a process of a frozen host was killed or terminated")
			}
			(hostT{b}).Resume()
			if !side.Paused() || b.procs[0].Paused() {
				bad = append(bad, fmt.Sprintf("after the thaw: sidecar paused %v, main paused %v", side.Paused(), b.procs[0].Paused()))
			}
			(procT{side}).Resume()
			if side.Paused() {
				bad = append(bad, "process.pause's Resume left the sidecar paused")
			}
			// Killed, then the host frozen, then restarted.
			if !(procT{side}).Kill() || !(hostT{b}).Pause() {
				bad = append(bad, "the kill or the second freeze was refused")
				return
			}
			if (procT{side}).Pause() {
				bad = append(bad, "a process of a frozen host was paused on its own")
			}
			(procT{side}).Restart()
			if side.Dead() || !side.Paused() {
				bad = append(bad, fmt.Sprintf("restarted on a frozen host: dead %v, paused %v", side.Dead(), side.Paused()))
			}
			(hostT{b}).Resume()
			if side.Paused() || b.Paused() {
				bad = append(bad, "the thaw didn't resume the process restarted under it")
			}
		})
	})
	if len(bad) > 0 {
		t.Fatal(strings.Join(bad, "\n"))
	}
}

// Verifies: [host-pause-holds]
// A host's main process told to terminate with a grace of 20ms, the host
// frozen before the grace ends (so the process is killed inside the
// freeze), then the freeze ended as a fault ends it, and the process
// started again: the host's devices must have heard the thaw (the
// network no longer sees it frozen) and the process must run and reach
// the network. Then the same with the process started again inside the
// freeze: it must stay paused until the thaw. Fails if a freeze whose
// main process died never ends (the host stays frozen to the network
// for the rest of the run, as it did), or a main process started on a
// frozen host runs.
func TestFreezeEndsWithoutItsMainProcess(t *testing.T) {
	var bad []string
	served := 0
	runOK(t, quiet, func(h *Harness) {
		b := h.Host("b", func(w *dst.World) {
			// It hears SIGTERM and carries on, so the grace period's
			// end kills it.
			_, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
			defer stop()
			ln, err := w.Net().Listen("tcp", "b:1")
			if err != nil {
				return
			}
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				served++
				c.Close()
			}
		})
		dial := func(w *dst.World) error {
			ctx, cancel := dst.WithTimeout(w, context.Background(), 200*time.Millisecond)
			defer cancel()
			c, err := w.Net().DialContext(ctx, "tcp", "b:1")
			if err == nil {
				c.Close()
			}
			return err
		}
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			for round, restartInside := range []bool{false, true} {
				if !(procT{b.procs[0]}).Terminate(20*time.Millisecond) || !(hostT{b}).Pause() {
					bad = append(bad, fmt.Sprintf("round %d: the termination or the freeze was refused", round))
					return
				}
				w.Sleep(50 * time.Millisecond) // the grace period ends inside the freeze
				if !b.m.Dead() || !b.m.Frozen {
					bad = append(bad, fmt.Sprintf("round %d: in the freeze: main dead %v, the machine frozen %v; want both", round, b.m.Dead(), b.m.Frozen))
				}
				if restartInside {
					(hostT{b}).PowerOn()
					w.Sleep(20 * time.Millisecond)
					if !b.procs[0].Paused() || !b.m.Frozen {
						bad = append(bad, "the main process started on a frozen host isn't held by the freeze")
					}
				}
				(hostT{b}).Resume() // as host.pause's end does
				if b.m.Frozen || b.frozen {
					bad = append(bad, fmt.Sprintf("round %d: after the thaw the host is still frozen (machine %v, host %v)", round, b.m.Frozen, b.frozen))
				}
				if !restartInside {
					(hostT{b}).PowerOn()
				}
				w.Sleep(20 * time.Millisecond)
				before := served
				if err := dial(w); err != nil || served == before {
					bad = append(bad, fmt.Sprintf("round %d: after the thaw and the restart, a dial to the host: %v, served %d more", round, err, served-before))
				}
			}
		})
	})
	if len(bad) > 0 {
		t.Fatal(strings.Join(bad, "\n"))
	}
}

// Verifies: [timeline-is-faithful]
// A sidecar killed by a fault (and restarted), then paused and resumed:
// the timeline has a Down entry naming the fault and a Paused entry,
// both on "b/side", and Quiet("b") isn't true across them. Fails if a
// sidecar's spans are missing, on the host's target, or not tagged.
func TestSidecarOnTimeline(t *testing.T) {
	var tl Timeline
	var quietB bool
	runOK(t, quiet, func(h *Harness) {
		b := h.Host("b", spin)
		side := h.Process(b, "side", spin)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			h.inject.As(injector.Cause{Fault: "process.kill", N: 1}, func() { (procT{side}).Kill() })
			w.Sleep(300 * time.Millisecond)
			(procT{side}).Restart()
			(procT{side}).Pause()
			w.Sleep(100 * time.Millisecond)
			(procT{side}).Resume()
		})
		h.Final("tl", func(w *dst.World) error { tl = h.Timeline(); return nil })
	})
	var down, paused bool
	for _, e := range tl {
		if e.Target == "b/side" && e.What == Down && e.Fault == "process.kill" && e.N == 1 {
			down = true
			// Quiet(b) has no window across the sidecar's downtime.
			for _, q := range tl.Quiet(e.From.Add(-time.Millisecond), e.To.Add(time.Millisecond), "b") {
				if !q.From.After(e.From) && !q.To.Before(e.To) {
					quietB = true
				}
			}
		}
		if e.Target == "b/side" && e.What == Paused {
			paused = true
		}
	}
	if !down || !paused || quietB {
		t.Fatalf("sidecar on the timeline: tagged Down %v, Paused %v; Quiet(b) %v\n%v", down, paused, quietB, tl)
	}
}

// Verifies: [mass-restart]
// Verifies: [recovery-phase]
// host.mass-restart in kill mode (Level 1) on three hosts each with a
// sidecar, over 6 seeds: each sidecar the event kills comes back with its
// host's main process (its Down entry, of the same event, ends when the
// main process's does), and in the final checks every sidecar runs.
// Fails if a kill event leaves a sidecar for the recovery phase to
// restart, or down at the end, or (against vacuity) no event kills one.
func TestMassRestartSidecars(t *testing.T) {
	fired, sidecars := 0, 0
	for seed := uint64(1); seed <= 6; seed++ {
		r := runSeed(seed, Options{
			Faults:     fault.Enable("host.mass-restart").Set("host.mass-restart", fault.Level(1, 1), fault.OffShare(0)),
			FaultPhase: 20 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1,
		}, func(h *Harness) {
			h.Final("timeline", func(w *dst.World) error {
				tl := h.Timeline()
				for _, e := range tl {
					host, ok := strings.CutSuffix(e.Target, "/side")
					if !ok || e.What != Down || e.Fault != "host.mass-restart" {
						continue
					}
					sidecars++
					back := false
					for _, m := range tl {
						if m.Target == host && m.What == Down && m.N == e.N && m.To.Equal(e.To) {
							back = true
						}
					}
					if !back {
						return fmt.Errorf("%s killed by event %d didn't come back with its host's main process", e.Target, e.N)
					}
				}
				return nil
			})
			for _, n := range []string{"a", "b", "c"} {
				side := h.Process(h.Host(n, spin), "side", spin)
				h.Final("sidecar back "+n, func(w *dst.World) error {
					if side.Dead() || side.Paused() {
						return fmt.Errorf("%s down in the final check", side.Name())
					}
					return nil
				})
			}
		}, nil)
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
		fired += r.Coverage["fault: host.mass-restart"]
	}
	if fired == 0 || sidecars == 0 {
		t.Fatalf("host.mass-restart fired %d times, killed %d sidecars", fired, sidecars)
	}
}

// Verifies: [recovery-phase]
// The test's own kill of one sidecar and pause of another, in the fault
// phase, never undone: both run in the final check. Fails if recovery
// leaves a sidecar dead or paused; or (against vacuity) the kill and the
// pause didn't take, so there was nothing to recover.
func TestRecoveryEveryProcess(t *testing.T) {
	var s1, s2 *Process
	runOK(t, quiet, func(h *Harness) {
		b := h.Host("b", spin)
		s1, s2 = h.Process(b, "s1", spin), h.Process(b, "s2", spin)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			s1.Kill()
			s2.Pause()
			if !s1.Dead() || !s2.Paused() {
				h.Failf("in the fault phase: s1 dead %v, s2 paused %v, want both", s1.Dead(), s2.Paused())
			}
		})
		h.Final("back", func(w *dst.World) error {
			if s1.Dead() || s2.Paused() {
				return fmt.Errorf("s1 dead %v, s2 paused %v", s1.Dead(), s2.Paused())
			}
			return nil
		})
	})
}

// Verifies: [cut-owners]
// A fault cuts a>b, the test partitions a from b, the fault heals: a>b
// stays cut; the test's Heal then lifts it. Fails if the fault's heal
// lifts the test's partition, or Heal leaves it cut.
func TestCutOwners(t *testing.T) {
	var afterFault, afterHeal bool
	runOK(t, quiet, func(h *Harness) {
		h.Host("a", spin)
		h.Host("b", spin)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			l := linkT{h, "a", "b"}
			l.Cut()
			h.Partition([]string{"a"}, []string{"b"})
			l.Heal()
			afterFault = h.blocked("a", "b")
			h.Heal()
			afterHeal = h.blocked("a", "b")
		})
	})
	if !afterFault || afterHeal {
		t.Fatalf("cut after the fault's heal %v (want true), after Heal %v (want false)", afterFault, afterHeal)
	}
}

// Verifies: [capability-walk]
// With a fault that power-cycles hosts: an AtBoot fault, a Together with
// an AtBoot schedule, a Then whose first part is AtBoot, and link.cut Set
// to AtBoot all fire. Fails if any composite or wrapped triggered fault
// never fires, or (against vacuity) the plain AtBoot fault doesn't.
func TestTriggeredComposites(t *testing.T) {
	hits := map[string]int{}
	mk := func(name string, when fault.Schedule) *fault.ScheduledFault {
		return fault.Scheduled(name, when, fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
			hits[name]++
			return fault.Undo{}
		}, fault.OffShare(0))
	}
	crash := fault.Scheduled("crash", fault.Every(100*time.Millisecond, 100*time.Millisecond), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		if !h.PowerOff() {
			return fault.Undo{}
		}
		return fault.Undo{After: 20 * time.Millisecond, Do: h.PowerOn}
	}, fault.OffShare(0))
	mix := fault.Enable("link.cut").With(crash,
		fault.Together("tog", fault.AtBoot(), mk("tog.part", fault.Every(time.Hour, time.Hour))),
		fault.Then("then", mk("then.first", fault.AtBoot()), time.Millisecond, mk("then.second", fault.Every(time.Hour, time.Hour))),
		mk("plain", fault.AtBoot())).
		Set("tog", fault.OffShare(0)).Set("link.cut", fault.AtBoot(), fault.OffShare(0))
	r := runOK(t, Options{Faults: mix, FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		h.Host("a", spin)
		h.Host("b", spin)
	})
	if hits["plain"] == 0 || hits["tog.part"] == 0 || hits["then.first"] == 0 || hits["then.second"] == 0 || r.Coverage["fault: link.cut"] == 0 {
		t.Fatalf("AtBoot hits %v, link.cut %d; faults: %s", hits, r.Coverage["fault: link.cut"], r.FaultsLine())
	}
}

// Verifies: [faults-in-phase]
// A Then whose second part is due an hour after its first, the first
// near the phase's end: the second part is never injected. Fails if it
// is (at the phase's end), or (against vacuity) the first never fires.
func TestThenInPhase(t *testing.T) {
	var first, second int
	f1 := fault.Scheduled("first", fault.Once(900*time.Millisecond, 901*time.Millisecond), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		first++
		return fault.Undo{}
	}, fault.OffShare(0))
	f2 := fault.Scheduled("second", fault.Every(time.Hour, time.Hour), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		second++
		return fault.Undo{}
	}, fault.OffShare(0))
	runOK(t, Options{Faults: fault.Mix{}.With(fault.Then("then", f1, time.Hour, f2)), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		h.Host("a", spin)
	})
	if first == 0 || second != 0 {
		t.Fatalf("first part %d times, second %d (want 0)", first, second)
	}
}

// propWrap is a test's own fault wrapping a Property's declaration.
type propWrap struct{ *fault.PropertyFault }

func (p propWrap) ForRun(s *rand.Rand, run fault.Run) fault.Injector {
	in := p.PropertyFault.ForRun(s, run)
	if in == nil {
		return nil
	}
	return injWrap{in}
}

type injWrap struct{ fault.Injector }

func (w injWrap) Unwrap() fault.Injector { return w.Injector }

type probe struct{ env sim.Env }

// Verifies: [property-by-injector]
// A Property at share 1, declared through a wrapper whose Injector wraps
// the property's: a device's Has holds for it. Fails if the wrapped
// property never holds, or (against vacuity) it isn't on.
func TestWrappedPropertyHolds(t *testing.T) {
	p := fault.Property("my.prop", fault.Chance(1, 1), fault.OffShare(0))
	var on, has bool
	runOK(t, Options{Faults: fault.Mix{}.With(propWrap{p}), FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		h.Host("a", spin, Device("probe", func(env sim.Env) *probe { return &probe{env: env} }))
		h.Go(func(w *dst.World) {
			pr := dst.Device[*probe](h.Hosts()[0].World(), "probe")
			on = pr.env.On(p)
			_, has = pr.env.Has(p, "k")
		})
	})
	if !on || !has {
		t.Fatalf("wrapped property: on %v, holds %v", on, has)
	}
}

// Verifies: [set-off-override]
// host.mass-restart honours Set(OffShare(1)) (off) and Set(Level); a Set
// of Every on it, or of a Schedule on a property, fails the run naming
// the param; a Cap on a Together caps its parts' sizes. Fails if one of
// those Sets is ignored or panics, or (against vacuity) the Together
// never injects.
func TestSetHonoured(t *testing.T) {
	r := runOK(t, Options{Faults: fault.Enable("host.mass-restart").Set("host.mass-restart", fault.OffShare(1), fault.Level(1, 1)),
		FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) { h.Host("a", spin) })
	for _, f := range r.Faults {
		if f.Name == "host.mass-restart" && f.On {
			t.Fatalf("host.mass-restart on with OffShare(1): %s", r.FaultsLine())
		}
	}
	for _, mix := range []fault.Mix{
		fault.Enable("host.mass-restart").Set("host.mass-restart", fault.Every(time.Second, time.Second)),
		fault.Mix{}.With(fault.Property("my.prop", fault.Chance(1, 1))).Set("my.prop", fault.Every(time.Second, time.Second)),
	} {
		r := runSeed(1, Options{Faults: mix, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1},
			func(h *Harness) { h.Host("a", spin) }, nil)
		if r.Err == nil || !strings.Contains(r.Err.Error(), "has no schedule to set") {
			t.Fatalf("a Set the fault can't honour: err %v", r.Err)
		}
	}
	var sizes []time.Duration
	part := fault.Scheduled("part", fault.Every(time.Hour, time.Hour), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		sizes = append(sizes, inj.Size())
		return fault.Undo{}
	}, fault.Size(time.Second, time.Second).PerEvent(fault.Fixed()), fault.OffShare(0))
	tog := fault.Together("tog", fault.Every(50*time.Millisecond, 50*time.Millisecond), part)
	runOK(t, Options{Faults: fault.Mix{}.With(tog).Set("tog", fault.OffShare(0)).Limit(fault.Cap("tog", time.Millisecond)),
		FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) { h.Host("a", spin) })
	if len(sizes) == 0 {
		t.Fatal("the Together never injected")
	}
	for _, s := range sizes {
		if s > time.Millisecond {
			t.Fatalf("Cap(tog, 1ms): a part's size %v", s)
		}
	}
}

type brown struct {
	env sim.Env
	f   *fault.CallFault
}

// Verifies: [never-crash]
// A device that CrashSelf()s whenever its per-call fault (rate 1)
// happens, on a NeverCrash host, and a device on another host that
// CrashSelf()s on every call of the recovery phase: neither host ever
// goes down. Fails if a CrashSelf takes either down, or (against
// vacuity) the per-call fault never happens.
func TestCrashSelfRefused(t *testing.T) {
	f := fault.PerCall("my.brownout", fault.Chance(1, 1), fault.OffShare(0))
	var downs, happened int
	runOK(t, Options{Faults: fault.Mix{}.With(f), FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		mk := Device("brown", func(env sim.Env) *brown { return &brown{env: env, f: f} })
		spared := h.Host("spared", func(w *dst.World) {
			b := dst.Device[*brown](w, "brown")
			for {
				if b.env.Happens(b.f) {
					happened++
					b.env.CrashSelf()
				}
				w.Sleep(time.Millisecond)
			}
		}, NeverCrash(), mk)
		late := h.Host("late", func(w *dst.World) {
			b := dst.Device[*brown](w, "brown")
			for {
				if h.Phase() == Recovery {
					b.env.CrashSelf()
				}
				w.Sleep(time.Millisecond)
			}
		}, mk)
		h.Always("never down", func() error {
			if spared.Dead() || late.Dead() {
				downs++
			}
			return nil
		})
	})
	if downs > 0 || happened == 0 {
		t.Fatalf("down %d times; the per-call fault happened %d times", downs, happened)
	}
}

// Verifies: [limits-hold]
// With MaxDown(0): a fault's kill of a sidecar goes through, and of a
// main process is refused; a service host powers off. Fails if MaxDown
// limits a sidecar or a service, or (against vacuity) doesn't limit the
// main process.
func TestMaxDownMainProcess(t *testing.T) {
	var side, main, svc bool
	runOK(t, Options{Faults: fault.Mix{}.Limit(fault.MaxDown(0)), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		b := h.Host("b", spin)
		s := h.Process(b, "side", spin)
		v := h.Service("svc", spin)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			side = (procT{s}).Kill()
			main = (procT{b.procs[0]}).Kill()
			svc = (hostT{v}).PowerOff()
		})
	})
	if !side || main || !svc {
		t.Fatalf("under MaxDown(0): sidecar kill %v (want true), main kill %v (want false), service off %v (want true)", side, main, svc)
	}
}

// Verifies: [at-boot-is-power-on]
// An AtBoot fault; the test kills and restarts host a's main process,
// then powers host b off and on: the fault fires on b's boot alone.
// Fails if a process restart fires it, or a power-on doesn't.
func TestAtBootIsPowerOn(t *testing.T) {
	var on []string
	boot := fault.Scheduled("boot", fault.AtBoot(), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		on = append(on, h.Name())
		return fault.Undo{}
	}, fault.OffShare(0))
	runOK(t, Options{Faults: fault.Mix{}.With(boot), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		a, b := h.Host("a", spin), h.Host("b", spin)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			a.Kill()
			a.PowerOn()
			b.PowerOff()
			b.PowerOn()
		})
	})
	if len(on) != 1 || on[0] != "b" {
		t.Fatalf("AtBoot fired on %v, want b's power-on alone", on)
	}
}

// Verifies: [nested-injection]
// A fault powers a host off and on in one injection; the power-on boots
// it, firing an AtBoot fault that skips. The outer fault is an injection
// (in the FaultLog), the inner a logged skip. Fails if the inner skip
// makes the outer one a skip too, or (against vacuity) the inner never
// fires.
func TestNestedInjection(t *testing.T) {
	cycle := fault.Scheduled("cycle", fault.Once(100*time.Millisecond, 101*time.Millisecond), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		if h.PowerOff() {
			h.PowerOn()
		}
		return fault.Undo{}
	}, fault.OffShare(0))
	inner := 0
	skip := fault.Scheduled("skip", fault.AtBoot(), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
		inner++
		inj.Skip("busy")
		return fault.Undo{}
	}, fault.OffShare(0))
	r := runOK(t, Options{Faults: fault.Mix{}.With(cycle, skip), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		h.Host("a", spin)
	})
	if inner == 0 || r.Coverage["fault: cycle"] != 1 || r.Coverage["fault: skip"] != 0 {
		t.Fatalf("inner turns %d; markers: cycle %d (want 1), skip %d (want 0)", inner, r.Coverage["fault: cycle"], r.Coverage["fault: skip"])
	}
}

// Verifies: [skip-is-a-refusal]
// disk.corrupt on hosts that never write a file: every turn finds nothing
// to corrupt and is logged skipped; none is in the FaultLog or counted.
// Fails if a turn that corrupted nothing is an injection, or (against
// vacuity) no turn is skipped.
func TestCorruptNothingSkips(t *testing.T) {
	var log []string
	r := runSeed(1, Options{Faults: fault.Enable("disk.corrupt").Set("disk.corrupt", fault.OffShare(0)), FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1},
		func(h *Harness) { h.Host("a", spin); h.Host("b", spin) },
		func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	skipped := 0
	for _, l := range log {
		if strings.HasSuffix(l, "disk.corrupt: skipped (nothing to corrupt)") {
			skipped++
		}
	}
	if skipped == 0 || len(r.FaultLog) != 0 || r.Coverage["fault: disk.corrupt"] != 0 {
		t.Fatalf("%d skipped, %d in the FaultLog, marker %d", skipped, len(r.FaultLog), r.Coverage["fault: disk.corrupt"])
	}
}
