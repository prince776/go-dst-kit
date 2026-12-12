package modelprobe

import (
	"fmt"
	"io/fs"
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
	var out []string
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if strings.HasPrefix(l, "\t") && strings.Contains(t, ".go:") {
			f := offRE.ReplaceAllString(t, "")
			out = append(out, "  @"+f[strings.LastIndex(f, "/")+1:])
			continue
		}
		if strings.Contains(t, "(") || strings.HasPrefix(t, "created by") {
			out = append(out, gidRE.ReplaceAllString(argsRE.ReplaceAllString(t, ""), "goroutine N"))
		}
	}
	return strings.Join(out, "\n")
}

// Verifies: [race-stacks-same]
// Fails if: a frame of a panic's stack (from a device's timer, a fault's
// act, a device's crash hook) or of a parked task's goroutine dump differs
// from main's, by function, closure number or file; with race detection
// off or on. (Hand-broken: Sleep calling Park through a closure failed
// it without -race, at the parked Sleep's dump.)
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
			fmt.Fprintf(&out, "STACK %s: %s\n%s\n", mode, first, chain(msg))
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
	for _, g := range goroutinesNamed(ids) {
		fmt.Fprintf(out, "PARKED\n%s\n", chain(g))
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
