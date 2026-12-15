package dsttest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Verifies: [path-roundtrip] (the text form itself: TestPathRoundTrip
// has the random paths)
// Fails if: a path's text (forks by marker, quoted, or by step; strikes;
// dropped events after "~") doesn't parse to the path it names or print
// back as written, a malformed one parses, or the replay flag doesn't
// carry the text.
func TestPathText(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Path
	}{
		{"17", Path{Seed: 17}},
		{"17~3,7", Path{Seed: 17, Drop: []int{3, 7}}},
		{"17~c2", Path{Seed: 17, DropCalls: []int{2}}},
		{"17~3,7,c2,c10", Path{Seed: 17, Drop: []int{3, 7}, DropCalls: []int{2, 10}}},
		{`17/"a~c1"#2:5~c4`, Path{Seed: 17, Forks: []Fork{{Marker: "a~c1", N: 2, Seed: 5}}, DropCalls: []int{4}}},
		{"17/@4821:99!~3", Path{Seed: 17, Forks: []Fork{{Step: 4821, Seed: 99, Strike: true}}, Drop: []int{3}}},
		{`17/"a~1"#2:5`, Path{Seed: 17, Forks: []Fork{{Marker: "a~1", N: 2, Seed: 5}}}},
		{`17/"a~1"#2:5~4`, Path{Seed: 17, Forks: []Fork{{Marker: "a~1", N: 2, Seed: 5}}, Drop: []int{4}}},
		{`17/"leader elected"#2:99`, Path{Seed: 17, Forks: []Fork{{Marker: "leader elected", N: 2, Seed: 99}}}},
		{"17/@4821:99", Path{Seed: 17, Forks: []Fork{{Step: 4821, Seed: 99}}}},
		{`5/"a \"quoted\" / one"#1:2/@10:3`, Path{Seed: 5, Forks: []Fork{{Marker: `a "quoted" / one`, N: 1, Seed: 2}, {Step: 10, Seed: 3}}}},
		{`2/@653="test/workerpool.Map.func1#39"`, Path{Seed: 2, Swaps: []Swap{{Step: 653, Goroutine: "test/workerpool.Map.func1#39"}}}},
		{`6/@17:3/@18202="index/serve index.add#1233"/@18300="a~1#2"~c4`, Path{Seed: 6, Forks: []Fork{{Step: 17, Seed: 3}}, Swaps: []Swap{{Step: 18202, Goroutine: "index/serve index.add#1233"}, {Step: 18300, Goroutine: "a~1#2"}}, DropCalls: []int{4}}},
	} {
		p, err := ParsePath(tc.in)
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if fmt.Sprint(p) != fmt.Sprint(tc.want) || !slices.Equal(p.Drop, tc.want.Drop) || !slices.Equal(p.DropCalls, tc.want.DropCalls) {
			t.Errorf("%s parsed as %#v, want %#v", tc.in, p, tc.want)
		}
		if p.String() != tc.in {
			t.Errorf("%s prints as %s", tc.in, p.String())
		}
	}
	for _, bad := range []string{"17~0", "17~", "17~3,,4", "17~c0", "17~c", "17~cc2", "17~2c", "17~c-1", `17/""#1:3`, "", "0", "x", "17/", "17/@:3", `17/"m"#0:3`, `17/"m:3`, "17/@5",
		`17/@5=g#1`, `17/@5=""`, `17/@0="g#1"`, `17/@5="g#1`, `17/@9="g#1"/@5="h#2"`, `17/@5="g#1"/@5="h#2"`} {
		if _, err := ParsePath(bad); err == nil {
			t.Errorf("%s parsed", bad)
		}
	}
	if f := (Path{Seed: 5, Drop: []int{2}}).flag(); !strings.Contains(f, "-dst.path='5~2'") {
		t.Errorf("flag %s", f)
	}
	if f := (Path{Seed: 5, DropCalls: []int{2}}).flag(); !strings.Contains(f, "-dst.path='5~c2'") {
		t.Errorf("flag %s", f)
	}
}

// faultLines are the injector's fault-event lines of a run's log (each
// after the time the event log stamps it with).
func faultLines(log []string) []string {
	var out []string
	for _, l := range log {
		if strings.Contains(l, " inject: fault event ") {
			out = append(out, l)
		}
	}
	return out
}

// Verifies: [drop-keeps-draws]
// With power losses, kills, cuts and pauses on, dropping fault event k
// (each fault's first, in turn)
// leaves every other fault event
// where it was: the same numbers, times and classes, with k marked
// dropped and not injected; the run is the same up to k and differs after
// (the drop did something). A drop of an event that never fires leaves the
// run identical, log line for line. Result.FaultLog lists FaultEvents
// events, each with the number, class and time its log line shows. Fails
// if a drop skips or moves another event's draws, injects the dropped one,
// or changes a run it doesn't reach, or if FaultLog misreports an event.
func TestDropLeavesOtherEvents(t *testing.T) {
	o := Options{Faults: alwaysOn("host.power-loss", "process.kill", "link.cut", "host.pause"), FaultPhase: 3 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	setup := func(h *Harness) {
		for _, n := range []string{"a", "b", "c"} {
			h.Host(n, func(w *dst.World) {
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
	seeds := uint64(10)
	if testing.Short() {
		seeds = 3
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		r0, l0 := run(Path{Seed: seed})
		e0 := faultLines(l0)
		// FaultLog: each event that injected a fault, as its log line has it.
		for _, e := range r0.FaultLog {
			line := fmt.Sprintf(" inject: fault event %d at %v: %s", e.N, e.At, e.Class)
			if !slices.ContainsFunc(l0, func(l string) bool { return strings.HasSuffix(l, line) }) {
				t.Errorf("seed %d: FaultLog has event %d (%s at %v), with no such log line", seed, e.N, e.Class, e.At)
			}
		}
		if len(r0.FaultLog) != r0.FaultEvents {
			t.Errorf("seed %d: FaultLog has %d events, FaultEvents is %d", seed, len(r0.FaultLog), r0.FaultEvents)
		}
		// Each class's first injected event, dropped in turn.
		var ks []int
		seen := map[string]bool{}
		for _, e := range r0.FaultLog {
			if !seen[e.Class] {
				seen[e.Class] = true
				ks = append(ks, e.N)
				tried[e.Class]++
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
			if slices.ContainsFunc(r1.FaultLog, func(e FaultEvent) bool { return e.N == k }) {
				t.Errorf("seed %d: event %d was dropped but injected", seed, k)
			}
			at := slices.IndexFunc(l0, func(l string) bool { return strings.Contains(l, fmt.Sprintf(" inject: fault event %d ", k)) })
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
	for _, c := range []string{"host.power-loss", "process.kill", "link.cut", "host.pause"} {
		if tried[c] == 0 {
			t.Errorf("no seed injected a %s to drop", c)
		}
	}
}
