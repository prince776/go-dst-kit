//go:build race

package dst_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

const rwRaceEnv = "DST_RWRACE"

// rwRaceRun is a program whose x an RWMutex guards, taken in every way by
// goroutines that contend for it; racy adds one write outside the lock.
func rwRaceRun(racy bool) error {
	for seed := uint64(1); seed <= 40; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed})
		r := sim.RunOn(sim.Machine("test"), func(w *dst.World) {
			var mu dst.RWMutex
			var wg dst.WaitGroup
			x := 0
			for i := range 5 {
				wg.Go(w, func() {
					for range 6 {
						switch (i + w.Rand().IntN(2)) % 4 {
						case 0, 1:
							mu.Lock()
							x++
							w.Gosched()
							x++
							mu.Unlock()
						case 2:
							mu.RLock()
							_ = x
							w.Gosched()
							_ = x
							mu.RUnlock()
						case 3:
							if mu.TryLock() {
								x++
								mu.Unlock()
							} else if mu.TryRLock() {
								_ = x
								mu.RUnlock()
							}
						}
					}
				})
			}
			if racy {
				w.Go(func() { x++ })
			}
			wg.Wait()
		})
		if r.Err != nil {
			return fmt.Errorf("seed %d: %w", seed, r.Err)
		}
		sim.Release()
	}
	return nil
}

// Verifies: [rw-readers-then-writer]
// Fails if: with race detection on, the kit's own record of who waits for
// a contended RWMutex is reported as a race, or data the lock guards is;
// or (negative) a write outside the lock isn't. (Hand-broken: package
// slices' functions on the readers' lists -> reports in RWTook.)
func TestRaceRWMutexContended(t *testing.T) {
	if mode := os.Getenv(rwRaceEnv); mode != "" {
		if err := rwRaceRun(mode == "racy"); err != nil {
			fmt.Printf("RWRACE-ERR %v\n", err)
		}
		return
	}
	for _, mode := range []string{"safe", "racy"} {
		base := filepath.Join(t.TempDir(), mode)
		cmd := exec.Command(os.Args[0], "-test.run=^TestRaceRWMutexContended$", "-test.count=1", "-test.timeout=5m")
		cmd.Env = append(os.Environ(), rwRaceEnv+"="+mode, sched.RaceEnv+"=1", "GORACE=log_path="+base+" halt_on_error=0 history_size=7")
		out, _ := cmd.CombinedOutput()
		if strings.Contains(string(out), "RWRACE-ERR") {
			t.Fatalf("%s: %s", mode, out)
		}
		reports := readRaceLogs(t, base)
		if mode == "racy" && len(reports) == 0 {
			t.Error("a write outside the lock wasn't reported")
		}
		if mode == "safe" && len(reports) > 0 {
			t.Errorf("%d reports in a program with no race; the first: %s", len(reports), reports[0].key)
		}
	}
}
