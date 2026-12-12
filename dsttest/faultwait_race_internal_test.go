//go:build race

package dsttest

// Race detection and the kit-side code a test writes that isn't a
// device: a fault of the test's own (its Wait runs unmarked in the fault
// loop's task, its Choose and Inject inside devmark.Call) and a fake
// service's op run by dst.Call on the service host's serve goroutine.
// Each case runs in a child with race detection on and its own race log;
// a report with an access in this file is the case's (the fault and the
// fake are this file's code, as the program is); any other is the
// devices' or the kit's (the filter's business).

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

// fwState is what a user-written fault keeps across its calls.
type fwState struct{ n int }

type fwFault struct{ st *fwState }

func (f fwFault) Name() string { return "probe.count" }
func (f fwFault) ForRun(*rand.Rand, fault.Run) fault.Injector {
	return &fwInj{st: f.st}
}

// fwInj counts in every method: Wait (unmarked, the fault loop's task),
// Choose and Inject (device calls), Undo.Do (a device call), Summary
// (the runner's, at the end).
type fwInj struct{ st *fwState }

func (i *fwInj) Wait(*rand.Rand) (time.Duration, bool) { i.st.n++; return 20 * time.Millisecond, true }
func (i *fwInj) Choose(sys fault.System, _ *rand.Rand) []fault.Target {
	i.st.n++
	return []fault.Target{sys.Hosts()[0]}
}
func (i *fwInj) Inject([]fault.Target, *rand.Rand) fault.Undo {
	i.st.n++
	return fault.Undo{After: 5 * time.Millisecond, Do: func() { i.st.n++ }}
}
func (i *fwInj) Summary() string { return fmt.Sprint(i.st.n) }

// fwDisk is a user's disk that counts its opens (device state), and
// fwPeekInj a fault whose Wait reads that count (a fault timing itself on
// a device's state), as its Choose does.
type fwDisk struct {
	device.Disk
	opens int
}

func (d *fwDisk) Unwrap() any { return d.Disk }

func (d *fwDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	d.opens++
	return d.Disk.OpenFile(name, flag, perm)
}

type fwPeekFault struct{ d **fwDisk }

func (f fwPeekFault) Name() string { return "probe.peek" }
func (f fwPeekFault) ForRun(*rand.Rand, fault.Run) fault.Injector {
	return &fwPeekInj{d: f.d}
}

type fwPeekInj struct{ d **fwDisk }

func (i *fwPeekInj) Wait(*rand.Rand) (time.Duration, bool) {
	if d := *i.d; d != nil && d.opens > 1000 {
		return time.Millisecond, true
	}
	return 20 * time.Millisecond, true
}
func (i *fwPeekInj) Choose(sys fault.System, _ *rand.Rand) []fault.Target {
	if d := *i.d; d != nil && d.opens > 1000 {
		return nil
	}
	return []fault.Target{sys.Hosts()[0]}
}
func (i *fwPeekInj) Inject([]fault.Target, *rand.Rand) fault.Undo { return fault.Undo{} }
func (i *fwPeekInj) Summary() string                              { return "" }

// fwPeek: a host opening files on its user disk while the fault above
// reads the disk's count; nothing of the program's races.
func fwPeek(seed uint64) Result {
	var d *fwDisk
	o := Options{FaultPhase: 500 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond,
		Faults: fault.Enable("probe.peek", "link.cut").With(fwPeekFault{&d})}
	return runSeed(seed, o, func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			for k := range 60 {
				if f, err := w.FS().OpenFile(fmt.Sprint("f", k%3), os.O_RDWR|os.O_CREATE, 0o644); err == nil {
					f.Close()
				}
				w.Sleep(10 * time.Millisecond)
			}
		}, RootDisk(func(env sim.Env) device.Disk { d = &fwDisk{Disk: DefaultDisk(env)}; return d }))
		h.Host("b", func(w *dst.World) { w.Sleep(time.Second) })
	}, nil)
}

type fwCase struct {
	name string
	racy bool
	run  func(seed uint64) Result
	// devPair: the case's race is reported with both sides device code
	// (the filter's rule 1 drops it), and no report of the case's has a
	// side that isn't: a fake's own state raced on by two calls' ops,
	// as a device's internals (DESIGN-RACE §13).
	devPair bool
}

// fwHosts are two hosts the built-in link.cut cuts between, each
// sleeping in steps, a's step reading the fault's counter when peek is
// set (the program reading a fault's state: a race).
func fwRun(seed uint64, peek bool) Result {
	st := &fwState{}
	o := Options{FaultPhase: 500 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond,
		Faults: fault.Enable("probe.count", "link.cut").With(fwFault{st})}
	return runSeed(seed, o, func(h *Harness) {
		for _, name := range []string{"a", "b"} {
			h.Host(name, func(w *dst.World) {
				for range 60 {
					w.Sleep(10 * time.Millisecond)
					if peek && name == "a" {
						_ = st.n
					}
				}
			})
		}
	}, nil)
}

// fwStore is a fake service's state, guarded or not.
type fwStore struct {
	mu   dst.Mutex
	vals map[string]int
}

// fwCall: two hosts call a fake service (with hosted, a host of its own,
// so each op runs on the service's serve goroutine; else in the
// caller's), each op writing the fake's map, under its lock when
// guarded; each caller hands the op a value it wrote just before the
// call and reads one the op wrote after it returns (the request and the
// reply). With peek, host b also reads the fake's map itself, unlocked
// (the program against the fake's state).
func fwCall(seed uint64, hosted, guarded, peek bool) Result {
	s := &fwStore{vals: map[string]int{}}
	return runSeed(seed, Options{FaultPhase: 200 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}, func(h *Harness) {
		if hosted {
			h.Service("store", func(w *dst.World) { w.Sleep(time.Second) })
		}
		for _, name := range []string{"a", "b"} {
			h.Host(name, func(w *dst.World) {
				for k := range 5 {
					req := &struct{ in, out int }{in: k}
					dst.Call(w, context.Background(), "store.put", dst.Errors{}, func(ctx context.Context) (int, error) {
						if guarded {
							s.mu.Lock()
							defer s.mu.Unlock()
						}
						s.vals[name] += req.in
						req.out = s.vals[name]
						return 0, nil
					})
					_ = req.out
					if peek && name == "b" {
						_ = s.vals["a"]
					}
					w.Sleep(5 * time.Millisecond)
				}
			})
		}
	}, nil)
}

var fwCases = []fwCase{
	{"safe/user-fault", false, func(seed uint64) Result { return fwRun(seed, false) }, false},
	{"racy/user-fault-read-by-program", true, func(seed uint64) Result { return fwRun(seed, true) }, false},
	{"safe/user-fault-reads-device", false, fwPeek, false},
	{"safe/service-call-guarded", false, func(seed uint64) Result { return fwCall(seed, true, true, false) }, false},
	{"safe/call-guarded", false, func(seed uint64) Result { return fwCall(seed, false, true, false) }, false},
	{"racy/service-call-read-by-program", true, func(seed uint64) Result { return fwCall(seed, true, true, true) }, false},
	{"racy/call-read-by-program", true, func(seed uint64) Result { return fwCall(seed, false, true, true) }, false},
	{"device-pair/service-call-unguarded", false, func(seed uint64) Result { return fwCall(seed, true, false, false) }, true},
	{"device-pair/call-unguarded", false, func(seed uint64) Result { return fwCall(seed, false, false, false) }, true},
}

const fwCaseEnv = "DST_FAULTWAIT_CASE"

var fwFrame = regexp.MustCompile(`(?m)^\s+(\S+)\(.*\)\n\s+(\S+):(\d+)`)

// fwDevice reports, for each of a report's two accesses, whether it is
// device code: the first internal/devmark marker below it (from the
// top) is Call or Go (DESIGN-RACE §4.3).
func fwDevice(block string) []bool {
	parts := regexp.MustCompile(`(?m)^(Read|Write|Previous read|Previous write|Atomic read|Atomic write|Previous atomic read|Previous atomic write)[^\n]*:\n`).Split(block, -1)
	if len(parts) < 3 {
		return nil
	}
	var out []bool
	for _, p := range parts[1:3] {
		dev := false
		for _, m := range fwFrame.FindAllStringSubmatch(p, -1) {
			if n, ok := strings.CutPrefix(m[1], "github.com/prince776/go-dst-kit/internal/devmark."); ok && (n == "Call" || n == "Go" || n == "Prog") {
				dev = n != "Prog"
				break
			}
		}
		out = append(out, dev)
	}
	return out
}

// fwSides is a race report's two accesses, each as its first frame
// outside the runtime: "func file:line".
func fwSides(block string) []string {
	parts := regexp.MustCompile(`(?m)^(Read|Write|Previous read|Previous write|Atomic read|Atomic write|Previous atomic read|Previous atomic write)[^\n]*:\n`).Split(block, -1)
	if len(parts) < 3 {
		return nil
	}
	var sides []string
	for _, p := range parts[1:3] {
		top, lost := "", false
		for _, m := range fwFrame.FindAllStringSubmatch(p, -1) {
			if strings.HasPrefix(m[1], "runtime.") || strings.HasPrefix(m[1], "internal/") {
				continue
			}
			if strings.Contains(m[1], "/internal/devmark.") {
				// The marker's frames make no access of their own. Go
				// 1.27's single-result map read reports its access at a
				// pc inside the runtime (mapaccess1 calling mapaccess2),
				// so the op's own frame is missing and the marker's
				// helper (Ret1x2's closure) comes next: the op's caller
				// in this file decides, below the kit's dst.Call frames;
				// on a service host's serve goroutine there is none
				// (fwLost).
				lost = true
				continue
			}
			if lost && filepath.Base(m[2]) != "faultwait_race_internal_test.go" {
				continue
			}
			top = m[1] + " " + filepath.Base(m[2]) + ":" + m[3]
			break
		}
		if top == "" && lost {
			top = fwLost
		}
		sides = append(sides, top)
	}
	return sides
}

// fwLost is a side whose op's frame Go lost behind the marker (fwSides),
// with no frame of this file below it.
const fwLost = "(the op's frame, lost inside the runtime, under devmark)"

// Verifies: [race-kit-callbacks]
// Verifies: [race-fake-is-device]
// Fails if: a test's own fault (next to a built-in one) whose methods
// share state, or whose Wait and Choose read a user disk's state while
// the program uses the disk, has a report with a side that isn't device
// code (one the filter would keep: a false alarm); or the program
// reading the fault's state unsynced goes unreported; or a fake's ops
// run by dst.Call (on a service host's serve goroutine, or the caller's
// without one), guarded by a dst.Mutex, are reported against their
// callers (the request and the reply order the caller and its op), or
// the program reading the fake's state unlocked goes unreported, or a
// report of the fake's own unguarded state (two ops) has a side that
// isn't device code or goes unreported (fakes are devices, DESIGN-RACE
// §13: [race-fake-is-device]). (Measured before Wait was marked:
// safe/user-fault-reads-device reported Wait, unmarked, against the
// disk's OpenFile, device code, in every seed.)
func TestRaceKitCallbacks(t *testing.T) {
	if spec := os.Getenv(fwCaseEnv); spec != "" {
		name, seedStr, _ := strings.Cut(spec, "@")
		var seed uint64
		fmt.Sscan(seedStr, &seed)
		for _, c := range fwCases {
			if c.name == name {
				if r := c.run(seed); r.Err != nil {
					fmt.Printf("FWCASE-ERR %v\n", r.Err)
				}
				return
			}
		}
		fmt.Printf("FWCASE-ERR no case %q\n", name)
		return
	}
	seeds := []uint64{1, 2, 3}
	if testing.Short() {
		seeds = seeds[:1]
	}
	dir := t.TempDir()
	for _, c := range fwCases {
		for _, seed := range seeds {
			label := fmt.Sprintf("%s seed %d", c.name, seed)
			logBase := filepath.Join(dir, strings.NewReplacer("/", "_", " ", "_").Replace(label))
			cmd := exec.Command(os.Args[0], "-test.run=^TestRaceKitCallbacks$", "-test.count=1")
			cmd.Env = append(os.Environ(), fwCaseEnv+"="+c.name+"@"+fmt.Sprint(seed), sched.RaceEnv+"=1",
				"GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
			out, _ := cmd.CombinedOutput()
			if strings.Contains(string(out), "FWCASE-ERR") {
				t.Errorf("%s: %s", label, out)
				continue
			}
			files, _ := filepath.Glob(logBase + ".*")
			mine, other, devPairs := 0, 0, 0
			for _, f := range files {
				b, _ := os.ReadFile(f)
				os.Remove(f)
				for _, block := range strings.Split(string(b), "==================") {
					if !strings.Contains(block, "WARNING: DATA RACE") {
						continue
					}
					sides, dev := fwSides(block), fwDevice(block)
					ours := len(sides) == 2 && len(dev) == 2 &&
						(strings.Contains(sides[0], "faultwait_race_internal_test.go") || strings.Contains(sides[1], "faultwait_race_internal_test.go"))
					// Device code on both sides is the filter's to drop
					// (DESIGN-RACE §4.8 rule 1): not the case's.
					switch {
					case ours && !(dev[0] && dev[1]):
						mine++
						t.Logf("%s: %s (device %v)  vs  %s (device %v)", label, sides[0], dev[0], sides[1], dev[1])
					case ours && (strings.Contains(sides[0], "faultwait_race_internal_test.go") || sides[0] == fwLost) && (strings.Contains(sides[1], "faultwait_race_internal_test.go") || sides[1] == fwLost):
						devPairs++
						other++
					default:
						other++
					}
				}
			}
			t.Logf("%s: %d reports of the case's, %d others (the filter's)", label, mine, other)
			if c.racy && mine == 0 {
				t.Errorf("%s: the program's race went unreported", label)
			}
			if !c.racy && mine > 0 {
				t.Errorf("%s: %d reports with the case's access in a safe program", label, mine)
			}
			if c.devPair && devPairs == 0 {
				t.Errorf("%s: the fake's own race (its ops on both sides, device code) went unreported: the filter's rule 1 must see it to drop it", label)
			}
		}
	}
}
