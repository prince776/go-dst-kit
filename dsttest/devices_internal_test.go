package dsttest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/prince776/go-dst-kit/sim"
)

// fakeHSM records what the simulation tells it, and the faults it gets.
type fakeHSM struct {
	name string
	log  []string
}

func (f *fakeHSM) Crash()               { f.log = append(f.log, "crash") }
func (f *fakeHSM) ProcessGone(p string) { f.log = append(f.log, "gone "+p) }
func (f *fakeHSM) Restart()             { f.log = append(f.log, "restart") }
func (f *fakeHSM) Busy()                { f.log = append(f.log, "busy") }

// wrapHSM wraps an HSM (metrics, say), saying so.
type wrapHSM struct{ in *fakeHSM }

func (w wrapHSM) Unwrap() any { return w.in }

// panics reports the panic fn makes, "" if none.
func panics(fn func()) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprint(r)
		}
	}()
	fn()
	return ""
}

// Verifies: [devices-by-name]
// Fails if: dst.Device misses a host's named device or returns another
// host's or another name's; Devices isn't every T in name order; OnlyDevice
// doesn't panic with two, or doesn't find the one; a missing name or a
// wrong type doesn't panic naming it (or LookupDevice reports one); a second process sees other
// devices; a device isn't told of a power loss, a process's death (by
// name) or a power-on; a Named mounted disk doesn't hold its directory's
// files; a fault aimed at one device by name reaches the other; or
// realworld.Options.Devices isn't what dst.Device returns.
func TestDevicesByName(t *testing.T) {
	var got []string
	check := func(ok bool, format string, args ...any) {
		if !ok {
			got = append(got, fmt.Sprintf(format, args...))
		}
	}
	busy := fault.Scheduled("test.hsm-busy", fault.Every(100*time.Millisecond, 100*time.Millisecond), fault.Devices[*fakeHSM]("hsm-a"),
		func(d fault.Device, inj *fault.Injection) fault.Undo {
			hsm, _ := fault.As[*fakeHSM](d.Value())
			hsm.Busy()
			return fault.Undo{}
		}, fault.OffShare(0))
	reached := false
	res := runSeed(1, Options{Faults: fault.Mix{}.With(busy), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		var a, b, c *fakeHSM
		mk := func(p **fakeHSM) func(env sim.Env) *fakeHSM {
			return func(env sim.Env) *fakeHSM { *p = &fakeHSM{name: env.Name()}; return *p }
		}
		idle := func(w *dst.World) { w.Sleep(time.Hour) }
		db := h.Host("db", idle,
			Device("hsm-b", mk(&b)), Device("hsm-a", mk(&a)),
			Device("hsm-w", func(env sim.Env) wrapHSM { return wrapHSM{mk(&c)(env)} }),
			Mount("wal", Disk(DefaultDisk), Named("wal")))
		side := h.Process(db, "side", idle)
		h.Go(func(w *dst.World) {
			dw, sw := db.World(), side.World()
			check(dst.Device[*fakeHSM](dw, "hsm-a") == a && a.name == "db/hsm-a", "Device hsm-a: %v", dst.Device[*fakeHSM](dw, "hsm-a"))
			all := dst.Devices[*fakeHSM](dw)
			check(len(all) == 3 && all[0] == a && all[1] == b && all[2] == c, "Devices: %v, want hsm-a, hsm-b, then hsm-w's", all)
			check(dst.Device[*fakeHSM](dw, "hsm-w") == c, "Device through an Unwrap: %v", dst.Device[*fakeHSM](dw, "hsm-w"))
			check(dst.Device[*fakeHSM](sw, "hsm-b") == b, "the sidecar sees another hsm-b")
			check(strings.Contains(panics(func() { dst.OnlyDevice[*fakeHSM](dw) }), "exactly one"), "OnlyDevice with two didn't panic")
			check(strings.Contains(panics(func() { dst.Device[*fakeHSM](dw, "hsm-c") }), `"hsm-c"`), "a missing device didn't panic naming it")
			check(strings.Contains(panics(func() { dst.Device[dst.FS](dw, "hsm-a") }), "not a"), "a device of another type didn't panic")
			if v, ok := dst.LookupDevice[*fakeHSM](dw, "hsm-w"); !ok || v != c {
				check(false, "LookupDevice hsm-w: %v, %v", v, ok)
			}
			_, ok1 := dst.LookupDevice[*fakeHSM](dw, "hsm-c")
			_, ok2 := dst.LookupDevice[dst.FS](dw, "hsm-a")
			check(!ok1 && !ok2, "LookupDevice of a missing device (%v) or one of another type (%v) reported it", ok1, ok2)
			wal := dst.Device[device.Disk](dw, "wal")
			if disks := dst.Devices[device.Disk](dw); len(disks) != 2 || disks[1] != wal {
				check(false, "Devices[device.Disk]: %d disks, want the root disk and then the wal's", len(disks))
			}
			dst.WriteFile(dw.FS(), "wal/x", []byte("on the wal disk"), 0o644)
			data, err := dst.ReadFile(wal, "wal/x")
			check(err == nil && string(data) == "on the wal disk", "the Named mounted disk: %q, %v", data, err)

			w.Sleep(500 * time.Millisecond) // the busy fault fires
			side.Kill()
			db.PowerOff()
			db.PowerOn()
			w.Sleep(10 * time.Millisecond)
			reached = true
		})
		h.Final("what the devices heard", func(*dst.World) error {
			check(strings.Contains(strings.Join(a.log, ","), "busy"), "hsm-a never got the busy fault: %v", a.log)
			check(!strings.Contains(strings.Join(b.log, ","), "busy"), "hsm-b got hsm-a's fault: %v", b.log)
			for _, want := range []string{"gone db/side", "crash", "restart"} {
				check(strings.Contains(strings.Join(b.log, ","), want), "hsm-b never heard %q: %v", want, b.log)
			}
			return nil
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	hsm := &fakeHSM{}
	rw := realworld.New(realworld.Options{Devices: realworld.Named{"hsm-a": hsm}})
	check(dst.Device[*fakeHSM](rw, "hsm-a") == hsm, "realworld's Named device isn't dst.Device's")
	if len(got) > 0 || !reached {
		t.Fatalf("reached the end: %v\n%s", reached, strings.Join(got, "\n"))
	}
}

// vault is a named device for the at-rest test; it records nothing.
type vault struct{}

// Verifies: [devices-by-name]
// Fails if: over 30 seeds of power losses and service outages,
// fault.DevicesAtRest[T]("vault") never picks the named device of a host
// that is down, or of a service in an outage, or ever picks another
// device (one of another name); or fault.Devices[T]("vault") picks one on
// a host or service that is down.
func TestDevicesAtRestByName(t *testing.T) {
	var run *Harness // the run's, set by its setup: a fault's action notes through it
	note := func(k string) { run.Note("picked", k) }
	pick := func(which string, ch fault.Chooser[fault.Device]) fault.Fault {
		return fault.Scheduled("test."+which, fault.Every(50*time.Millisecond, 50*time.Millisecond), ch,
			func(d fault.Device, _ *fault.Injection) fault.Undo {
				state := "up"
				if !d.Host().Up() {
					state = "down"
				}
				note(which + " " + d.Name() + " " + state)
				return fault.Undo{}
			})
	}
	mix := fault.Enable("host.power-loss", "service.outage").With(
		pick("rest", fault.DevicesAtRest[vault]("vault")),
		pick("live", fault.Devices[vault]("vault")))
	rep := Sweep(t, Options{Seeds: 30, Faults: mix, FaultPhase: 3 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		run = h
		mk := Device("vault", func(sim.Env) vault { return vault{} })
		other := Device("safe", func(sim.Env) vault { return vault{} })
		h.Host("a", func(w *dst.World) { w.Sleep(time.Hour) }, mk, other)
		h.Service("svc", func(w *dst.World) {}, mk)
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	seen := map[string]int{}
	for _, k := range NotesOf[string](rep, "picked") {
		seen[k]++
	}
	for k := range seen {
		if strings.Contains(k, "safe") || strings.HasPrefix(k, "live") && strings.HasSuffix(k, "down") {
			t.Errorf("picked %q (%d times)", k, seen[k])
		}
	}
	for _, k := range []string{"rest a/vault down", "rest svc/vault down", "rest a/vault up", "live svc/vault up"} {
		if seen[k] == 0 {
			t.Errorf("never %q; saw %v", k, seen)
		}
	}
}
