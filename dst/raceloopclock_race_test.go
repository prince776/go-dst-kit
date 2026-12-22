//go:build race

package dst_test

// Rule L's guard ([race-loop-no-task-clock]): the run's loop never takes
// a task's clock, whatever the callbacks it runs between steps do. Each
// case is the same racy program, A writes b.x and B reads it later with
// nothing of Go's ordering them, plus one kind of loop callback that runs
// between A's write and B's read and touches what A touched: a sleep's
// wake, a timer's or ticker's send, an AfterFunc, a Cond's timeout, a
// context's deadline (A having used the context's Done, Cause, AfterDone,
// a std child or Err), an AfterStep check (an atomic load, a sync.Mutex),
// a device's timer, a fork, and a scheduler timer from AtGo. If the loop
// took A's clock through it, the loop would hand it to B at B's wake
// (loopTok) and the race would go unreported. Each case runs in a child
// process with race detection on, as raceedges_race_test.go does; where
// the real World can run the program, its reference is the same program
// under plain -race, which must report the race too.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

// clockState is what a case's program and its in-between code share.
type clockState struct {
	b    box
	flag atomic.Int32
	mu   sync.Mutex
	n    int // the AfterStep checks' own state
}

// clockCase: prog runs A (touch, after writing b.x) and B (a read 5ms on)
// through probe; check, if set, is the loop's AfterStep (in the
// reference, a goroutine of its own at 2ms); real is false where the real
// World can't run the program (a device's timer, a fork, AtGo). A safe
// case must report nothing of this file's.
type clockCase struct {
	name    string
	real    bool
	safe    bool
	check   func(st *clockState)
	device  bool // over racedev's NotifyDisk, whose watchers run from a device timer
	forks   []sched.Fork
	leaks   bool // leak tracking on (dst.Opened registers)
	lockdep bool // lock-order detection on
	prog    func(w *dst.World, st *clockState)
}

// kitProbe is probe with kit calls on both sides: A calls a after its
// write, B calls b before its read. The kit's own sync inside them (its
// atomics, mutexes, maps) must not order B after A.
func kitProbe(w *dst.World, st *clockState, a, b func()) {
	wait2(w, func() {
		st.b.x = 1
		a()
	}, func() {
		w.Sleep(5 * time.Millisecond)
		b()
		_ = st.b.x
	})
}

// openedRes is a resource a kitProbe side registers with dst.Opened.
type openedRes struct{ trk dst.Tracker }

// kitOps are the kit calls a program task makes in the kit-* cases, by
// name; each case runs one on both sides.
var kitOps = []struct {
	name string
	op   func(w *dst.World, side string)
}{
	{"newprocess", func(w *dst.World, side string) { // the machine count (an atomic the watcher reads)
		t := sched.CurrentTask()
		t.Sched().NewProcess(t.Machine.Host(), side)
	}},
	{"mark", func(w *dst.World, side string) { sched.CurrentTask().Sched().Mark(side) }},
	{"logf", func(w *dst.World, side string) { sched.CurrentTask().Sched().Logf("kit call %s", side) }},
	{"points", func(w *dst.World, side string) {
		_ = dst.Buggify(w, "kit."+side)
		_ = dst.Inject(w, "kit."+side)
		dst.Work(w, "kit."+side, time.Microsecond)
	}},
	{"now-rand", func(w *dst.World, side string) { _ = w.Now(); _ = w.Rand().Int64() }},
	{"opened", func(w *dst.World, side string) { // the leak registry, tinyTypes
		r := &openedRes{}
		r.trk = dst.Opened(w, "kit res", side, r)
		r.trk.Use("Read")
		r.trk.Close()
	}},
	{"call", func(w *dst.World, side string) { // dst.Call: the fault decision, a Call's leak tracking
		_, _ = dst.Call(w, context.Background(), "kit.call", dst.Errors{}, func(ctx context.Context) (int, error) {
			r := &openedRes{}
			r.trk = dst.Opened(dst.FromContext(ctx), "kit res", side, r)
			r.trk.Close()
			return 1, nil
		})
	}},
	{"own-mutex", func(w *dst.World, side string) { // each side its own lock: lockdep's graph is shared
		var mu, mu2 dst.Mutex
		mu.Lock()
		mu2.Lock()
		mu2.Unlock()
		mu.Unlock()
	}},
	{"file", func(w *dst.World, side string) { // the World layer's tracking
		if f, err := w.FS().OpenFile(side, os.O_RDWR|os.O_CREATE, 0o644); err == nil {
			f.Close()
		}
	}},
}

// probe is every case's racy pair: A writes b.x, then touch; B reads it
// 5ms on, ordered after A by nothing in Go.
func probe(w *dst.World, st *clockState, touch func()) {
	wait2(w, func() {
		st.b.x = 1
		touch()
	}, func() {
		w.Sleep(5 * time.Millisecond)
		_ = st.b.x
	})
}

func deadlineCase(name string, touch func(ctx context.Context)) clockCase {
	return clockCase{name: name, real: true, prog: func(w *dst.World, st *clockState) {
		ctx, cancel := dst.WithTimeout(w, context.Background(), 2*time.Millisecond)
		defer cancel()
		probe(w, st, func() { touch(ctx) })
	}}
}

func clockCases() []clockCase {
	return append(baseClockCases(), kitClockCases()...)
}

// kitClockCases: kit calls only between A's write and B's read, one kind
// per case, with no detector, leak tracking, and lock-order detection on: the kit's own atomics, locks
// and maps (the machine count, coverage, the log, fault points, the leak
// registry, the World layer) order nothing.
func kitClockCases() []clockCase {
	var cs []clockCase
	for _, k := range kitOps {
		for _, det := range []string{"", "+leaks", "+lockdep"} {
			name := "kit-" + k.name + det
			cs = append(cs, clockCase{name: name, leaks: det == "+leaks", lockdep: det == "+lockdep", prog: func(w *dst.World, st *clockState) {
				kitProbe(w, st, func() { k.op(w, "a") }, func() { k.op(w, "b") })
			}})
		}
	}
	return cs
}

func baseClockCases() []clockCase {
	return []clockCase{
		{name: "control", real: true, prog: func(w *dst.World, st *clockState) { probe(w, st, func() {}) }},
		// The kit's own callbacks.
		{name: "sleep-wake", real: true, prog: func(w *dst.World, st *clockState) {
			probe(w, st, func() { w.Sleep(time.Millisecond) })
		}},
		{name: "timer-send", real: true, prog: func(w *dst.World, st *clockState) {
			probe(w, st, func() { w.NewTimer(time.Millisecond).C.Recv() })
		}},
		{name: "ticker-send", real: true, prog: func(w *dst.World, st *clockState) {
			probe(w, st, func() {
				tk := w.NewTicker(time.Millisecond)
				tk.C.Recv()
				tk.Stop()
			})
		}},
		{name: "afterfunc", real: true, prog: func(w *dst.World, st *clockState) {
			probe(w, st, func() { w.AfterFunc(time.Millisecond, func() {}) })
		}},
		{name: "cond-timeout", real: true, prog: func(w *dst.World, st *clockState) {
			var mu dst.Mutex
			c := dst.NewCond(&mu)
			probe(w, st, func() {
				mu.Lock()
				c.WaitAsFor("probe", time.Millisecond)
				mu.Unlock()
			})
		}},
		// A context's deadline: its cancel runs the context package's code
		// (the inner context's mutex A took).
		deadlineCase("deadline-done", func(ctx context.Context) { _ = ctx.Done() }),
		deadlineCase("deadline-cause", func(ctx context.Context) { _ = context.Cause(ctx) }),
		deadlineCase("deadline-afterdone", func(ctx context.Context) { dst.AfterDone(ctx, func() {}) }),
		deadlineCase("deadline-std-child", func(ctx context.Context) {
			_, cancel := context.WithCancel(ctx)
			_ = cancel
		}),
		deadlineCase("deadline-err", func(ctx context.Context) { _ = ctx.Err() }),
		// An AfterStep check: the program's sync, seen.
		{name: "afterstep-atomic", real: true,
			check: func(st *clockState) { st.flag.Load() },
			prog: func(w *dst.World, st *clockState) {
				probe(w, st, func() { st.flag.Store(1) })
			}},
		// The checks are one observer: each after the one before, so a
		// check's own state (a counter) is no race; nor is B's read.
		{name: "afterstep-stateful", real: true, safe: true,
			check: func(st *clockState) { st.n++ },
			prog: func(w *dst.World, st *clockState) {
				wait2(w, func() { w.Sleep(time.Millisecond) }, func() { w.Sleep(2 * time.Millisecond) })
			}},
		{name: "afterstep-mutex", real: true,
			check: func(st *clockState) { st.mu.Lock(); st.mu.Unlock() },
			prog: func(w *dst.World, st *clockState) {
				probe(w, st, func() { st.mu.Lock(); st.mu.Unlock() })
			}},
		// A device's timer whose callback (a watcher) takes A's mutex.
		{name: "device-timer", device: true, prog: func(w *dst.World, st *clockState) {
			type watcher interface{ Watch(func(string)) }
			wt, ok := dst.As[watcher](w.FS())
			if !ok {
				panic("no watcher")
			}
			wt.Watch(func(string) { st.mu.Lock(); st.mu.Unlock() })
			probe(w, st, func() {
				st.mu.Lock()
				st.mu.Unlock()
				timerPocFile(w, "c.txt", "x").Close()
			})
		}},
		// A fork (the scheduler's hook) between A's write and B's read.
		{name: "fork", forks: []sched.Fork{{Step: 3, Seed: 99}}, prog: func(w *dst.World, st *clockState) {
			probe(w, st, func() { w.Sleep(time.Millisecond) })
		}},
		// Kit calls only between A's write and B's read: the kit's own
		// atomics, locks and maps (the machine count, coverage, the log,
		// fault points, the leak registry, the World layer) order nothing.
		// A scheduler timer from AtGo (a harness's, as dsttest's grace
		// kill) whose callback takes A's mutex; armed by the run's main
		// task, so its arming carries nothing of A's.
		{name: "atgo-callback", prog: func(w *dst.World, st *clockState) {
			t := sched.CurrentTask()
			m := t.Machine
			t.Sched().AtGo(m.Inc(), m.TrueAfter(2*time.Millisecond), func() { st.mu.Lock(); st.mu.Unlock() })
			probe(w, st, func() { st.mu.Lock(); st.mu.Unlock() })
		}},
	}
}

const loopClockEnv = "DST_RACELOOPCLOCK"

// Verifies: [race-loop-no-task-clock]
// Fails if: with race detection on, a task's write and a later task's
// unsynchronized read go unreported in any seed because a loop callback
// in between (a sleep's wake, a timer's or ticker's send, an AfterFunc, a
// Cond's timeout, a context's deadline after A used the context, an
// AfterStep check taking A's atomic or mutex, a device's timer, a fork,
// an AtGo timer) carried A's clock to the loop and the loop to B, or kit
// calls on both sides (kit-calls: NewProcess and Task.String, Mark, Logf,
// Buggify, Inject, Now, Rand, Opened with Use and Close, dst.Call, each
// side's own Mutex, a file of the World layer; with no detector, leak
// tracking or lock-order detection on) ordered B after A; or the
// program's reference under plain -race doesn't report it; or, the safe
// case, two AfterStep checks' own state reported (the checks unordered
// with each other). (Hand-broken:
// the context's deadline back on the loop (AtFor) leaves every
// deadline-* case but deadline-err unreported; AfterStep back on the
// loop leaves afterstep-atomic and afterstep-mutex unreported; AtGo as
// AtFor leaves atgo-callback unreported; without the checks' chain
// afterstep-stateful reports; Opened's Register unhidden leaves
// kit-opened+leaks unreported in every seed.)
func TestRaceLoopTakesNoTaskClock(t *testing.T) {
	if spec := os.Getenv(loopClockEnv); spec != "" {
		runLoopClockCase(spec)
		return
	}
	dir := t.TempDir()
	run := func(c clockCase, mode string, seed uint64) (int, string) {
		label := fmt.Sprintf("%s %s %d", c.name, mode, seed)
		logBase := filepath.Join(dir, strings.NewReplacer("/", "_", " ", "_").Replace(label))
		cmd := exec.Command(os.Args[0], "-test.run=^TestRaceLoopTakesNoTaskClock$", "-test.count=1", "-test.timeout=5m")
		cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%s@%s@%d", loopClockEnv, c.name, mode, seed),
			"GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
		if mode == "sim" {
			cmd.Env = append(cmd.Env, sched.RaceEnv+"=1")
		}
		out, _ := cmd.CombinedOutput()
		if strings.Contains(string(out), "LOOPCLOCK-ERR") {
			return -1, string(out)
		}
		mine := 0
		for _, r := range readRaceLogs(t, logBase) {
			a, b, _ := strings.Cut(r.key, "  vs  ")
			if strings.Contains(a, " raceloopclock_race_test.go:") && strings.Contains(b, " raceloopclock_race_test.go:") {
				mine++
			}
		}
		return mine, ""
	}
	for _, c := range clockCases() {
		if c.real {
			n, errOut := run(c, "real", 1)
			if (n == 0) != c.safe && errOut == "" {
				n, errOut = run(c, "real", 1) // the detector's own noise: once more
			}
			if errOut != "" {
				t.Errorf("%s real: %s", c.name, errOut)
			} else if n == 0 && !c.safe {
				t.Errorf("%s: the real World's reference under plain -race doesn't report the race", c.name)
			} else if n > 0 && c.safe {
				t.Errorf("%s: the real World's reference under plain -race reports a race", c.name)
			}
		}
		reported, seeds := 0, 0
		for _, seed := range raceSeeds() {
			n, errOut := run(c, "sim", seed)
			if errOut != "" {
				t.Errorf("%s seed %d: %s", c.name, seed, errOut)
				continue
			}
			seeds++
			if n > 0 {
				reported++
			}
		}
		if c.safe && reported > 0 {
			t.Errorf("%s: a race reported in %d of %d seeds: the AfterStep checks unordered with each other", c.name, reported, seeds)
		} else if !c.safe && reported != seeds {
			t.Errorf("%s: the program's race reported in %d of %d seeds: the loop carried A's clock to B", c.name, reported, seeds)
		}
	}
}

func runLoopClockCase(spec string) {
	parts := strings.Split(spec, "@")
	if len(parts) != 3 {
		fmt.Printf("LOOPCLOCK-ERR bad spec %q\n", spec)
		return
	}
	var seed uint64
	fmt.Sscan(parts[2], &seed)
	for _, c := range clockCases() {
		if c.name != parts[0] {
			continue
		}
		st := &clockState{}
		if parts[1] == "real" {
			w := realworld.New(realworld.Options{})
			if c.check != nil {
				// One observer goroutine, as the checks between steps.
				go func() {
					for range 3 {
						time.Sleep(time.Millisecond)
						c.check(st)
					}
				}()
			}
			c.prog(w, st)
			time.Sleep(10 * time.Millisecond) // the check's goroutine, done
			return
		}
		opts := simworld.Options{Seed: seed, Forks: c.forks, Leaks: c.leaks, Lockdep: c.lockdep}
		if c.check != nil {
			opts.AfterStep = func() error { c.check(st); return nil }
		}
		s := simworld.New(opts)
		s.S.Points = points.New(seed, nil)
		s.S.Points.SetActive(true)
		var mo simworld.MachineOptions
		if c.device {
			mo.NewDisk = func(env *devenv.Env, mount string) device.Disk {
				return racedev.NewNotifyDisk(env, simdisk.New(env, env.Defaults.(simdisk.Options)))
			}
		}
		s.AddMachine("main", mo)
		r := s.Run(func(w *dst.World) { c.prog(w, st) })
		if r.Err != nil {
			fmt.Printf("LOOPCLOCK-ERR %v\n", r.Err)
		}
		s.Release()
		return
	}
	fmt.Printf("LOOPCLOCK-ERR no case %q\n", parts[0])
}
