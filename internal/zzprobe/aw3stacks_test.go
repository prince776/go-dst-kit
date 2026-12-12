package zzprobe

// Race POC AW3 (not committed to main): panic stacks from a device
// timer, a fault and a lifecycle hook, and a parked task's goroutine
// dump, printed as function chains (no line numbers, offsets, arguments
// or goroutine ids) so main and AW3 compare byte for byte.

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

// chain is a stack's text as function names and file base names.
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

func TestZZAW3Stacks(t *testing.T) {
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
		fmt.Printf("AW3STACK %s: %s\n%s\n", mode, first, chain(msg))
	}
	// A parked task's goroutine dump.
	dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Host("app", func(w *dst.World) {
			var mu dst.Mutex
			ch := dst.MakeChan[int](w, 0)
			mu.Lock()
			w.Go(func() { mu.Lock(); mu.Unlock() })
			w.Go(func() { ch.Recv() })
			w.Go(func() { w.Sleep(time.Hour) })
			w.Sleep(time.Millisecond)
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			var parked []string
			for _, g := range strings.Split(string(buf[:n]), "\n\n") {
				if strings.Contains(g, "awaitBaton") && !strings.Contains(g, "TestZZAW3Stacks") {
					parked = append(parked, chain(g))
				}
			}
			for _, p := range parked {
				fmt.Printf("AW3PARKED\n%s\n", p)
			}
			mu.Unlock()
			ch.Send(1)
		})
	}, nil)
}
