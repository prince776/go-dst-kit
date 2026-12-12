package modelprobe

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// The device-paths probe: every path by which the kit calls into a
// device, or a device's goroutine starts, records its stack the first
// time it is taken (dpCapture), in a user-written disk and network that
// wrap the built-in ones, a named device, and a fault of the test's own.
// Each is the stack the device or the goroutine is shown, and a panic
// there would show.

// dpStacks is the run's first stack per path, by key (the device's label
// and the method, or where a goroutine was started).
var dpStacks map[string]string

func dpCapture(key string) {
	if _, ok := dpStacks[key]; ok {
		return
	}
	buf := make([]byte, 1<<16)
	dpStacks[key] = string(buf[:runtime.Stack(buf, false)])
}

// dpMarks is how many marker frames (devmark.Call, Go, Prog) a path's
// stack has with race detection on: one per device call it is inside
// (the unblock of a fault's undo is inside the undo and its own), one
// for a device goroutine's body; none for the program's code and a named
// device's (the program's, by rule).
func dpMarks(key string) int {
	switch {
	case strings.HasPrefix(key, "program ") || strings.HasPrefix(key, "tool "):
		return 0
	case key == "net Unblock":
		return 2
	}
	return 1
}

// dpDisk is a user's disk wrapping the built-in one, recording each
// lifecycle hook and harness call, and starting its own goroutines (on
// its World) on its first OpenFile.
type dpDisk struct {
	device.Disk
	env     sim.Env
	label   string
	started bool
}

func (d *dpDisk) Unwrap() any { return d.Disk }

func (d *dpDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	if !d.started {
		d.started = true
		dw := d.env.World()
		dw.Go(func() { dpCapture(d.label + " goroutine on its World: World.Go") })
		dw.AfterFunc(time.Millisecond, func() { dpCapture(d.label + " goroutine on its World: AfterFunc") })
		ctx, cancel := dst.WithCancel(dw, context.Background())
		dst.AfterDone(ctx, func() { dpCapture(d.label + " goroutine on its World: AfterDone") })
		cancel()
	}
	return d.Disk.OpenFile(name, flag, perm)
}

func (d *dpDisk) PrepareMount(dir string) {
	dpCapture(d.label + " PrepareMount")
	if m, ok := dst.As[device.Mounter](d.Disk); ok {
		m.PrepareMount(dir)
	}
}

func (d *dpDisk) Crash()               { dpCapture(d.label + " Crash"); d.Disk.Crash() }
func (d *dpDisk) ProcessGone(p string) { dpCapture(d.label + " ProcessGone"); d.Disk.ProcessGone(p) }
func (d *dpDisk) StopFaults()          { dpCapture(d.label + " StopFaults"); d.Disk.StopFaults() }
func (d *dpDisk) Restart() {
	dpCapture(d.label + " Restart")
	dpAs[sim.Restarter](d.Disk, sim.Restarter.Restart)
}
func (d *dpDisk) Pause() { dpCapture(d.label + " Pause"); dpAs[sim.Pauser](d.Disk, sim.Pauser.Pause) }
func (d *dpDisk) Resume() {
	dpCapture(d.label + " Resume")
	dpAs[sim.Pauser](d.Disk, sim.Pauser.Resume)
}
func (d *dpDisk) Release() {
	dpCapture(d.label + " Release")
	dpAs[device.Releaser](d.Disk, device.Releaser.Release)
}
func (d *dpDisk) Describe() string          { dpCapture(d.label + " Describe"); return "dpdisk" }
func (d *dpDisk) Timeline() []device.Period { dpCapture(d.label + " Timeline"); return nil }
func (d *dpDisk) OpenFiles() []string {
	dpCapture(d.label + " OpenFiles")
	if ol, ok := dst.As[device.OpenFileLister](d.Disk); ok {
		return ol.OpenFiles()
	}
	return nil
}

// dpAs calls f on what v has of interface T, if it has it.
func dpAs[T any](v any, f func(T)) {
	if t, ok := dst.As[T](v); ok {
		f(t)
	}
}

// dpNet is a user's network wrapping the built-in one, recording each
// harness call.
type dpNet struct{ device.Network }

func (n *dpNet) Unwrap() any { return n.Network }

func (n *dpNet) Attach(h sim.Host) device.HostNet {
	dpCapture("net Attach")
	return n.Network.Attach(h)
}
func (n *dpNet) Block(from, to string) { dpCapture("net Block"); n.Network.Block(from, to) }
func (n *dpNet) Heal()                 { dpCapture("net Heal"); n.Network.Heal() }
func (n *dpNet) StopFaults()           { dpCapture("net StopFaults"); n.Network.StopFaults() }
func (n *dpNet) Unblock(from, to string) {
	dpCapture("net Unblock")
	if u, ok := dst.As[device.Unblocker](n.Network); ok {
		u.Unblock(from, to)
		return
	}
	n.Network.Heal()
}
func (n *dpNet) Link(from, to string) device.LinkInfo {
	dpCapture("net Link")
	return device.LinkInfo{}
}
func (n *dpNet) Latency() (time.Duration, time.Duration) {
	dpCapture("net Latency")
	return time.Millisecond, time.Millisecond
}
func (n *dpNet) Describe() string          { dpCapture("net Describe"); return "dpnet" }
func (n *dpNet) Timeline() []device.Period { dpCapture("net Timeline"); return nil }
func (n *dpNet) Release() {
	dpCapture("net Release")
	dpAs[device.Releaser](n.Network, device.Releaser.Release)
}

// dpWaitFault is a fault of the test's own, written against the Injector
// interface: its Wait and Summary record their stacks (a declared
// fault's are the kit's own).
type dpWaitFault struct{}

func (dpWaitFault) Name() string                                { return "probe.wait" }
func (dpWaitFault) ForRun(*rand.Rand, fault.Run) fault.Injector { return dpWaitInj{} }

type dpWaitInj struct{}

func (dpWaitInj) Wait(*rand.Rand) (time.Duration, bool) {
	dpCapture("fault Wait")
	return 7 * time.Millisecond, true
}
func (dpWaitInj) Choose(fault.System, *rand.Rand) []fault.Target { return nil }
func (dpWaitInj) Inject([]fault.Target, *rand.Rand) fault.Undo   { return fault.Undo{} }
func (dpWaitInj) Summary() string                                { dpCapture("fault Summary"); return "" }

// dpTool is a named device (dst.Device): the program's code, by rule.
type dpTool struct{}

func (dpTool) Crash() { dpCapture("tool Crash") }

// Verifies: [race-device-paths-same]
// Fails if: the stack a device or a device goroutine is shown, on any
// path by which the kit calls a device (construction, attach, lifecycle
// hooks, a fault's Choose, Inject and Undo, the harness's network calls,
// Latency, StopFaults, Describe, Timeline, OpenFiles, Release) or starts a
// goroutine (World.Go, AfterFunc and AfterDone on a device's World, from
// inside a device call, and the program's own), differs from main's by
// function (a closure by its enclosing one, normFunc) or file; with race detection off, or on once
// its marker frames are set aside; or, with it on, a path has more or
// fewer marker frames than one per device call it is inside (and one for
// a device goroutine's body), so a missing marker, or one on the
// program's or a named device's code, fails it.
func TestDevicePathsProbe(t *testing.T) {
	check(t, "devpaths", func(t *testing.T) string {
		dpStacks = map[string]string{}
		var svcW *dst.World
		opts := dsttest.Options{FaultPhase: 60 * time.Millisecond, RecoveryPhase: 60 * time.Millisecond,
			Network: func(env sim.Env) device.Network {
				dpCapture("net construction")
				return &dpNet{Network: dsttest.DefaultNetwork(env)}
			}}
		opts.Faults = fault.Enable("probe.act", "probe.cut", "probe.wait").With(dpWaitFault{},
			fault.Scheduled("probe.act", fault.Every(2*time.Millisecond, 4*time.Millisecond),
				fault.Hosts("svc").Where(func(h fault.Host) bool { dpCapture("fault Choose"); return true }),
				func(h fault.Host, inj *fault.Injection) fault.Undo {
					dpCapture("fault Inject")
					if svcW != nil {
						// Goroutines of the program's World, started inside a
						// device call: device goroutines.
						svcW.Go(func() { dpCapture("fault goroutine from Inject: World.Go") })
						svcW.AfterFunc(time.Millisecond, func() { dpCapture("fault goroutine from Inject: AfterFunc") })
						ctx, cancel := dst.WithCancel(svcW, context.Background())
						dst.AfterDone(ctx, func() { dpCapture("fault goroutine from Inject: AfterDone") })
						cancel()
					}
					return fault.Undo{After: time.Millisecond, Do: func() { dpCapture("fault Undo.Do") },
						Next: func() fault.Undo { dpCapture("fault Undo.Next"); return fault.Undo{} }}
				}, fault.OffShare(0)),
			fault.Scheduled("probe.cut", fault.Every(15*time.Millisecond, 20*time.Millisecond), fault.AnyLink(),
				func(l fault.Link, inj *fault.Injection) fault.Undo {
					l.Cut()
					return fault.Undo{After: 2 * time.Millisecond, Do: func() { l.Heal() }}
				}, fault.OffShare(0)),
		)
		mkDisk := func(label string) func(env sim.Env) device.Disk {
			return func(env sim.Env) device.Disk {
				dpCapture(label + " construction")
				return &dpDisk{Disk: dsttest.DefaultDisk(env), env: env, label: label}
			}
		}
		r := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) {
			app := h.Host("app", func(w *dst.World) {
				f, err := w.FS().OpenFile("x", 0x42, 0o644)
				if err == nil {
					f.Close()
				}
				// The program's own goroutines: never a device's.
				w.Go(func() { dpCapture("program goroutine: World.Go") })
				w.AfterFunc(time.Millisecond, func() { dpCapture("program goroutine: AfterFunc") })
				ctx, cancel := dst.WithCancel(w, context.Background())
				dst.AfterDone(ctx, func() { dpCapture("program goroutine: AfterDone") })
				cancel()
				// A fake behind dst.Call (a device, DESIGN-RACE §13): its op
				// in the caller's goroutine, and behind a service host in the
				// serve goroutine; goroutines and timers it starts.
				dst.Call(w, context.Background(), "fake.get", dst.Errors{}, func(ctx context.Context) (int, error) {
					dpCapture("fake op")
					w.Go(func() { dpCapture("fake goroutine: World.Go") })
					w.AfterFunc(time.Millisecond, func() { dpCapture("fake goroutine: AfterFunc") })
					return 0, nil
				})
				dst.Call(w, context.Background(), "store.get", dst.Errors{}, func(ctx context.Context) (int, error) {
					dpCapture("fake op on a service host")
					return 0, nil
				})
				w.Sleep(time.Second)
			}, dsttest.RootDisk(mkDisk("root")), dsttest.Mount("wal", dsttest.Disk(mkDisk("wal"))),
				dsttest.Mount("nd", dsttest.Disk(mkDisk("nd")), dsttest.Named("nd")),
				dsttest.Device("tool", func(env sim.Env) dpTool { dpCapture("tool construction"); return dpTool{} }))
			h.Service("store", func(w *dst.World) { w.Sleep(time.Second) })
			h.Host("svc", func(w *dst.World) {
				svcW = w
				w.Sleep(time.Second)
			})
			h.Go(func(w *dst.World) {
				w.Sleep(time.Millisecond)
				h.Partition([]string{"app"}, []string{"svc"})
				h.Link("app", "svc")
				h.Heal()
				h.FaultSummary("probe.wait")
				app.OpenFiles()
				h.Timeline()
				app.Pause()
				app.Resume()
				w.Sleep(time.Millisecond)
				app.Kill()
				w.Sleep(time.Millisecond)
				app.PowerOn()
				w.Sleep(time.Millisecond)
				app.PowerOff()
				w.Sleep(time.Millisecond)
				app.PowerOn()
				w.Sleep(100 * time.Millisecond) // into the recovery phase
			})
		}, nil)
		var out strings.Builder
		fmt.Fprintf(&out, "run: err=%v\n", r.Err)
		for _, k := range slices.Sorted(func(yield func(string) bool) {
			for k := range dpStacks {
				if !yield(k) {
					return
				}
			}
		}) {
			stackOut(&out, "PATH "+k, dpMarks(k), 0, dpStacks[k])
		}
		return out.String()
	})
}
