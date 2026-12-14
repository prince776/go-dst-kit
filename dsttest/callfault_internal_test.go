package dsttest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// flaky is a user-written device with a per-call fault of its own: its
// host asks Happens every millisecond, whatever the answers were, and
// logs an effect line on a yes (the effect draws nothing and moves no
// goroutine, so a run with one answer changed is otherwise the same).
type flaky struct{ env sim.Env }

var flakyFault = fault.PerCall("my.flaky", fault.Chance(0.05, 0.05), fault.OffShare(0))

// callFaultRun runs path p of the call-fault fixture: hosts a and b, each
// with a flaky device, and host pauses (a scheduled fault) on; it returns
// the result, the log, and each host's Happens answers in order.
func callFaultRun(p Path) (Result, []string, map[string][]bool) {
	o := Options{Faults: alwaysOn("host.pause").With(flakyFault), FaultPhase: 5 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	answers := map[string][]bool{}
	var log []string
	r := RunPath(p, o, func(h *Harness) {
		for _, n := range []string{"a", "b"} {
			h.Host(n, func(w *dst.World) {
				d := dst.Device[*flaky](w, "flaky")
				for {
					yes := d.env.Happens(flakyFault)
					answers[n] = append(answers[n], yes)
					if yes {
						h.Logf("flaky effect on %s", n)
					}
					w.Sleep(time.Millisecond)
				}
			}, Device("flaky", func(env sim.Env) *flaky { return &flaky{env: env} }))
		}
	}, func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
	return r, log, answers
}

// linesWith are the log lines containing s.
func linesWith(log []string, s string) []string {
	var out []string
	for _, l := range log {
		if strings.Contains(l, s) {
			out = append(out, l)
		}
	}
	return out
}

func trues(bs []bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

// Verifies: [call-faults-numbered]
// A user-written device's per-call fault, beside host pauses: every yes
// Happens answered is a call fault, numbered 1, 2, ... in firing order,
// with its log line ("inject: call fault N at T: my.flaky on a/flaky")
// and a Result.CallLog entry of the same number, class and time; the
// scheduled fault events keep their own numbers (1, 2, ... in their
// lines, as FaultLog has them); and a path dropping a call fault that
// never fires runs exactly as the plain path, log line for line, with
// the same fingerprint. Fails if a firing goes unnumbered or misnumbered,
// the numbering shares the fault events' sequence, or numbering moves
// anything; against vacuity, if there are fewer than 3 call faults or no
// fault event.
func TestCallFaultsNumbered(t *testing.T) {
	for seed := uint64(1); seed <= 3; seed++ {
		r, log, ans := callFaultRun(Path{Seed: seed})
		calls := linesWith(log, " inject: call fault ")
		if n := trues(ans["a"]) + trues(ans["b"]); n < 3 || len(calls) != n || len(r.CallLog) != n {
			t.Fatalf("seed %d: %d yes answers, %d call fault lines, %d CallLog entries (want equal, at least 3)", seed, n, len(calls), len(r.CallLog))
		}
		perHost := map[string]int{}
		for i, e := range r.CallLog {
			if e.N != i+1 || e.Class != "my.flaky" {
				t.Fatalf("seed %d: CallLog[%d] is %+v, want number %d of my.flaky", seed, i, e, i+1)
			}
			if !strings.Contains(calls[i], fmt.Sprintf(" inject: call fault %d at %v: my.flaky on ", e.N, e.At)) {
				t.Fatalf("seed %d: call fault %d's line is %q", seed, e.N, calls[i])
			}
			_, on, _ := strings.Cut(calls[i], " on ")
			perHost[strings.TrimSuffix(on, "/flaky")]++
		}
		if perHost["a"] != trues(ans["a"]) || perHost["b"] != trues(ans["b"]) {
			t.Fatalf("seed %d: call faults per component %v, yes answers a %d b %d", seed, perHost, trues(ans["a"]), trues(ans["b"]))
		}
		events := linesWith(log, " inject: fault event ")
		if len(events) == 0 || len(r.FaultLog) == 0 {
			t.Fatalf("seed %d: no fault event (vacuous)", seed)
		}
		for i, l := range events {
			if !strings.Contains(l, fmt.Sprintf(" inject: fault event %d at ", i+1)) {
				t.Fatalf("seed %d: fault event line %d is %q: the scheduled numbering moved", seed, i+1, l)
			}
		}
		r2, log2, _ := callFaultRun(Path{Seed: seed, DropCalls: []int{len(r.CallLog) + 1000}})
		if !slices.Equal(log, log2) || r.Fingerprint != r2.Fingerprint {
			t.Fatalf("seed %d: a drop of a call fault that never fires changed the run", seed)
		}
		// A run that records no events (a sweep's): the same run, no list.
		o := Options{Faults: alwaysOn("host.pause").With(flakyFault), FaultPhase: 5 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
		quiet := RunPath(Path{Seed: seed}, o, func(h *Harness) {
			for _, n := range []string{"a", "b"} {
				h.Host(n, func(w *dst.World) {
					d := dst.Device[*flaky](w, "flaky")
					for {
						if d.env.Happens(flakyFault) {
							h.Logf("flaky effect on %s", n)
						}
						w.Sleep(time.Millisecond)
					}
				}, Device("flaky", func(env sim.Env) *flaky { return &flaky{env: env} }))
			}
		}, nil)
		if quiet.Fingerprint != r.Fingerprint || len(quiet.CallLog) != 0 {
			t.Fatalf("seed %d: a run without events: fingerprint %x (recording run's %x), CallLog of %d", seed, quiet.Fingerprint, r.Fingerprint, len(quiet.CallLog))
		}
	}
}

// Verifies: [call-fault-drop]
// Dropping call fault k (the middle one, and the first): the run's log is
// the same up to its line, which says ", dropped"; Happens answers no
// there and every other answer, of both hosts, is the one the plain run
// got (the dropped firing's draw was made: a skipped draw would shift
// every later answer of its stream); the effect line is missing once;
// every other call fault keeps its number (the lines equal the plain
// run's but for the dropped one's suffix); CallLog lacks k; the
// coverage marker counts one firing fewer; and the fault events are the
// plain run's. Fails if a drop numbers the rest anew, applies the
// dropped firing, skips its draw, or moves anything else.
func TestCallFaultDrop(t *testing.T) {
	r0, l0, a0 := callFaultRun(Path{Seed: 2})
	n := len(r0.CallLog)
	if n < 3 {
		t.Fatalf("%d call faults (vacuous)", n)
	}
	c0 := linesWith(l0, " inject: call fault ")
	for _, k := range []int{n / 2, 1} {
		r1, l1, a1 := callFaultRun(Path{Seed: 2, DropCalls: []int{k}})
		at := slices.IndexFunc(l0, func(l string) bool { return strings.Contains(l, fmt.Sprintf(" inject: call fault %d at ", k)) })
		if !slices.Equal(l0[:at], l1[:at]) {
			t.Errorf("k=%d: the run differs before the dropped call fault", k)
		}
		want := slices.Clone(c0)
		want[k-1] += ", dropped"
		if got := linesWith(l1, " inject: call fault "); !slices.Equal(got, want) {
			t.Errorf("k=%d: the call faults moved:\n got %q\nwant %q", k, got, want)
		}
		// The answers: the same but for the dropped firing's.
		changed := 0
		for _, h := range []string{"a", "b"} {
			if len(a0[h]) != len(a1[h]) {
				t.Fatalf("k=%d: host %s asked %d times, then %d", k, h, len(a0[h]), len(a1[h]))
			}
			for i := range a0[h] {
				if a0[h][i] != a1[h][i] {
					if !a0[h][i] || a1[h][i] {
						t.Fatalf("k=%d: host %s's answer %d went from %v to %v", k, h, i, a0[h][i], a1[h][i])
					}
					changed++
				}
			}
		}
		if changed != 1 {
			t.Errorf("k=%d: %d answers changed, want exactly the dropped one", k, changed)
		}
		if e0, e1 := len(linesWith(l0, "flaky effect")), len(linesWith(l1, "flaky effect")); e1 != e0-1 {
			t.Errorf("k=%d: %d effects, then %d: want one fewer", k, e0, e1)
		}
		if len(r1.CallLog) != n-1 || slices.ContainsFunc(r1.CallLog, func(e FaultEvent) bool { return e.N == k }) {
			t.Errorf("k=%d: CallLog %v", k, r1.CallLog)
		}
		if r1.Coverage["fault: my.flaky"] != r0.Coverage["fault: my.flaky"]-1 {
			t.Errorf("k=%d: marker counts %d then %d", k, r0.Coverage["fault: my.flaky"], r1.Coverage["fault: my.flaky"])
		}
		if !slices.Equal(linesWith(l0, " inject: fault event "), linesWith(l1, " inject: fault event ")) || fmt.Sprint(r0.FaultLog) != fmt.Sprint(r1.FaultLog) {
			t.Errorf("k=%d: the scheduled fault events moved", k)
		}
	}
}
