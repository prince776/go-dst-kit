package modelprobe

import (
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// stDisk is a user's disk wrapping the default one: by mode, its timer or
// its crash hook panics.
type stDisk struct {
	device.Disk
	env  sim.Env
	mode string
}

func (d *stDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	if d.mode == "timer" {
		d.env.After(time.Millisecond, func() { panic("device timer panics") })
	}
	return d.Disk.OpenFile(name, flag, perm)
}

func (d *stDisk) Crash() {
	if d.mode == "hook" {
		panic("device Crash hook panics")
	}
	d.Disk.(sim.Crasher).Crash()
}

var (
	argsRE = regexp.MustCompile(`\([^()]*\)$`)
	offRE  = regexp.MustCompile(`:\d+( \+0x[0-9a-f]+)?$`)
	gidRE  = regexp.MustCompile(`goroutine \d+`)
)

// chain is a stack's text as function names and file base names (no
// line numbers, offsets, arguments or goroutine ids: an edited file moves
// its lines).
func chain(s string) string {
	c, _ := chainMarks(s, false)
	return c
}

// devmarkPkg is internal/devmark's frames' prefix (race detection's
// marker frames: devmark.Call, Go and Prog, and the helpers that call
// Call).
const devmarkPkg = "github.com/prince776/go-dst-kit/internal/devmark."

// chainMarks is chain, and with drop set it leaves out internal/devmark's
// frames and counts the markers among them (Call, Go, Prog).
func chainMarks(s string, drop bool) (string, int) {
	var out []string
	marks, skipFile := 0, false
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if strings.HasPrefix(l, "\t") && strings.Contains(t, ".go:") {
			if skipFile {
				skipFile = false
				continue
			}
			f := offRE.ReplaceAllString(t, "")
			out = append(out, "  @"+f[strings.LastIndex(f, "/")+1:])
			continue
		}
		if strings.Contains(t, "(") || strings.HasPrefix(t, "created by") {
			fn := argsRE.ReplaceAllString(t, "")
			if drop && strings.HasPrefix(fn, devmarkPkg) {
				switch strings.TrimPrefix(fn, devmarkPkg) {
				case "Call", "Go", "Prog":
					marks++
				}
				skipFile = true
				continue
			}
			out = append(out, gidRE.ReplaceAllString(fn, "goroutine N"))
		}
	}
	return strings.Join(out, "\n"), marks
}

// The goroutine frames a device timer's stack ends with: on main, and
// with race detection off, the loop's; with it on, its fire goroutine's
// (a goroutine of its own per fire, DESIGN-RACE §4.7). Function chains,
// as chain writes them.
const (
	loopTail = "github.com/prince776/go-dst-kit/internal/sched.(*Scheduler).loop\n  @sched.go\n" +
		"github.com/prince776/go-dst-kit/internal/sched.(*Scheduler).Run.func1\n  @sched.go\n" +
		"created by github.com/prince776/go-dst-kit/internal/sched.(*Scheduler).Run in goroutine N\n  @sched.go"
	fireTail = "github.com/prince776/go-dst-kit/internal/sched.(*Scheduler).fireCall\n  @racedetect_race.go\n" +
		"github.com/prince776/go-dst-kit/internal/sched.raceFireRun\n  @racedetect_race.go\n" +
		"created by github.com/prince776/go-dst-kit/internal/sched.(*Scheduler).fireGo in goroutine N\n  @racedetect_race.go"
)

// stackOut writes a stack under its header as chain does. With race
// detection on (the probe's child), the stack's marker frames are set
// aside, and a stack ending in a fire goroutine's frames (fireTail) has
// them replaced by the loop's (loopTail), so the rest compares with
// main's; a count of markers other than want, or of fire tails other
// than wantFire, is written as a line of its own, which main's output
// never has: a path that lost its marker, code marked that isn't a
// device's, or a device timer on the loop (or a callback on a fire
// goroutine that isn't a device timer's), fails the probe.
func stackOut(out *strings.Builder, header string, want, wantFire int, stack string) {
	c, marks := chainMarks(stack, raceOnHere())
	fires := 0
	if raceOnHere() {
		if r, ok := strings.CutSuffix(c, fireTail); ok {
			c, fires = r+loopTail, 1
		}
	}
	fmt.Fprintf(out, "%s\n%s\n", header, c)
	if raceOnHere() && marks != want {
		fmt.Fprintf(out, "MARKERS %s: %d marker frames with race detection on, want %d\n", header, marks, want)
	}
	if raceOnHere() && fires != wantFire {
		fmt.Fprintf(out, "FIRE %s: %d fire-goroutine tails with race detection on, want %d\n", header, fires, wantFire)
	}
}

// raceOnHere reports whether this is the probe's child, which runs with
// race detection on.
func raceOnHere() bool { return os.Getenv(childEnv) != "" }

// Verifies: [race-stacks-same]
// Fails if: a frame of a panic's stack (from a device's timer, a fault's
// act, a device's crash hook) or of a parked task's goroutine dump differs
// from main's, by function, closure number or file; with race detection
// off or on. (Hand-broken: Sleep calling Park through a closure failed
// it without -race, at the parked Sleep's dump; a device's timer left on
// the loop under race detection failed it with race detection on, by its
// marker and fire counts.)
func TestStacksProbe(t *testing.T) {
	check(t, "stacks", func(t *testing.T) string {
		var out strings.Builder
		opts := func(mode string) dsttest.Options {
			o := dsttest.Options{FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}
			switch mode {
			case "fault":
				o.Faults = fault.Enable("probe.panic").With(fault.Scheduled("probe.panic", fault.Every(10*time.Millisecond, 20*time.Millisecond), fault.AnyHost(),
					func(h fault.Host, inj *fault.Injection) fault.Undo { panic("fault act panics") }))
			case "hook":
				o.Faults = fault.Enable("probe.off").With(fault.Scheduled("probe.off", fault.Every(10*time.Millisecond, 20*time.Millisecond), fault.AnyHost(),
					func(h fault.Host, inj *fault.Injection) fault.Undo { h.PowerOff(); return fault.Undo{} }))
			}
			return o
		}
		for _, mode := range []string{"timer", "fault", "hook"} {
			r := dsttest.RunSeed(1, opts(mode), func(h *dsttest.Harness) {
				h.Host("app", func(w *dst.World) {
					f, err := w.FS().OpenFile("x", 0x42, 0o644)
					if err == nil {
						f.Close()
					}
					w.Sleep(time.Second)
				}, dsttest.RootDisk(func(env sim.Env) device.Disk {
					return &stDisk{Disk: dsttest.DefaultDisk(env), env: env, mode: mode}
				}))
			}, nil)
			msg := "<nil>"
			if r.Err != nil {
				msg = r.Err.Error()
			}
			first, _, _ := strings.Cut(msg, "\n")
			// Marker frames with race detection on: a fault's act is
			// inside Inject's device call, and a crash hook inside
			// that and its own; a device's timer is device code, on
			// a fire goroutine of its own instead of the loop.
			marks := map[string]int{"timer": 1, "fault": 1, "hook": 2}[mode]
			fires := map[string]int{"timer": 1}[mode]
			stackOut(&out, fmt.Sprintf("STACK %s: %s", mode, first), marks, fires, msg)
		}
		// A parked task's goroutine dump: this run's tasks only.
		dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
			h.Host("app", func(w *dst.World) { stacksParked(w, &out) })
		}, nil)
		return out.String()
	})
}

func stacksParked(w *dst.World, out *strings.Builder) {
	var mu dst.Mutex
	ch := dst.MakeChan[int](w, 0)
	var ids []string // this run's parked goroutines, in the order they ran
	mu.Lock()
	w.Go(func() { ids = append(ids, goroutineID()); mu.Lock(); mu.Unlock() })
	w.Go(func() { ids = append(ids, goroutineID()); ch.Recv() })
	w.Go(func() { ids = append(ids, goroutineID()); w.Sleep(time.Hour) })
	w.Sleep(time.Millisecond)
	for _, g := range parkedNamed(ids) {
		stackOut(out, "PARKED", 0, 0, g)
	}
	mu.Unlock()
	ch.Send(1)
}

// goroutineID is the calling goroutine's id, as its stack's header says.
func goroutineID() string {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	id, _, _ := strings.Cut(strings.TrimPrefix(string(buf), "goroutine "), " ")
	return id
}

// parkedNamed is goroutinesNamed once each of them is parked: a task that
// handed the baton on may still be on its way to wait for it again
// (Scheduler.handOff, not yet Task.awaitBaton) when the dump is taken,
// on main as here, so wait (a bounded while) for each to be there.
func parkedNamed(ids []string) []string {
	var gs []string
	for range 10000 {
		gs = goroutinesNamed(ids)
		parked := true
		for _, g := range gs {
			_, rest, _ := strings.Cut(g, "\n")
			parked = parked && strings.HasPrefix(rest, "github.com/prince776/go-dst-kit/internal/sched.(*Task).awaitBaton")
		}
		if parked {
			break
		}
		runtime.Gosched()
	}
	return gs
}

// goroutinesNamed is the stacks of the goroutines with these ids, in the
// ids' order (a dump's order isn't the order they were made in).
func goroutinesNamed(ids []string) []string {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	byID := map[string]string{}
	for _, g := range strings.Split(string(buf[:n]), "\n\n") {
		id, _, _ := strings.Cut(strings.TrimPrefix(g, "goroutine "), " ")
		byID[id] = g
	}
	var out []string
	for _, id := range ids {
		if g, ok := byID[id]; ok {
			out = append(out, g)
		}
	}
	return out
}
