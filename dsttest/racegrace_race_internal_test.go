//go:build race

package dsttest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
)

const raceGraceEnv = "DST_RACEGRACE"

type graceBox struct{ x int }

// raceGraceProbe: A writes b.x under mu; a process that ignores SIGTERM is
// terminated (by a third goroutine, so the arming carries nothing of
// A's), and its kill at the grace period's end runs a crash hook that
// takes mu; B reads b.x unsynchronized after the kill. Go orders nothing
// between A and B (a third goroutine's Lock of A's mutex doesn't: the
// guard test's afterstep-mutex case, whose real-World reference under
// plain -race reports it).
func raceGraceProbe(seed uint64) Result {
	var mu sync.Mutex
	b := &graceBox{}
	killed := false
	return runSeed(seed, quiet, func(h *Harness) {
		host := h.Host("deaf", func(w *dst.World) {
			ctx, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
			defer stop()
			_ = ctx
			w.Sleep(time.Hour) // ignores SIGTERM: killed at the grace period's end
		})
		p := host.procs[0]
		p.p.M.OnCrash(func() { mu.Lock(); killed = true; mu.Unlock() })
		h.Go(func(w *dst.World) {
			mu.Lock()
			b.x = 1
			mu.Unlock()
		})
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			if !(procT{p}).Terminate(2 * time.Millisecond) {
				h.Failf("terminate refused")
			}
		})
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			_ = b.x
		})
		h.Go(func(w *dst.World) {
			w.Sleep(20 * time.Millisecond)
			mu.Lock()
			k := killed
			mu.Unlock()
			if !k {
				h.Failf("the process wasn't killed at the grace period's end")
			}
		})
	}, nil)
}

// Verifies: [race-loop-no-task-clock] (dsttest's grace kill)
// Fails if: with race detection on, a task's write and a later task's
// unsynchronized read go unreported in any seed because a process's kill
// at the end of its termination grace period (Terminate's timer, which
// runs the harness's code and the machine's crash hooks) ran on the loop
// and took, through a crash hook's mutex, the writer's clock, which the
// loop then handed to the reader; or the probe didn't kill the process
// (vacuous). (Hand-broken: the grace timer as S.At, on the loop, leaves
// the race unreported in every seed.)
func TestRaceGraceKillTakesNoTaskClock(t *testing.T) {
	if spec := os.Getenv(raceGraceEnv); spec != "" {
		var seed uint64
		fmt.Sscan(spec, &seed)
		if r := raceGraceProbe(seed); r.Err != nil {
			fmt.Printf("RACEGRACE-ERR %v\n", r.Err)
		}
		return
	}
	dir := t.TempDir()
	seeds := []uint64{1, 2, 3}
	if testing.Short() {
		seeds = seeds[:1]
	}
	for _, seed := range seeds {
		logBase := filepath.Join(dir, fmt.Sprint("grace-", seed))
		cmd := exec.Command(os.Args[0], "-test.run=^TestRaceGraceKillTakesNoTaskClock$", "-test.count=1")
		cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", raceGraceEnv, seed), sched.RaceEnv+"=1",
			"GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
		out, _ := cmd.CombinedOutput()
		if strings.Contains(string(out), "RACEGRACE-ERR") {
			t.Fatalf("seed %d: %s", seed, out)
		}
		files, _ := filepath.Glob(logBase + ".*")
		mine := 0
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, block := range strings.Split(string(data), "==================") {
				if !strings.Contains(block, "WARNING: DATA RACE") {
					continue
				}
				// The pair: the probe's write and read of b.x, both in
				// this file, as each access's first frame.
				parts := strings.SplitN(block, "Previous ", 2)
				if len(parts) == 2 && firstFrameHere(parts[0]) && firstFrameHere(parts[1]) {
					mine++
				}
			}
		}
		if mine == 0 {
			t.Errorf("seed %d: the probe's race (A's write, B's read after the grace kill) went unreported: the kill carried A's clock to the loop", seed)
		}
	}
}

// firstFrameHere: the access's first file frame is this file's.
func firstFrameHere(half string) bool {
	for _, l := range strings.Split(half, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "/") {
			return strings.Contains(l, "racegrace_race_internal_test.go")
		}
	}
	return false
}
