//go:build race

package dst_test

// Race detection's timer edge (DESIGN-RACE §4.7): a device's own timer
// (sim.Env.After) touching memory the program reaches. Go orders an
// AfterFunc callback after the timer's arming and before nothing else
// ($GOROOT/src/runtime/time.go: racerelease in newTimer and Reset,
// raceacquirectx in unlockAndRun); race detection must too. Each case
// runs on a built-in base disk (simdisk) and a user-written one
// (internal/racecorpus's blobfs) under the same user-style device
// (internal/racecorpus/racedev's timers.go), in a child process with
// race detection on, as raceedges_race_test.go does.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// What a timer case expects of the program's planted pair.
const (
	timerCaught = "caught" // reported in every run
	timerQuiet  = "quiet"  // no report with an access of this file
	// A documented limit (DESIGN-RACE §9, limit 1): the planted pair
	// reported in every run with both sides device code (the first
	// marker frame below each access is devmark.Call or devmark.Go),
	// which the filter drops (§4.8 rule 1): missed.
	timerDevicePair = "device-pair"
)

type timerCase struct {
	name   string
	expect string
	// planted: the pair the case plants, by the two sides' top frames
	// (accessSides): the program's access (this file) against the
	// device timer's (racedev's timers.go), or for notify, the program's
	// callback against itself.
	planted func(a, b string) bool
	disk    func(env *devenv.Env, base device.Disk) device.Disk
	prog    func(w *dst.World)
}

func timerFile(s string) bool { return strings.Contains(s, " racetimer_race_test.go:") }
func timerDev(s string) bool  { return strings.Contains(s, " timers.go:") }

// timerRewrite: the program's access against the device timer a
// MmapRead armed (scrub's and loopscrub's rewrite of the leaked cache).
// Not loopscrub's fill of the cache (NewLoopScrubFile.func1, from the
// timer its open armed): the device's own sync.Mutex orders the fill
// before MmapRead hands the cache out, in Go and here.
func timerRewrite(a, b string) bool {
	rw := func(s string) bool {
		return timerDev(s) && (strings.Contains(s, "(*scrubFile).MmapRead.func1 ") ||
			strings.Contains(s, "(*loopScrubFile).MmapRead.func2 "))
	}
	return timerFile(a) && rw(b) || timerFile(b) && rw(a)
}

// timerSame: both sides are one function of this file (the callback
// against itself), not the callback against the program's setup.
func timerSame(a, b string) bool {
	return timerFile(a) && timerFile(b) && strings.Fields(a)[0] == strings.Fields(b)[0]
}

func useByte(byte) {}

// timerPocFile is a file of w's holding content, at offset 0.
func timerPocFile(w *dst.World, name, content string) dst.File {
	f, err := w.FS().OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		panic(err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		panic(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		panic(err)
	}
	return f
}

func timerCases() []timerCase {
	scrub := func(leak bool) func(env *devenv.Env, base device.Disk) device.Disk {
		return func(env *devenv.Env, base device.Disk) device.Disk {
			return &racedev.ScrubDisk{Disk: base, Env: env, Leak: leak}
		}
	}
	loopScrub := func(cp bool) func(env *devenv.Env, base device.Disk) device.Disk {
		return func(env *devenv.Env, base device.Disk) device.Disk {
			return &racedev.LoopScrubDisk{Disk: base, Env: env, Copy: cp}
		}
	}
	loopFill := func(env *devenv.Env, base device.Disk) device.Disk {
		return &racedev.LoopScrubDisk{Disk: base, Env: env, FillOnly: true}
	}
	notify := func(env *devenv.Env, base device.Disk) device.Disk { return racedev.NewNotifyDisk(env, base) }
	// The device's timer writes memory it leaked (MmapRead) 1ms after
	// the call; the program reads it after sleeping past the timer (a
	// sleep is no synchronisation) or before the timer fires.
	scrubAfter := func(w *dst.World) {
		f := timerPocFile(w, "poc.txt", "hello")
		data, _, _ := dst.MmapRead(f)
		w.Sleep(5 * time.Millisecond)
		useByte(data[0])
		f.Close()
	}
	scrubBefore := func(w *dst.World) {
		f := timerPocFile(w, "poc.txt", "hello")
		data, _, _ := dst.MmapRead(f)
		useByte(data[0])
		w.Sleep(5 * time.Millisecond)
		f.Close()
	}
	// The leaked cache is built by a device timer at open, so no task's
	// device call ever wrote it: only the device's timers and the
	// program touch it.
	loopScrubProg := func(before bool) func(w *dst.World) {
		return func(w *dst.World) {
			f := timerPocFile(w, "poc.txt", "hello")
			w.Sleep(time.Millisecond)
			data, _, _ := dst.MmapRead(f)
			if before {
				useByte(data[0])
			}
			w.Sleep(5 * time.Millisecond)
			if !before {
				useByte(data[0])
			}
			f.Close()
		}
	}
	// A change-notification device calls the program's callback from its
	// timer: two writes, two timers, two callbacks bumping the program's
	// counter, unlocked (racy in Go, as two time.AfterFunc callbacks) or
	// under a sync.Mutex. The program wrote the counter and registered
	// the callback before the writes that arm the timers.
	type watcher interface{ Watch(func(string)) }
	notifyProg := func(locked bool) func(w *dst.World) {
		return func(w *dst.World) {
			wt, ok := dst.As[watcher](w.FS())
			if !ok {
				panic("no watcher")
			}
			b := &box{}
			var mu sync.Mutex
			wt.Watch(func(string) {
				if locked {
					mu.Lock()
					defer mu.Unlock()
				}
				b.x++
			})
			wr := func(name string) func() {
				return func() { timerPocFile(w, name, "x").Close() }
			}
			wait2(w, wr("a.txt"), wr("b.txt"))
			w.Sleep(5 * time.Millisecond)
		}
	}
	return []timerCase{
		{name: "scrub-timer-then-read-racy", expect: timerCaught, planted: timerRewrite, disk: scrub(true), prog: scrubAfter},
		{name: "scrub-read-then-timer-racy", expect: timerCaught, planted: timerRewrite, disk: scrub(true), prog: scrubBefore},
		{name: "scrub-safe", expect: timerQuiet, disk: scrub(false), prog: scrubAfter},
		{name: "loopscrub-timer-then-read-racy", expect: timerCaught, planted: timerRewrite, disk: loopScrub(false), prog: loopScrubProg(false)},
		{name: "loopscrub-read-then-timer-racy", expect: timerCaught, planted: timerRewrite, disk: loopScrub(false), prog: loopScrubProg(true)},
		// loopscrub without the rewrite: the device's timer fills the
		// cache under the device's own mutex, MmapRead hands it out under
		// it, nothing writes it after. Quiet in Go, by the mutex: the
		// timer's unlock must be seen. (Not in the POC's corpus; a timer
		// whose sync is hidden reports it.)
		{name: "loopfill-leak-safe", expect: timerQuiet, disk: loopFill, prog: loopScrubProg(false)},
		{name: "loopscrub-safe", expect: timerQuiet, disk: loopScrub(true), prog: loopScrubProg(false)},
		// Limit 1 (DESIGN-RACE §9): the program's callback, called from
		// the device's timer, runs as device code. The two callbacks run
		// on two goroutines, as two time.AfterFunc callbacks do, so the
		// detector reports their race, but both sides are device code and
		// the filter drops it: missed.
		{name: "notify-callback-racy", expect: timerDevicePair, planted: timerSame, disk: notify, prog: notifyProg(false)},
		{name: "notify-callback-safe", expect: timerQuiet, disk: notify, prog: notifyProg(true)},
	}
}

const timerCaseEnv = "DST_RACETIMERCASE"

// Verifies: [race-device-timer]
// Fails if: with race detection on, over a built-in base disk and a
// user-written one, a device timer's write to memory it leaked goes
// unreported against the program's read after the timer
// (scrub-timer-then-read: the timer's writes ordered before the tasks'
// later steps) or before it (scrub-read-then-timer: every task's history
// ordered before the timer), or a timer's callback reports against what
// the program did before arming it (notify-callback-safe: Go's arming
// edge missing), or a timer's write the device's own lock orders before
// a later device call reports against the program's use of what that
// call returned (loopfill-leak-safe: the timer's sync hidden), or a safe
// twin reports; or the pinned notify pair moves (two callbacks' race,
// both sides device code); or the race filter (internal/racereport) keeps
// none of a caught case's planted reports, keeps a report of a quiet
// case, or keeps the notify pair (limit 1: rule 1 drops it).
// (Hand-broken: no arming release misses scrub x4 and reports in
// notify-callback-safe; the callback taking every task's clock misses
// the read-then-timer cases; device timers on the loop miss scrub x4 and
// loopscrub-timer-then-read; the callback's sync hidden reports
// loopfill-leak-safe; the loop taking the callback's clock misses the
// timer-then-read cases.)
func TestRaceDeviceTimers(t *testing.T) {
	if spec := os.Getenv(timerCaseEnv); spec != "" {
		runTimerCase(spec)
		return
	}
	dir := t.TempDir()
	for _, c := range timerCases() {
		for _, dev := range []string{"builtin", "user"} {
			for _, seed := range raceSeeds() {
				label := fmt.Sprintf("%s %s seed %d", c.name, dev, seed)
				logBase := filepath.Join(dir, strings.NewReplacer("/", "_", " ", "_").Replace(label))
				cmd := exec.Command(os.Args[0], "-test.run=^TestRaceDeviceTimers$", "-test.count=1", "-test.timeout=5m")
				cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%s@%s@%d", timerCaseEnv, c.name, dev, seed),
					sched.RaceEnv+"=1", "GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
				out, _ := cmd.CombinedOutput()
				if strings.Contains(string(out), "TIMERCASE-ERR") {
					t.Errorf("%s: %s", label, out)
					continue
				}
				mine, planted := 0, 0
				devPairs, plantedKept, kept, rule1 := 0, 0, 0, 0
				for _, r := range timerReports(t, logBase) {
					if !timerFile(r.top[0]) && !timerFile(r.top[1]) {
						continue
					}
					mine++
					if r.verdict.Keep {
						kept++
					}
					if c.planted != nil && c.planted(r.top[0], r.top[1]) {
						planted++
						if r.dev[0] && r.dev[1] {
							devPairs++
						}
						if r.verdict.Keep {
							plantedKept++
						}
						if r.verdict.Rule == 1 {
							rule1++
						}
					}
					if testing.Verbose() {
						t.Logf("%s: %s (device %v)  vs  %s (device %v)", label, r.top[0], r.dev[0], r.top[1], r.dev[1])
					}
				}
				switch c.expect {
				case timerCaught:
					if planted == 0 {
						t.Errorf("%s: the planted race went unreported (%d other reports with this file's access)", label, mine)
					} else if plantedKept == 0 {
						t.Errorf("%s: the filter dropped every report of the planted race (%d)", label, planted)
					}
				case timerQuiet:
					if mine > 0 {
						t.Errorf("%s: %d reports with the program's access in a safe program", label, mine)
					}
				case timerDevicePair:
					if planted == 0 || devPairs != planted || planted != mine {
						t.Errorf("%s: the pinned pair changed (%d of %d reports it, %d with both sides device code): update the case and the limits page", label, planted, mine, devPairs)
					}
					if kept > 0 || rule1 != planted {
						t.Errorf("%s: the filter kept %d reports, dropped %d of the %d planted by rule 1: limit 1 is the filter's rule 1 dropping them", label, kept, rule1, planted)
					}
				}
			}
		}
	}
}

// timerReport is a report's two accesses: each one's top frame
// (accessSides) and whether it is device code, as the race filter reads
// it: the first marker frame below the access is devmark.Call or
// devmark.Go (DESIGN-RACE §4.3).
type timerReport struct {
	top     [2]string
	dev     [2]bool
	verdict racereport.Verdict // the race filter's
}

var timerAccessRe = regexp.MustCompile(`(?m)^(Read|Write|Previous read|Previous write|Atomic read|Atomic write|Previous atomic read|Previous atomic write)[^\n]*:\n`)

// timerReports reads (and removes) a child's race logs.
func timerReports(t *testing.T, base string) []timerReport {
	files, _ := filepath.Glob(base + ".*")
	var out []timerReport
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		os.Remove(f)
		for _, block := range strings.Split(string(b), "==================") {
			if !strings.Contains(block, "WARNING: DATA RACE") {
				continue
			}
			sides, parts := accessSides(block), timerAccessRe.Split(block, -1)
			if len(sides) != 2 || len(parts) < 3 {
				t.Logf("unparsed report:\n%s", block)
				continue
			}
			var r timerReport
			for i := range 2 {
				r.top[i] = sides[i]
				r.dev[i] = timerDeviceSide(parts[i+1])
			}
			if reps := racereport.Parse("==================\n" + block + "\n==================\n"); len(reps) == 1 {
				r.verdict = timerRules.Classify(reps[0])
			} else {
				t.Errorf("the filter's parser read %d reports in:\n%s", len(reps), block)
			}
			out = append(out, r)
		}
	}
	return out
}

// timerRules are the race filter's rules, as dsttest's verdict's.
var timerRules = racereport.KitRules()

// timerDeviceSide reports whether an access's stack (top first) meets
// devmark.Call or devmark.Go before any other marker frame.
func timerDeviceSide(stack string) bool {
	for _, line := range strings.Split(stack, "\n") {
		fn := strings.TrimSpace(line)
		const mark = "/internal/devmark."
		i := strings.Index(fn, mark)
		if i < 0 {
			continue
		}
		fn = fn[i+len(mark):]
		if strings.HasPrefix(fn, "Call(") || strings.HasPrefix(fn, "Go(") {
			return true
		}
		if strings.HasPrefix(fn, "Prog(") {
			return false
		}
	}
	return false
}

func runTimerCase(spec string) {
	parts := strings.Split(spec, "@")
	if len(parts) != 3 {
		fmt.Printf("TIMERCASE-ERR bad spec %q\n", spec)
		return
	}
	var seed uint64
	fmt.Sscan(parts[2], &seed)
	for _, c := range timerCases() {
		if c.name != parts[0] {
			continue
		}
		user := parts[1] == "user"
		mo := simworld.MachineOptions{NewDisk: func(env *devenv.Env, mount string) device.Disk {
			var base device.Disk
			if user {
				base = blobfs.New(env, blobfs.Bugs{})
			} else {
				base = simdisk.New(env, env.Defaults.(simdisk.Options))
			}
			return c.disk(env, base)
		}}
		s := simworld.New(simworld.Options{Seed: seed})
		s.AddMachine("main", mo)
		r := s.Run(c.prog)
		if r.Err != nil {
			fmt.Printf("TIMERCASE-ERR %v\n", r.Err)
		}
		s.Release()
		return
	}
	fmt.Printf("TIMERCASE-ERR no case %q\n", parts[0])
}
