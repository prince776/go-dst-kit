//go:build race

package dsttest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

const raceDiffChild = "DST_RACEDIFF_CHILD"

// raceDiffRuns runs TestResourceDifferential's workload (a user disk and
// network, every wrapped method, faults on) over seeds, with tracking
// off and on, and prints each run's error, fingerprint, steps, simulated
// time and registry totals.
func raceDiffRuns(seeds int) string {
	const grace, downtime = 300 * time.Millisecond, 200 * time.Millisecond
	mix := fault.Enable("process.terminate").Set("process.terminate", fault.OffShare(0),
		fault.Every(700*time.Millisecond, 700*time.Millisecond),
		fault.Size(grace, grace).PerEvent(fault.Fixed()), fault.Lasting(downtime, downtime).PerEvent(fault.Fixed()))
	var out strings.Builder
	for seed := uint64(1); seed <= uint64(seeds); seed++ {
		for _, on := range []bool{false, true} {
			o := Options{
				Faults: mix, FaultPhase: 4 * time.Second, RecoveryPhase: 1010 * time.Millisecond, // no round starts as the run ends

				Clock:   ClockOptions{Synchronized: true},
				Network: func(env sim.Env) device.Network { return newYieldNet(env) },
			}
			if on {
				o.Leaks, o.LeaksAtExit, o.UseAfterClose = true, true, true
			}
			var h *Harness
			res := runSeed(seed, o, func(hh *Harness) {
				h = hh
				hh.Host("app", func(w *dst.World) { diffWork(hh, w) },
					RootDisk(func(env sim.Env) device.Disk { return newYieldDisk(env) }))
			}, nil)
			fmt.Fprintf(&out, "seed %d tracking %v: err=%v fingerprint=%016x steps=%d simtime=%v", seed, on, res.Err, res.Fingerprint, res.Steps, res.SimTime)
			if r := h.sim.Resources(); r != nil {
				st := r.Stats()
				fmt.Fprintf(&out, " open=%d closed=%d capped=%v", st.Open, st.Closed, st.Capped)
			}
			out.WriteString("\n")
		}
	}
	return out.String()
}

// Verifies: [leak-no-schedule-change] [race-wrapper-path]
// Leak tracking's differential workload (TestResourceDifferential: a
// user disk and network, every wrapped method, faults with terminations
// and restarts) in the four combinations of tracking and race detection:
// here with race detection off, and in a child with it on, where the
// World layer's wrappers take the race path with tracking off too. Every
// seed's error, fingerprint, steps and simulated time are the same in
// all four, and tracking's totals (every handle closed, closes counted)
// the same with race detection on as off.
// Fails if: race detection moves a seed or changes tracking's verdict or
// totals, tracking moves a seed under race detection, or the child didn't
// run with race detection on.
func TestResourceDifferentialRace(t *testing.T) {
	const seeds = 6
	if os.Getenv(raceDiffChild) != "" {
		if !sched.RaceSim() {
			fmt.Println("RACEDIFF-ERR race detection off in the child")
			return
		}
		fmt.Printf("<<<RACEDIFF\n%sRACEDIFF>>>\n", raceDiffRuns(seeds))
		return
	}
	off := raceDiffRuns(seeds)
	cmd := exec.Command(os.Args[0], "-test.run=^TestResourceDifferentialRace$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), raceDiffChild+"=1", sched.RaceEnv+"=1",
		"GORACE=log_path="+filepath.Join(t.TempDir(), "race")+" halt_on_error=0 exitcode=0")
	b, _ := cmd.CombinedOutput()
	s := string(b)
	i, j := strings.Index(s, "<<<RACEDIFF\n"), strings.Index(s, "RACEDIFF>>>")
	if i < 0 || j < i {
		t.Fatalf("the child with race detection on printed no runs:\n%s", s)
	}
	on := s[i+len("<<<RACEDIFF\n") : j]
	if on != off {
		t.Errorf("race detection changed the runs:\noff:\n%s\non:\n%s", off, on)
	}
	// Within each mode, tracking moves nothing.
	for _, mode := range []string{off, on} {
		lines := strings.Split(strings.TrimSpace(mode), "\n")
		for k := 0; k+1 < len(lines); k += 2 {
			a, b := lines[k], lines[k+1]
			strip := func(l string) string {
				_, rest, _ := strings.Cut(l, ": ")
				rest, _, _ = strings.Cut(rest, " open=")
				return rest
			}
			if strip(a) != strip(b) {
				t.Errorf("tracking moved a seed:\n%s\n%s", a, b)
			}
			if !strings.Contains(b, " open=0 ") || strings.Contains(b, "capped=true") {
				t.Errorf("tracking's totals: %s", b)
			}
		}
	}
}
