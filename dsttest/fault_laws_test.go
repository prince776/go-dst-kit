package dsttest_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// freezer is a test's own fault: it freezes a host for an hour (the
// phase ends it first), recording when it acts and when its Undo runs,
// in the run's elapsed time (a sweep with Parallel 1).
type freezer struct {
	mu          sync.Mutex
	h           *dsttest.Harness
	acts, undos []time.Duration
}

func (fr *freezer) fault(every time.Duration) *fault.ScheduledFault {
	return fault.Scheduled("test.freeze", fault.Every(every, every), fault.AnyHost(), func(t fault.Host, inj *fault.Injection) fault.Undo {
		if !t.Freeze() {
			return fault.Undo{}
		}
		fr.mu.Lock()
		fr.acts = append(fr.acts, fr.h.Elapsed())
		fr.mu.Unlock()
		return fault.Undo{After: time.Hour, Do: func() {
			fr.mu.Lock()
			fr.undos = append(fr.undos, fr.h.Elapsed())
			fr.mu.Unlock()
			t.Thaw()
		}}
	}, fault.OffShare(0))
}

func idle(h *dsttest.Harness, names ...string) {
	for _, n := range names {
		h.Machine(n, func(w *dst.World) {
			for {
				w.Sleep(time.Millisecond)
			}
		})
	}
}

// Verifies: [faults-in-phase]
// A test's own fault (freeze a host, undone after an hour) acts only in
// the fault phase, and every Undo runs by its end: over 10 seeds, every
// act is inside the fault phase (after setup, before its end), there are
// as many Undos as acts, each at the phase's end at the latest, and no
// host is frozen in the recovery phase. Fails if an act falls outside the
// phase, an Undo is missing or late, or (against vacuity) nothing acts.
func TestFaultsInPhase(t *testing.T) {
	const phase = 500 * time.Millisecond
	fr := &freezer{}
	o := dsttest.Options{Seeds: 10, Parallel: 1, FaultPhase: phase, RecoveryPhase: 200 * time.Millisecond, DeterminismChecks: -1,
		Faults: fault.Mix{}.With(fr.fault(50 * time.Millisecond))}
	acts := 0
	rep := dsttest.Sweep(o, func(h *dsttest.Harness) {
		fr.h, fr.acts, fr.undos = h, nil, nil
		idle(h, "a", "b")
		h.Always("nothing frozen after the fault phase", func() error {
			for _, m := range h.Machines() {
				if h.Phase() >= dsttest.Recovery && m.Paused() {
					return fmt.Errorf("%s is frozen in phase %v", m.Name(), h.Phase())
				}
			}
			return nil
		})
		h.Final("acts and undos in the phase", func(*dst.World) error {
			acts += len(fr.acts)
			for _, a := range fr.acts {
				if a < 0 || a >= phase {
					return fmt.Errorf("an act at %v, outside the fault phase [0, %v)", a, phase)
				}
			}
			if len(fr.undos) != len(fr.acts) {
				return fmt.Errorf("%d acts, %d undos", len(fr.acts), len(fr.undos))
			}
			for _, u := range fr.undos {
				if u > phase {
					return fmt.Errorf("an undo at %v, after the fault phase's end %v", u, phase)
				}
			}
			return nil
		})
	})
	if !rep.OK() {
		t.Fatalf("%v", rep.Failed[0].Err)
	}
	if acts == 0 {
		t.Fatal("vacuous: the fault never acted")
	}
}

// Verifies: [faults-numbered]
// Every injection of a test's own fault is numbered, marked and logged:
// Result.FaultLog has one entry per act, its class the fault's name, its
// number rising, each with an event line in the log; the marker "fault:
// test.freeze" counts them; and the report's fault line has the fault
// with its settings. Fails if an act has no entry, the marker
// miscounts, or the line leaves it out.
func TestFaultsNumbered(t *testing.T) {
	fr := &freezer{}
	o := dsttest.Options{Seeds: 1, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1,
		Faults: fault.Mix{}.With(fr.fault(20 * time.Millisecond))}
	for seed := uint64(1); seed <= 5; seed++ {
		var log []string
		r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
			fr.h, fr.acts = h, nil
			idle(h, "a", "b", "c")
		}, func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		if len(fr.acts) == 0 || len(r.FaultLog) != len(fr.acts) {
			t.Fatalf("seed %d: %d acts, %d FaultLog entries", seed, len(fr.acts), len(r.FaultLog))
		}
		for i, e := range r.FaultLog {
			if e.Class != "test.freeze" || i > 0 && e.N <= r.FaultLog[i-1].N || e.At != fr.acts[i] {
				t.Fatalf("seed %d: FaultLog entry %+v (act at %v)", seed, e, fr.acts[i])
			}
			line := fmt.Sprintf("nemesis: fault event %d at %v: test.freeze", e.N, e.At)
			if !slices.ContainsFunc(log, func(l string) bool { return strings.HasSuffix(l, line) }) {
				t.Fatalf("seed %d: no log line %q", seed, line)
			}
		}
		if n := r.Coverage["fault: test.freeze"]; n != len(fr.acts) {
			t.Fatalf("seed %d: the marker counts %d of %d acts", seed, n, len(fr.acts))
		}
		if !slices.ContainsFunc(r.Faults, func(f dsttest.FaultState) bool {
			return f.Name == "test.freeze" && f.On && strings.Contains(f.Settings, "every ~20ms")
		}) {
			t.Fatalf("seed %d: the report's faults %+v leave test.freeze out", seed, r.Faults)
		}
	}
}

// Verifies: [swarm-turns-off]
// Over 60 seeds of AllFaults and the opt-in faults, every enabled fault is
// on in some seeds and off in others (disk.corrupt, declared OffShare 0,
// in every one); the report line names exactly the
// faults on, each with its settings, then how many are off. Fails if a
// fault is always on or always off, or the line misreports a run.
func TestSwarmTurnsEachOff(t *testing.T) {
	o := dsttest.Options{Faults: dsttest.AllFaults.Enable("host.lose", "host.mass-restart", "disk.corrupt", "process.kill"),
		FaultPhase: 100 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	on, off := map[string]int{}, map[string]int{}
	for seed := uint64(1); seed <= 60; seed++ {
		r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
			h.OnLoss(func(*dsttest.Machine) bool { return false }, nil)
			idle(h, "a")
		}, nil)
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		nOff := 0
		for _, f := range r.Faults {
			if f.On {
				on[f.Name]++
			} else {
				off[f.Name]++
				nOff++
			}
		}
		line := r.FaultsLine()
		for _, f := range r.Faults {
			if strings.Contains(line, f.Name+" (") != f.On || f.On && !strings.Contains(line, f.Name+" ("+f.Settings+")") {
				t.Fatalf("seed %d: the line %q misreports %+v", seed, line, f)
			}
		}
		if nOff > 0 && !strings.HasSuffix(line, fmt.Sprintf("; %d off", nOff)) && line != fmt.Sprintf("all %d off", nOff) {
			t.Fatalf("seed %d: the line %q doesn't end with %d off", seed, line, nOff)
		}
	}
	if len(on)+len(off) < 25 {
		t.Fatalf("only %d faults reported", len(on)+len(off))
	}
	names := map[string]bool{}
	for k := range on {
		names[k] = true
	}
	for k := range off {
		names[k] = true
	}
	for n := range names {
		if n == "disk.corrupt" { // declared OffShare(0): on whenever enabled, as before
			if off[n] > 0 {
				t.Errorf("disk.corrupt off in %d seeds", off[n])
			}
			continue
		}
		if on[n] == 0 || off[n] == 0 {
			t.Errorf("%s: on in %d seeds, off in %d", n, on[n], off[n])
		}
	}
}

// Verifies: [set-off-override]
// Set and Off override the declarations, in the runner: Set(OffShare(0))
// keeps a fault on in every seed, Set of its Lasting shows in its
// settings, Off removes it from the run. Fails if a seed has the fault
// off despite the Set, the settings don't change, or Off leaves it in.
func TestSetOffOverride(t *testing.T) {
	run := func(seed uint64, m fault.Mix) dsttest.Result {
		return dsttest.RunSeed(seed, dsttest.Options{Faults: m, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1},
			func(h *dsttest.Harness) { idle(h, "a") }, nil)
	}
	state := func(r dsttest.Result, name string) (dsttest.FaultState, bool) {
		i := slices.IndexFunc(r.Faults, func(f dsttest.FaultState) bool { return f.Name == name })
		if i < 0 {
			return dsttest.FaultState{}, false
		}
		return r.Faults[i], true
	}
	for seed := uint64(1); seed <= 30; seed++ {
		r := run(seed, dsttest.AllFaults.Set("host.pause", fault.OffShare(0), fault.Lasting(7*time.Millisecond, 7*time.Millisecond)))
		if st, ok := state(r, "host.pause"); !ok || !st.On || !strings.Contains(st.Settings, "for ~7ms") {
			t.Fatalf("seed %d: host.pause %+v, want on with Lasting 7ms", seed, st)
		}
		if _, ok := state(run(seed, dsttest.AllFaults.Off("host.pause")), "host.pause"); ok {
			t.Fatalf("seed %d: Off left host.pause in the run", seed)
		}
	}
	if r := run(1, dsttest.AllFaults.Set("no.such.fault", fault.OffShare(0))); r.Err == nil || !strings.Contains(r.Err.Error(), "no.such.fault") {
		t.Fatalf("a Set naming no fault ran: %v", r.Err)
	}
}

// Verifies: [happens-gated]
// A device's Happens is true only for a fault that is enabled and on, and
// only in the fault phase: a disk wrapper asking a test's own per-call
// fault (always on, at a rate of 1) on every Write gets true in the fault
// phase and false in recovery; with the fault not enabled, or turned off
// (OffShare 1), always false; on a NeverCrash machine, false for a fault
// that AvoidsSpared (true for one that doesn't); a property always on
// holds the whole run.
// Fails on any other answer, or (against vacuity) if no write asks.
func TestHappensGated(t *testing.T) {
	call := fault.PerCall("test.call", fault.Chance(1, 1), fault.OffShare(0))
	prop := fault.Property("test.prop", fault.Chance(1, 1), fault.OffShare(0))
	run := func(m fault.Mix) map[string]map[dsttest.Phase]int {
		got := map[string]map[dsttest.Phase]int{}
		note := func(what string, ph dsttest.Phase) {
			if got[what] == nil {
				got[what] = map[dsttest.Phase]int{}
			}
			got[what][ph]++
		}
		rep := dsttest.Sweep(dsttest.Options{Seeds: 3, Parallel: 1, Faults: m, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1},
			func(h *dsttest.Harness) {
				var env sim.Env
				h.Machine("a", func(w *dst.World) {
					for {
						note(fmt.Sprintf("happens %v", env.Happens(call)), h.Phase())
						_, has := env.Has(prop, "")
						note(fmt.Sprintf("has %v", has), h.Phase())
						w.Sleep(time.Millisecond)
					}
				}, dsttest.WithDisk(func(e sim.Env) device.Disk { env = e; return dsttest.DefaultDisk(e) }))
			})
		if !rep.OK() {
			t.Fatal(rep.Failed[0].Err)
		}
		return got
	}
	on := run(fault.Mix{}.With(call, prop))
	if on["happens true"][dsttest.Faulty] == 0 || on["happens true"][dsttest.Recovery] > 0 || on["happens false"][dsttest.Faulty] > 0 || on["happens false"][dsttest.Recovery] == 0 {
		t.Errorf("enabled, on: %v", on)
	}
	if on["has false"] != nil || on["has true"][dsttest.Recovery] == 0 {
		t.Errorf("a property always on: %v", on)
	}
	// On a NeverCrash machine: a fault that AvoidsSpared never happens,
	// one that doesn't does.
	spared := func(f fault.Fault) (yes, no int) { // the Mix's call, asked by its name
		rep := dsttest.Sweep(dsttest.Options{Seeds: 2, Parallel: 1, Faults: fault.Mix{}.With(f), FaultPhase: 50 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1},
			func(h *dsttest.Harness) {
				var env sim.Env
				h.Machine("a", func(w *dst.World) {
					for {
						if env.Happens(call) {
							yes++
						} else if h.Phase() == dsttest.Faulty {
							no++
						}
						w.Sleep(time.Millisecond)
					}
				}, dsttest.NeverCrash, dsttest.WithDisk(func(e sim.Env) device.Disk { env = e; return dsttest.DefaultDisk(e) }))
			})
		if !rep.OK() {
			t.Fatal(rep.Failed[0].Err)
		}
		return
	}
	if yes, no := spared(call.With(fault.AvoidsSpared())); yes > 0 || no == 0 {
		t.Errorf("AvoidsSpared on a NeverCrash machine: happened %d times (asked %d)", yes, no)
	}
	if yes, _ := spared(call); yes == 0 {
		t.Errorf("without AvoidsSpared, a NeverCrash machine's device never got the fault")
	}
	for name, m := range map[string]fault.Mix{"not enabled": {}, "off": fault.Mix{}.With(call.With(fault.OffShare(1)), prop.With(fault.OffShare(1)))} {
		if got := run(m); got["happens true"] != nil || got["has true"] != nil || got["happens false"] == nil {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Verifies: [fork-strike]
// A strike can fire any scheduled fault that is on, a test's own too: one
// whose schedule never comes in the run (every hour) acts within
// strikePoll of a strike fork, and never without the strike. Fails if
// not.
func TestStrikeFiresAnyScheduledFault(t *testing.T) {
	fr := &freezer{}
	o := dsttest.Options{FaultPhase: 500 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1,
		Faults: fault.Mix{}.With(fr.fault(time.Hour))}
	for _, strike := range []bool{false, true} {
		for seed := uint64(1); seed <= 5; seed++ {
			var forkAt time.Duration
			p := dsttest.Path{Seed: seed, Forks: []dsttest.Fork{{Marker: "half way", N: 1, Seed: 9, Strike: strike}}}
			r := dsttest.RunPath(p, o, func(h *dsttest.Harness) {
				fr.h, fr.acts = h, nil
				idle(h, "a", "b")
				h.Go(func(w *dst.World) {
					w.Sleep(200 * time.Millisecond)
					forkAt = h.Elapsed()
					h.Sometimes("half way")
				})
			}, nil)
			if r.Err != nil {
				t.Fatal(r.Err)
			}
			switch {
			case !strike && len(fr.acts) > 0:
				t.Fatalf("seed %d: without a strike, the hourly fault acted at %v", seed, fr.acts)
			case strike && (len(fr.acts) != 1 || fr.acts[0] < forkAt || fr.acts[0] > forkAt+10*time.Millisecond):
				t.Fatalf("seed %d: a strike at %v: acts %v, want one within 10ms", seed, forkAt, fr.acts)
			}
		}
	}
}

// Verifies: [no-special-access]
// A built-in fault has nothing a test's own lacks: host.pause and
// link.cut-one-way declared again here, with package fault's API alone and the
// same names, replacing the built-ins (Mix.With), run exactly as the
// built-ins do (the same fingerprint and steps, 10 seeds). Fails if the
// runner treats a built-in differently from its copy.
func TestBuiltinCopyRunsTheSame(t *testing.T) {
	pause := fault.Scheduled("host.pause", fault.Every(500*time.Millisecond, 4500*time.Millisecond),
		fault.AnyHost().Where(func(h fault.Host) bool { return !h.Paused() }),
		func(h fault.Host, inj *fault.Injection) fault.Undo {
			if !h.Freeze() {
				return fault.Undo{}
			}
			return inj.For(h.Thaw)
		}, fault.Lasting(10*time.Millisecond, 1995262*time.Microsecond))
	cut := fault.Scheduled("link.cut-one-way", fault.Every(500*time.Millisecond, 4500*time.Millisecond), fault.SplitOneWay(),
		func(l fault.Link, inj *fault.Injection) fault.Undo {
			if !l.Cut() {
				return fault.Undo{}
			}
			return inj.For(l.Heal)
		}, fault.Lasting(10*time.Millisecond, 3010*time.Millisecond).Uniform())
	o := dsttest.Options{FaultPhase: 3 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	differ := 0
	for seed := uint64(1); seed <= 10; seed++ {
		o.Faults = fault.Enable("host.pause", "link.cut-one-way")
		a := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) { idle(h, "a", "b", "c") }, nil)
		o.Faults = fault.Mix{}.With(pause, cut)
		b := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) { idle(h, "a", "b", "c") }, nil)
		if a.Fingerprint != b.Fingerprint || a.Steps != b.Steps || a.FaultsLine() != b.FaultsLine() {
			t.Fatalf("seed %d: the built-ins ran %x/%d (%s), their copies %x/%d (%s)", seed, a.Fingerprint, a.Steps, a.FaultsLine(), b.Fingerprint, b.Steps, b.FaultsLine())
		}
		if a.FaultEvents > 0 {
			differ++
		}
	}
	if differ == 0 {
		t.Fatal("vacuous: no seed injected anything")
	}
}
