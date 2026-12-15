package dsttest

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// swapWorkers is a fixture with steps several goroutines could take:
// three goroutines on host a, whose names hold a space and a quote,
// draw and yield.
func swapWorkers(h *Harness) {
	h.Host("a", func(w *dst.World) {
		var wg dst.WaitGroup
		for _, name := range []string{"it's w 1", "it's w 2", `it's "w 3"`} {
			wg.Add(1)
			w.GoNamed(name, func() {
				defer wg.Done()
				for range 20 {
					w.Rand().IntN(10)
					w.Gosched()
				}
			})
		}
		wg.Wait()
		w.Sleep(time.Hour)
	})
}

// Verifies: [path-text-replays]
// Fails if: a path with a swap whose goroutine's name holds a space, a
// double quote or a single quote (and a fork and a drop) doesn't reach
// -dst.path as its text when its seed's replay line is pasted into bash,
// or the path read from there doesn't replay the swapped run (another
// fingerprint), or the swapped run is the unswapped one.
func TestPathTextReplays(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	o := Options{FaultPhase: 100 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1, recordSteps: true, runnableFrom: 1, runnableTo: 1 << 20}
	base := runSeed(1, o, swapWorkers, nil) // uniform scheduling: the workers interleave
	var p Path
	for k, rec := range base.stepLog {
		for _, g := range rec.Runnable {
			if g.Task != rec.Task && strings.ContainsAny(g.Task, `' "`) && strings.Contains(g.Task, "it's") {
				p = Path{Seed: 1, Forks: []Fork{{Step: uint64(k + 40), Seed: 9}}, Swaps: []Swap{{Step: uint64(k + 1), Goroutine: g.Task}}, Drop: []int{2}}
				break
			}
		}
		if p.Seed != 0 {
			break
		}
	}
	if p.Seed == 0 {
		t.Fatalf("no step where one of it's w 1-3 could have run instead (%d steps, %v)", len(base.stepLog), base.Err)
	}
	o.recordSteps, o.runnableFrom, o.runnableTo = false, 0, 0
	want := runPath(p, o, swapWorkers, nil)
	if want.Err != nil {
		t.Fatalf("%v: %v", p, want.Err)
	}
	line := replayLine("TestX", 1, p, "", "example.com/p", nil)
	out, err := exec.Command("bash", "-c", "set -- "+line+"\nprintf '%s\\n' \"$@\"").Output()
	if err != nil {
		t.Fatalf("bash on %s: %v", line, err)
	}
	var arg string
	for _, w := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(w, "-dst.path="); ok {
			arg = v
		}
	}
	if arg != p.String() {
		t.Fatalf("the replay line %s\ngave -dst.path=%s, want %s", line, arg, p.String())
	}
	q, err := ParsePath(arg)
	if err != nil {
		t.Fatal(err)
	}
	got := runPath(q, o, swapWorkers, nil)
	if got.Err != nil || got.Fingerprint != want.Fingerprint || got.Fingerprint == runPath(Path{Seed: 1, Forks: p.Forks, Drop: p.Drop}, o, swapWorkers, nil).Fingerprint {
		t.Fatalf("the pasted path replayed as %x (%v), the swapped run %x", got.Fingerprint, got.Err, want.Fingerprint)
	}
}
