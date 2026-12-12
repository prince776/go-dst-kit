//go:build race

package sched

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

const raceDepthEnv = "DST_RACEDEPTHCASE"

// Verifies: [race-depth-bounded]
// Fails if: in the kit's own test binary with race detection on, an
// annotation made at hidden depth raceMaxDepth+1 doesn't panic as a kit
// bug (it would be skipped silently), or one at raceMaxDepth does.
// (Hand-broken: raceTry's depth check off -> the deep case returns
// quietly.)
//
// Verifies: [race-gomaxprocs-pinned]
// Also: with race detection on, the process
// runs with GOMAXPROCS 1 even when the environment asks for more, so the
// runtime's per-P timer race context is made with sync seen (REVIEW-A
// N7). Fails if GOMAXPROCS=4 in the environment leaves it at 4.
func TestRaceDepthBounded(t *testing.T) {
	if spec := os.Getenv(raceDepthEnv); spec != "" {
		var depth int
		fmt.Sscan(spec, &depth)
		fmt.Printf("RACEDEPTH procs=%d check=%v\n", runtime.GOMAXPROCS(0), raceDepthCheck)
		defer func() {
			if r := recover(); r != nil {
				fmt.Printf("RACEDEPTH panic: %v\n", r)
			}
		}()
		for range depth {
			raceOff()
		}
		var x byte
		RaceAcquire(unsafe.Pointer(&x))
		for range depth {
			raceOn()
		}
		fmt.Println("RACEDEPTH returned")
		return
	}
	for _, depth := range []int{raceMaxDepth, raceMaxDepth + 1} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRaceDepthBounded$", "-test.count=1")
		cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", raceDepthEnv, depth), RaceEnv+"=1", "GOMAXPROCS=4")
		out, _ := cmd.CombinedOutput()
		s := string(out)
		if !strings.Contains(s, "RACEDEPTH procs=1 check=true") {
			t.Errorf("depth %d: want GOMAXPROCS 1 and the depth check on:\n%s", depth, s)
		}
		deep := depth > raceMaxDepth
		if got := strings.Contains(s, "RACEDEPTH panic: go-dst-kit bug"); got != deep {
			t.Errorf("depth %d: panicked=%v, want %v:\n%s", depth, got, deep, s)
		}
	}
}
