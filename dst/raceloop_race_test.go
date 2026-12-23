//go:build race

package dst_test

// Race detection on a lock's loop path (dst's sync.go, Mutex.loopAcquired
// and loopRaceBug): a callback between steps takes a lock's loop path
// (Scheduler.OnLoop). Under race detection every callback that runs the
// program's code, an AfterStep check as a device timer's, runs on a fire
// goroutine of its own, never on the loop (rule L,
// [race-loop-no-task-clock]), whose sync is Go's; the run's loop itself
// taking one is a kit bug. Each case runs in a child process with race
// detection on, as raceedges_race_test.go does.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// loopLockCase: a program (tasks A and B sharing b.x) and what the loop
// or a device timer's callback does with the program's locks in between.
type loopLockCase struct {
	name string
	racy bool
	fire bool // through a device timer's callback (racedev's NotifyDisk); else the loop's AfterStep
	prog func(w *dst.World, locks *loopLocks)
}

// loopLocks are the program's locks the in-between code takes.
type loopLocks struct {
	mu dst.Mutex
	rw dst.RWMutex
}

// touch takes and releases every lock, through every loop path (Lock,
// TryLock, RLock, TryRLock), as a callback between steps may: only when
// no task holds them (a loop Lock of a held lock is misuse).
func (l *loopLocks) touch() {
	if l.mu.TryLock() {
		l.mu.Unlock()
		l.mu.Lock()
		l.mu.Unlock()
	}
	if l.rw.TryLock() {
		l.rw.Unlock()
		l.rw.Lock()
		l.rw.Unlock()
	}
	if l.rw.TryRLock() {
		l.rw.RUnlock()
		l.rw.RLock()
		l.rw.RUnlock()
	}
}

func loopLockCases() []loopLockCase {
	// A writes under the lock; B reads under it (or, racy, without it).
	// In between (each step for the loop; at 1ms for a timer), the
	// in-between code takes the lock and releases it.
	mutexProg := func(locked bool) func(w *dst.World, l *loopLocks) {
		return func(w *dst.World, l *loopLocks) {
			b := &box{}
			wait2(w, func() {
				l.mu.Lock()
				b.x = 1
				l.mu.Unlock()
			}, func() {
				w.Sleep(3 * time.Millisecond)
				if locked {
					l.mu.Lock()
					defer l.mu.Unlock()
				}
				_ = b.x
			})
		}
	}
	rwProg := func(locked bool) func(w *dst.World, l *loopLocks) {
		return func(w *dst.World, l *loopLocks) {
			b := &box{}
			wait2(w, func() {
				l.rw.Lock()
				b.x = 1
				l.rw.Unlock()
			}, func() {
				w.Sleep(3 * time.Millisecond)
				if locked {
					l.rw.RLock()
					defer l.rw.RUnlock()
				}
				_ = b.x
			})
		}
	}
	return []loopLockCase{
		{"loop/mutex-safe", false, false, mutexProg(true)},
		{"loop/mutex-racy", true, false, mutexProg(false)},
		{"loop/rwmutex-safe", false, false, rwProg(true)},
		{"loop/rwmutex-racy", true, false, rwProg(false)},
		{"fire/mutex-safe", false, true, mutexProg(true)},
		{"fire/mutex-racy", true, true, mutexProg(false)},
		{"fire/rwmutex-safe", false, true, rwProg(true)},
		{"fire/rwmutex-racy", true, true, rwProg(false)},
	}
}

const loopLockEnv = "DST_RACELOOPLOCK"

// Verifies: [race-loop-locks]
// Fails if: with race detection on, a program's two critical sections
// under one dst.Mutex or dst.RWMutex report a race because the run's loop
// (an AfterStep callback) or a device timer's callback took and released
// the lock in between (the loop's release erasing the previous holder's,
// or the fire goroutine's Lock not acquiring), or the unlocked twin goes
// unreported. Over a built-in base disk and a user-written one for the
// timer cases. The loop/* cases' AfterStep runs on a fire goroutine too
// ([race-loop-no-task-clock]). (Hand-broken: no acquire on the fire
// goroutine's lock reports fire/mutex-safe and fire/rwmutex-safe.)
func TestRaceLoopLocks(t *testing.T) {
	if spec := os.Getenv(loopLockEnv); spec != "" {
		runLoopLockCase(spec)
		return
	}
	dir := t.TempDir()
	for _, c := range loopLockCases() {
		devs := []string{"builtin"}
		if c.fire {
			devs = append(devs, "user")
		}
		for _, dev := range devs {
			reported, seeds := 0, 0
			for _, seed := range raceSeeds() {
				label := fmt.Sprintf("%s %s seed %d", c.name, dev, seed)
				logBase := filepath.Join(dir, strings.NewReplacer("/", "_", " ", "_").Replace(label))
				cmd := exec.Command(os.Args[0], "-test.run=^TestRaceLoopLocks$", "-test.count=1", "-test.timeout=5m")
				cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%s@%s@%d", loopLockEnv, c.name, dev, seed),
					sched.RaceEnv+"=1", "GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
				out, _ := cmd.CombinedOutput()
				if strings.Contains(string(out), "LOOPLOCK-ERR") {
					t.Errorf("%s: %s", label, out)
					continue
				}
				seeds++
				mine := 0
				for _, r := range readRaceLogs(t, logBase) {
					a, b, _ := strings.Cut(r.key, "  vs  ")
					if loopLockFile(a) && loopLockFile(b) {
						mine++
						if testing.Verbose() {
							t.Logf("%s: %s", label, r.key)
						}
					}
				}
				if mine > 0 {
					reported++
				}
			}
			if ok := (c.racy && reported == seeds) || (!c.racy && reported == 0); !ok {
				t.Errorf("%s %s (racy=%v): the program's race reported in %d of %d seeds", c.name, dev, c.racy, reported, seeds)
			}
		}
	}
}

func loopLockFile(s string) bool { return strings.Contains(s, " raceloop_race_test.go:") }

func runLoopLockCase(spec string) {
	parts := strings.Split(spec, "@")
	if len(parts) != 3 {
		fmt.Printf("LOOPLOCK-ERR bad spec %q\n", spec)
		return
	}
	var seed uint64
	fmt.Sscan(parts[2], &seed)
	for _, c := range loopLockCases() {
		if c.name != parts[0] {
			continue
		}
		l := &loopLocks{}
		opts := simworld.Options{Seed: seed}
		if !c.fire {
			opts.AfterStep = func() error { l.touch(); return nil }
		}
		user := parts[1] == "user"
		mo := simworld.MachineOptions{NewDisk: func(env *devenv.Env, mount string) device.Disk {
			var base device.Disk
			if user {
				base = blobfs.New(env, blobfs.Bugs{})
			} else {
				base = simdisk.New(env, env.Defaults.(simdisk.Options))
			}
			return racedev.NewNotifyDisk(env, base)
		}}
		s := simworld.New(opts)
		s.AddMachine("main", mo)
		r := s.Run(func(w *dst.World) {
			if c.fire {
				type watcher interface{ Watch(func(string)) }
				wt, ok := dst.As[watcher](w.FS())
				if !ok {
					panic("no watcher")
				}
				wt.Watch(func(string) { l.touch() })
				// A third task arms the device's timer (1ms on), so the
				// arming edge carries neither A's nor B's history.
				w.Go(func() { timerPocFile(w, "c.txt", "x").Close() })
			}
			c.prog(w, l)
		})
		if r.Err != nil {
			fmt.Printf("LOOPLOCK-ERR %v\n", r.Err)
		}
		s.Release()
		return
	}
	fmt.Printf("LOOPLOCK-ERR no case %q\n", parts[0])
}

const loopBugEnv = "DST_RACELOOPBUG"

// loopBugOps take each lock through each of its loop paths.
var loopBugOps = map[string]func(l *loopLocks){
	"mutex-lock":    func(l *loopLocks) { l.mu.Lock(); l.mu.Unlock() },
	"mutex-trylock": func(l *loopLocks) { l.mu.TryLock(); l.mu.Unlock() },
	"rw-lock":       func(l *loopLocks) { l.rw.Lock(); l.rw.Unlock() },
	"rw-trylock":    func(l *loopLocks) { l.rw.TryLock(); l.rw.Unlock() },
	"rw-rlock":      func(l *loopLocks) { l.rw.RLock(); l.rw.RUnlock() },
	"rw-tryrlock":   func(l *loopLocks) { l.rw.TryRLock(); l.rw.RUnlock() },
}

// Verifies: [race-loop-locks] (the run's loop itself)
// Fails if: under race detection, the run's loop (not a fire goroutine)
// taking a program's dst.Mutex or dst.RWMutex, through any of its loop
// paths, doesn't fail the run with a KitBugError; or, the negative case,
// the same lock taken by an AfterStep check (a fire goroutine) does.
// The loop is reached through the test-only hook sched.RacePlant.LoopStep,
// as nothing of the kit's takes a program's lock there.
func TestRaceLoopLockIsKitBug(t *testing.T) {
	if spec := os.Getenv(loopBugEnv); spec != "" {
		op, where, _ := strings.Cut(spec, "@")
		l := &loopLocks{}
		touched := false
		f := func() {
			if touched {
				loopBugOps[op](l)
			}
		}
		opts := simworld.Options{Seed: 1}
		if where == "loop" {
			sched.RacePlant.LoopStep = f
		} else {
			opts.AfterStep = func() error { f(); return nil }
		}
		r := simworld.Run(opts, func(w *dst.World) {
			l.mu.Lock()
			l.mu.Unlock()
			l.rw.Lock()
			l.rw.Unlock()
			touched = true
			w.Sleep(time.Millisecond)
		})
		var kb *sched.KitBugError
		fmt.Printf("LOOPBUG kitbug=%v err=%v\n", errors.As(r.Err, &kb), r.Err)
		return
	}
	for op := range loopBugOps {
		for _, where := range []string{"loop", "afterstep"} {
			cmd := exec.Command(os.Args[0], "-test.run=^TestRaceLoopLockIsKitBug$", "-test.count=1", "-test.timeout=5m")
			cmd.Env = append(os.Environ(), loopBugEnv+"="+op+"@"+where, sched.RaceEnv+"=1",
				"GORACE=halt_on_error=0 log_path="+filepath.Join(t.TempDir(), "race"))
			out, _ := cmd.CombinedOutput()
			want := where == "loop"
			if got := strings.Contains(string(out), "LOOPBUG kitbug=true"); got != want || !strings.Contains(string(out), "LOOPBUG") {
				t.Errorf("%s from the %s: kit bug=%v, want %v:\n%s", op, where, got, want, out)
			}
		}
	}
}
