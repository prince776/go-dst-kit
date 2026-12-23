//go:build race

package dst_test

// Race detection's program edges (internal/sched's [race-program-edges]):
// small simulated programs, racy and safe, one per primitive and edge,
// each run in a child process of this test binary with race detection on
// (sched.RaceEnv) and its own race log, one child per case and seed, so
// the race detector's deduplication (one report per pair of PCs per
// process) can't hide a seed. A report whose two accesses both sit in this
// file is the program's; any other is the kit's memory (the filter's
// business, not the edges'), listed with -v.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

type box struct{ x, y int }

type raceCase struct {
	name string
	racy bool
	prog func(w *dst.World)
}

// wait2 runs a and b as two goroutines and waits for both on a WaitGroup
// (edges to the caller only, never between a and b).
func wait2(w *dst.World, a, b func()) {
	var wg dst.WaitGroup
	wg.Go(w, a)
	wg.Go(w, b)
	wg.Wait()
}

var raceCases = []raceCase{
	// ---- racy: an unsynchronised write/write or write/read in user code ----
	{"racy/plain-ww", true, func(w *dst.World) {
		b := &box{}
		wait2(w, func() { b.x = 1 }, func() { b.x = 2 })
	}},
	{"racy/plain-wr", true, func(w *dst.World) {
		b := &box{}
		wait2(w, func() { b.x = 1 }, func() { _ = b.x })
	}},
	{"racy/spawn-after", true, func(w *dst.World) { // the parent writes after the go
		b := &box{}
		done := dst.MakeChan[int](w, 0)
		w.Go(func() { _ = b.x; done.Send(1) })
		b.x = 1
		done.Recv()
	}},
	{"racy/chan-write-after-send", true, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { ch.Send(1); b.x = 1 }, func() { ch.Recv(); _ = b.x })
	}},
	{"racy/chan-buffered-wrong-slot", true, func(w *dst.World) {
		// C receives A's value, not B's: B's write isn't ordered before C's read.
		b := &box{}
		ch := dst.MakeChan[int](w, 2)
		startB := dst.MakeChan[int](w, 0)
		var wg dst.WaitGroup
		wg.Go(w, func() { ch.Send(1); startB.Send(1) })
		wg.Go(w, func() { startB.Recv(); b.x = 1; ch.Send(2) })
		wg.Go(w, func() {
			if v, _ := ch.Recv(); v == 1 {
				_ = b.x
			}
		})
		wg.Wait()
	}},
	{"racy/chan-buffered-send-before-recv", true, func(w *dst.World) {
		// buffered: the receive does NOT happen before the send completes
		b := &box{}
		ch := dst.MakeChan[int](w, 1)
		wait2(w, func() { b.x = 1; ch.Recv() }, func() { ch.Send(1); _ = b.x })
	}},
	{"racy/waitgroup-done-before-write", true, func(w *dst.World) {
		b := &box{}
		var wg dst.WaitGroup
		wg.Add(1)
		w.Go(func() { wg.Done(); b.x = 1 })
		wg.Wait()
		_ = b.x
		w.Sleep(time.Second)
	}},
	{"racy/afterfunc-write-after-arm", true, func(w *dst.World) {
		b := &box{}
		w.AfterFunc(time.Millisecond, func() { b.x = 2 })
		b.x = 1
		w.Sleep(time.Second)
	}},
	{"racy/mutex-one-side", true, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		wait2(w, func() { mu.Lock(); b.x = 1; mu.Unlock() }, func() { b.x = 2 })
	}},
	{"racy/mutex-two-locks", true, func(w *dst.World) {
		b := &box{}
		var mu1, mu2 dst.Mutex
		wait2(w, func() { mu1.Lock(); b.x = 1; mu1.Unlock() }, func() { mu2.Lock(); b.x = 2; mu2.Unlock() })
	}},
	{"racy/rwmutex-write-under-rlock", true, func(w *dst.World) {
		b := &box{}
		var rw dst.RWMutex
		wait2(w, func() { rw.RLock(); b.x = 1; rw.RUnlock() }, func() { rw.RLock(); _ = b.x; rw.RUnlock() })
	}},
	{"racy/once-outside", true, func(w *dst.World) {
		b := &box{}
		var once dst.Once
		wait2(w, func() { b.x = 1 }, func() { once.Do(func() { _ = b.x }) })
	}},
	{"racy/context-write-after-cancel", true, func(w *dst.World) {
		b := &box{}
		ctx, cancel := dst.WithCancel(w, context.Background())
		wait2(w, func() { cancel(); b.x = 1 }, func() { dst.Done(ctx).Recv(); _ = b.x })
	}},
	{"racy/select-write-after-send", true, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() {
			dst.Select(w, dst.OnSend(ch, 1, nil))
			b.x = 1
		}, func() {
			dst.Select(w, dst.OnRecv(ch, func(int, bool) {}))
			_ = b.x
		})
	}},
	{"racy/cond-write-after-signal", true, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		c := dst.NewCond(&mu)
		ready := false
		wait2(w, func() {
			mu.Lock()
			ready = true
			mu.Unlock()
			c.Signal()
			b.x = 1
		}, func() {
			mu.Lock()
			for !ready {
				c.Wait()
			}
			mu.Unlock()
			_ = b.x
		})
	}},
	{"racy/atomic-write-after-store", true, func(w *dst.World) {
		b := &box{}
		var flag dst.Int32
		wait2(w, func() { flag.Store(1); b.x = 1 }, func() {
			for flag.Load() == 0 {
				w.Yield()
			}
			_ = b.x
		})
	}},

	// ---- safe: one per primitive, each edge exercised ----
	{"safe/spawn", false, func(w *dst.World) {
		b := &box{}
		b.x = 1
		done := dst.MakeChan[int](w, 0)
		w.Go(func() { _ = b.x; b.x = 2; done.Send(1) })
		done.Recv()
		_ = b.x
	}},
	{"safe/chan-unbuffered-send-recv", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { b.x = 1; ch.Send(1) }, func() { ch.Recv(); _ = b.x })
	}},
	// The receive happens before the send completes, whichever side
	// parks first (each order forced, so each edge is taken in every seed).
	{"safe/chan-unbuffered-recv-before-send-receiver-parks", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { b.x = 1; ch.Recv() }, func() { w.Sleep(time.Millisecond); ch.Send(1); _ = b.x })
	}},
	{"safe/chan-unbuffered-recv-before-send-sender-parks", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { w.Sleep(time.Millisecond); b.x = 1; ch.Recv() }, func() { ch.Send(1); _ = b.x })
	}},
	{"safe/chan-buffered-send-recv", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[*box](w, 4)
		wait2(w, func() {
			for i := range 3 {
				b.x = i
				ch.Send(b)
				b = &box{}
			}
		}, func() {
			for range 3 {
				v, _ := ch.Recv()
				_ = v.x
			}
		})
	}},
	{"safe/chan-buffered-semaphore", false, func(w *dst.World) {
		// the kth receive happens before the (k+C)th send completes
		b := &box{}
		sem := dst.MakeChan[int](w, 1)
		var wg dst.WaitGroup
		for range 3 {
			wg.Go(w, func() {
				sem.Send(1)
				b.x++
				w.Sleep(time.Millisecond)
				sem.Recv()
			})
		}
		wg.Wait()
	}},
	{"safe/chan-buffered-blocked-sender", false, func(w *dst.World) {
		// a full buffer: the second send parks, a receive moves it in
		b := &box{}
		ch := dst.MakeChan[int](w, 1)
		wait2(w, func() {
			ch.Send(1)
			b.x = 1
			ch.Send(2)
		}, func() {
			w.Sleep(time.Millisecond)
			ch.Recv()
			ch.Recv()
			_ = b.x
		})
	}},
	{"safe/chan-close", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { b.x = 1; ch.Close() }, func() {
			for range ch.All() {
			}
			_ = b.x
		})
	}},
	{"safe/select", false, func(w *dst.World) {
		b := &box{}
		ch1 := dst.MakeChan[int](w, 0)
		ch2 := dst.MakeChan[int](w, 0)
		wait2(w, func() {
			b.x = 1
			dst.Select(w, dst.OnSend(ch1, 1, nil), dst.OnSend(ch2, 2, nil))
			w.Sleep(time.Millisecond)
			b.y = 1
			ch1.Send(3)
		}, func() {
			dst.Select(w, dst.OnRecv(ch1, func(int, bool) {}), dst.OnRecv(ch2, func(int, bool) {}))
			_ = b.x
			dst.Select(w, dst.OnRecv(ch1, func(int, bool) {}), dst.OnRecv(ch2, func(int, bool) {}))
			_ = b.y
		})
	}},
	{"safe/mutex", false, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		var wg dst.WaitGroup
		for range 3 {
			wg.Go(w, func() {
				mu.Lock()
				b.x++
				w.Sleep(time.Millisecond) // held across a wait: the others park on it
				mu.Unlock()
			})
		}
		wg.Wait()
	}},
	{"safe/rwmutex", false, func(w *dst.World) {
		b := &box{}
		var rw dst.RWMutex
		var wg dst.WaitGroup
		wg.Go(w, func() { rw.Lock(); b.x = 1; w.Sleep(time.Millisecond); rw.Unlock() })
		for range 2 {
			wg.Go(w, func() { rw.RLock(); _ = b.x; rw.RUnlock() })
		}
		wg.Wait()
	}},
	{"safe/waitgroup", false, func(w *dst.World) {
		xs := make([]int, 3)
		var wg dst.WaitGroup
		for i := range xs {
			wg.Add(1)
			w.Go(func() { w.Sleep(time.Duration(i) * time.Millisecond); xs[i] = i; wg.Done() })
		}
		wg.Wait()
		_ = xs[0] + xs[1] + xs[2]
	}},
	{"safe/once", false, func(w *dst.World) {
		b := &box{}
		var once dst.Once
		read := func() { once.Do(func() { b.x = 1 }); _ = b.x }
		wait2(w, read, read)
	}},
	{"safe/context-done-and-err", false, func(w *dst.World) {
		b := &box{}
		ctx, cancel := dst.WithCancel(w, context.Background())
		var wg dst.WaitGroup
		wg.Go(w, func() { b.x = 1; b.y = 1; cancel() })
		wg.Go(w, func() { dst.Done(ctx).Recv(); _ = b.x })
		wg.Go(w, func() {
			for ctx.Err() == nil {
				w.Yield()
			}
			_ = b.y
		})
		wg.Wait()
	}},
	{"safe/afterfunc", false, func(w *dst.World) {
		b := &box{}
		b.x = 1
		w.AfterFunc(time.Millisecond, func() { _ = b.x })
		w.Sleep(time.Second)
	}},
	{"safe/cond", false, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		c := dst.NewCond(&mu)
		ready := false
		wait2(w, func() {
			mu.Lock()
			b.x = 1
			ready = true
			mu.Unlock()
			c.Signal()
		}, func() {
			mu.Lock()
			for !ready {
				c.Wait()
			}
			_ = b.x
			mu.Unlock()
		})
	}},
	{"safe/atomic", false, func(w *dst.World) {
		b := &box{}
		var flag dst.Int32
		wait2(w, func() { b.x = 1; flag.Store(1) }, func() {
			for flag.Load() == 0 {
				w.Yield()
			}
			_ = b.x
		})
	}},
	{"safe/sleep-only", false, func(w *dst.World) {
		// goroutines that share nothing, through many handoffs
		wait2(w, func() {
			b := &box{}
			for i := range 5 {
				b.x = i
				w.Sleep(time.Millisecond)
			}
		}, func() {
			b := &box{}
			for i := range 5 {
				b.y = i
				w.Yield()
			}
		})
	}},
}

// raceSeeds are the seeds each case runs: one under -short (a case's
// verdict needs every seed; both hand-breaks below fail on seed 1).
func raceSeeds() []uint64 {
	if testing.Short() {
		return []uint64{1}
	}
	return []uint64{1, 2, 3}
}

const raceCaseEnv = "DST_RACECASE"

// Verifies: [race-program-edges]
// Fails if: a racy case's program race goes unreported in any seed (an
// edge the kit adds that Go doesn't have, or the kit's own sync seen), or
// a safe case reports one in any seed (an edge Go has that the kit
// doesn't add back). (Hand-broken both ways: without a buffered receive's
// acquire of the value's send clock, safe/chan-buffered-blocked-sender
// reports in every seed; with every task acquiring every task's clock at
// its wake-up, every racy case goes unreported.)
func TestRaceProgramEdges(t *testing.T) {
	if name := os.Getenv(raceCaseEnv); name != "" {
		runRaceCase(t, name)
		return
	}
	dir := t.TempDir()
	type tally struct{ reported, seeds int }
	results := map[string]*tally{}
	kit := map[string]int{} // site pair -> reports
	for _, c := range raceCases {
		ty := &tally{}
		results[c.name] = ty
		for _, seed := range raceSeeds() {
			logBase := filepath.Join(dir, fmt.Sprintf("%s-%d", strings.ReplaceAll(c.name, "/", "_"), seed))
			cmd := exec.Command(os.Args[0], "-test.run=^TestRaceProgramEdges$", "-test.count=1", "-test.timeout=5m")
			cmd.Env = append(os.Environ(), raceCaseEnv+"="+c.name+"@"+fmt.Sprint(seed), sched.RaceEnv+"=1",
				"GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
			out, _ := cmd.CombinedOutput() // it fails when the detector reports: expected
			if strings.Contains(string(out), "RACECASE-ERR") {
				t.Errorf("%s seed %d: %s", c.name, seed, out)
			}
			user := false
			for _, r := range readRaceLogs(t, logBase) {
				if r.user {
					user = true
				} else {
					kit[r.key]++
				}
			}
			ty.seeds++
			if user {
				ty.reported++
			}
		}
	}
	for _, c := range raceCases {
		ty := results[c.name]
		if ok := (c.racy && ty.reported == ty.seeds) || (!c.racy && ty.reported == 0); !ok {
			t.Errorf("%s (racy=%v): the program's race reported in %d of %d seeds", c.name, c.racy, ty.reported, ty.seeds)
		}
	}
	keys := make([]string, 0, len(kit))
	for k := range kit {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Logf("not the program's (the filter's): %d reports: %s", kit[k], k)
	}
}

func runRaceCase(t *testing.T, spec string) {
	name, seedStr, _ := strings.Cut(spec, "@")
	var seed uint64
	fmt.Sscan(seedStr, &seed)
	for _, c := range raceCases {
		if c.name == name {
			r := simworld.Run(simworld.Options{Seed: seed}, c.prog)
			if r.Err != nil {
				fmt.Printf("RACECASE-ERR %v\n", r.Err)
			}
			return
		}
	}
	fmt.Printf("RACECASE-ERR no case %q\n", name)
}

type raceReport struct {
	user bool // both accesses in this file
	key  string
}

var frameRe = regexp.MustCompile(`^\s+(\S+)\(.*\)\n\s+(\S+):(\d+)`)

// readRaceLogs parses the detector's log files for one child (log_path
// gets the pid appended).
func readRaceLogs(t *testing.T, base string) []raceReport {
	files, _ := filepath.Glob(base + ".*")
	var out []raceReport
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, block := range strings.Split(string(b), "==================") {
			if !strings.Contains(block, "WARNING: DATA RACE") {
				continue
			}
			sides := accessSides(block)
			if len(sides) != 2 {
				t.Logf("unparsed report:\n%s", block)
				continue
			}
			u0, u1 := strings.Contains(sides[0], "raceedges_race_test.go"), strings.Contains(sides[1], "raceedges_race_test.go")
			r := raceReport{user: u0 && u1}
			r.key = sides[0] + "  vs  " + sides[1]
			out = append(out, r)
		}
	}
	return out
}

// accessSides returns, for each of a report's two accesses, its top frame
// outside the runtime: "func file:line".
func accessSides(block string) []string {
	var sides []string
	parts := regexp.MustCompile(`(?m)^(Read|Write|Previous read|Previous write|Atomic read|Atomic write|Previous atomic read|Previous atomic write)[^\n]*:\n`).Split(block, -1)
	if len(parts) < 3 {
		return nil
	}
	for _, p := range parts[1:3] {
		lines := strings.Split(p, "\n")
		top := ""
		for i := 0; i+1 < len(lines); i++ {
			m := frameRe.FindStringSubmatch(lines[i] + "\n" + lines[i+1])
			if m == nil {
				continue
			}
			fn, file := m[1], m[2]
			if strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "internal/") || strings.HasPrefix(fn, "sync/atomic.") {
				continue
			}
			top = fn + " " + filepath.Base(file) + ":" + m[3]
			break
		}
		sides = append(sides, top)
	}
	return sides
}
