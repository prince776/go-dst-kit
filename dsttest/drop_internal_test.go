package dsttest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func TestPathDropText(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Path
	}{
		{"17", Path{Seed: 17}},
		{"17~3,7", Path{Seed: 17, Drop: []int{3, 7}}},
		{"17/@4821:99!~3", Path{Seed: 17, Forks: []Fork{{Step: 4821, Seed: 99, Strike: true}}, Drop: []int{3}}},
		{`17/"a~1"#2:5`, Path{Seed: 17, Forks: []Fork{{Marker: "a~1", N: 2, Seed: 5}}}},
		{`17/"a~1"#2:5~4`, Path{Seed: 17, Forks: []Fork{{Marker: "a~1", N: 2, Seed: 5}}, Drop: []int{4}}},
	} {
		p, err := ParsePath(tc.in)
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if fmt.Sprint(p) != fmt.Sprint(tc.want) || !slices.Equal(p.Drop, tc.want.Drop) {
			t.Errorf("%s parsed as %#v, want %#v", tc.in, p, tc.want)
		}
		if p.String() != tc.in {
			t.Errorf("%s prints as %s", tc.in, p.String())
		}
	}
	for _, bad := range []string{"17~0", "17~", "17~3,,4"} {
		if _, err := ParsePath(bad); err == nil {
			t.Errorf("%s parsed", bad)
		}
	}
	if f := (Path{Seed: 5, Drop: []int{2}}).flag(); !strings.Contains(f, "-dst.path='5~2'") {
		t.Errorf("flag %s", f)
	}
}

// faultLines are the nemesis's fault-event lines of a run's log (each
// after the time the event log stamps it with).
func faultLines(log []string) []string {
	var out []string
	for _, l := range log {
		if strings.Contains(l, " nemesis: fault event ") {
			out = append(out, l)
		}
	}
	return out
}

// Verifies: [fault-event-drop]
// With crashes, kills, partitions and pauses on (crashes and partitions
// share a stream), dropping fault event k (each class's first, in turn)
// leaves every other fault event
// where it was: the same numbers, times and classes, with k marked
// dropped and not injected; the run is the same up to k and differs after
// (the drop did something). A drop of an event that never fires leaves the
// run identical, log line for line. Fails if a drop skips or moves another
// event's draws, injects the dropped one, or changes a run it doesn't
// reach.
func TestDropLeavesOtherEvents(t *testing.T) {
	o := Options{Faults: Faults{Crash: true, Kill: true, Partition: true, Pause: true}, FaultPhase: 3 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	setup := func(h *Harness) {
		for _, n := range []string{"a", "b", "c"} {
			h.Machine(n, func(w *dst.World) {
				for {
					h.Logf("draw %s %d", n, w.Rand().Uint64())
					w.Sleep(time.Millisecond)
				}
			})
		}
	}
	run := func(p Path) (Result, []string) {
		var log []string
		r := RunPath(p, o, setup, func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
		return r, log
	}
	tried := map[string]int{}
	for seed := uint64(1); seed <= 10; seed++ {
		r0, l0 := run(Path{Seed: seed})
		e0 := faultLines(l0)
		// Each class's first injected event, dropped in turn.
		var ks []int
		seen := map[string]bool{}
		for _, e := range r0.faults {
			if !seen[e.class] {
				seen[e.class] = true
				ks = append(ks, e.n)
				tried[e.class]++
			}
		}
		for _, k := range ks {
			r1, l1 := run(Path{Seed: seed, Drop: []int{k}})
			e1 := faultLines(l1)
			if len(e0) < k {
				t.Fatalf("seed %d: %d fault-event lines, but event %d was injected", seed, len(e0), k)
			}
			want := slices.Clone(e0)
			want[k-1] += ", dropped"
			if !slices.Equal(e1, want) {
				t.Errorf("seed %d, event %d dropped: the fault events moved:\n got %q\nwant %q", seed, k, e1, want)
			}
			if slices.ContainsFunc(r1.faults, func(e faultEvent) bool { return e.n == k }) {
				t.Errorf("seed %d: event %d was dropped but injected", seed, k)
			}
			at := slices.IndexFunc(l0, func(l string) bool { return strings.Contains(l, fmt.Sprintf(" nemesis: fault event %d ", k)) })
			if !slices.Equal(l0[:at], l1[:at]) {
				t.Errorf("seed %d: the run differs before event %d", seed, k)
			}
			if slices.Equal(l0[at+1:], l1[at+1:]) {
				t.Errorf("seed %d: dropping event %d changed nothing after it (vacuous)", seed, k)
			}
		}
		_, l2 := run(Path{Seed: seed, Drop: []int{100000}})
		if !slices.Equal(l0, l2) {
			t.Errorf("seed %d: a drop of an event that never fires changed the run", seed)
		}
	}
	for _, c := range []string{"crash", "partition", "pause"} {
		if tried[c] == 0 {
			t.Errorf("no seed injected a %s to drop", c)
		}
	}
}
