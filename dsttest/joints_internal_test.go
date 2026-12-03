package dsttest

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/fault"
)

// grayKinds are the mild group's kinds, in the old swarm's order, with
// the share of runs each was on in before mild gray (ae764e5: each
// sometimes(), on in two thirds; UDP blackholes in a quarter).
var grayKinds = []struct {
	name string
	on   float64
}{{"link.slow", 2.0 / 3}, {"link.lossy", 2.0 / 3}, {"link.heal-reset", 2.0 / 3}, {"host.slow", 2.0 / 3}, {"disk.slow", 2.0 / 3}, {"link.udp-block", 0.25}}

// oldGray is ae764e5's mildGray, exactly, by enumeration: the share of
// runs with k gray kinds on, and each kind's share. Each kind is on by
// its own draw; then in a third of runs only 1 or 2 (half each) of those
// on, in a random order, stay on.
func oldGray() (byCount [7]float64, kind [6]float64) {
	n := len(grayKinds)
	for mask := 0; mask < 1<<n; mask++ {
		p, on := 1.0, 0
		for i, g := range grayKinds {
			if mask&(1<<i) != 0 {
				p *= g.on
				on++
			} else {
				p *= 1 - g.on
			}
		}
		byCount[on] += p * 2 / 3
		for i := range grayKinds {
			if mask&(1<<i) != 0 {
				kind[i] += p * 2 / 3
			}
		}
		for _, keep := range []int{1, 2} {
			q := p / 3 / 2
			left := min(keep, on)
			byCount[left] += q
			for i := range grayKinds {
				if mask&(1<<i) != 0 {
					kind[i] += q * float64(left) / float64(on) // a random order keeps it with chance left/on
				}
			}
		}
	}
	return
}

// Verifies: [crash-mix], [gray-mild]
// Fails if: over 1000 seeds, a per-run joint the old swarm (ae764e5)
// drew is off by more than four standard deviations: host.crash off,
// on with only kills, only power losses, or a mix (1/3, 1/6, 1/6, 1/3,
// as Crash with Kill: one schedule, KillShare 1, 0 or uniform);
// host.mass-restart's events likewise (2/3 on, a quarter of those all
// kills, a quarter none); the count of gray kinds on (0 to 6) and each
// kind's share, from mild gray computed exactly (oldGray); disk.stall on
// in half the runs, independently of disk.slow; points.latency on in
// two thirds, independently of host.crash. The model is checked against
// the old code's measured shares in the commit.
func TestSwarmJoints(t *testing.T) {
	const n = 1000
	type obs struct{ k, total int }
	got := map[string]*obs{}
	want := map[string]float64{}
	see := func(key string, hit bool, p float64) {
		o := got[key]
		if o == nil {
			o = &obs{}
			got[key] = o
		}
		o.total++
		if hit {
			o.k++
		}
		want[key] = p
	}
	byCount, kind := oldGray()
	mix := DefaultFaults().Enable("host.crash", "host.mass-restart").Off("host.power-loss")
	lat := fault.Enable("host.crash", "points.latency")
	for seed := uint64(1); seed <= n; seed++ {
		for i, m := range []fault.Mix{mix, lat} {
			res := runSeed(seed, Options{Faults: m, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}, func(h *Harness) {
				crash, level := h.FaultOn("host.crash"), h.FaultSettings("host.crash").Level
				if i == 1 {
					see("points.latency on", h.FaultOn("points.latency"), 2.0/3)
					see("points.latency and host.crash on", h.FaultOn("points.latency") && crash, 4.0/9)
					return
				}
				see("host.crash off", !crash, 1.0/3)
				see("host.crash all kills", crash && level == 1, 1.0/6)
				see("host.crash all power loss", crash && level == 0, 1.0/6)
				see("host.crash mixed", crash && level > 0 && level < 1, 1.0/3)
				mass, ml := h.FaultOn("host.mass-restart"), h.FaultSettings("host.mass-restart").Level
				see("host.mass-restart on", mass, 2.0/3)
				see("host.mass-restart all kills", mass && ml == 1, 1.0/6)
				see("host.mass-restart all power loss", mass && ml == 0, 1.0/6)
				on := 0
				for i, g := range grayKinds {
					if h.FaultOn(g.name) {
						on++
					}
					see("gray kind "+g.name, h.FaultOn(g.name), kind[i])
				}
				for c := range byCount {
					see(fmt.Sprintf("gray kinds on = %d", c), on == c, byCount[c])
				}
				see("disk.stall on", h.FaultOn("disk.stall"), 0.5)
				see("disk.stall and disk.slow on", h.FaultOn("disk.stall") && h.FaultOn("disk.slow"), 0.5*kind[4])
			}, nil)
			if res.Err != nil {
				t.Fatalf("seed %d: %v", seed, res.Err)
			}
		}
	}
	if len(got) != 9+len(grayKinds)+len(byCount)+2 {
		t.Fatalf("vacuous: %d joints observed", len(got))
	}
	for key, o := range got {
		if o.total != n {
			t.Fatalf("vacuous: %s seen in %d runs, not %d", key, o.total, n)
		}
		p := want[key]
		exp := p * float64(o.total)
		if tol := 4*math.Sqrt(exp*(1-p)) + 2; math.Abs(float64(o.k)-exp) > tol {
			t.Errorf("%s: %d of %d runs, the old swarm's %.3f gives %.0f ± %.0f", key, o.k, o.total, p, exp, tol)
		}
	}
}
