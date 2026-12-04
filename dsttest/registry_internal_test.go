package dsttest

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// tagDisk and tagNet are a test's own disk and network: wrappers of the
// built-in ones, each unwrapping to what it wraps.
type tagDisk struct {
	device.Disk
	host string
}

func (d *tagDisk) Unwrap() dst.FS          { return d.Disk }
func (d *tagDisk) PrepareMount(dir string) { d.Disk.(device.Mounter).PrepareMount(dir) }

type tagNet struct{ device.Network }

func (n *tagNet) Unwrap() any { return n.Network }

// Verifies: [devices-by-name]
// Fails if: dst.Device(w, "root") isn't the host's own root disk as its
// factory returned it (another host's; the runner's mount table, on a
// host with mounts), or doesn't find what the disk wraps; dst.Device(w,
// "net") isn't the run's network as Options.Network returned it, the
// same from a host's World, another host's and the harness's own, or
// doesn't find what it wraps; a host given a device named "root" or
// "net" isn't refused with a message saying the name is taken and by
// what; fault.Devices[T]("net") doesn't choose the network at every host
// it can strike under "HOST/net" (not the harness's own), or fault.Devices[T]("disk") the root disk, or either
// chooses anything else.
func TestRootAndNetByName(t *testing.T) {
	var run *Harness
	pick := func(which string, ch fault.Chooser[fault.Device]) fault.Fault {
		return fault.Scheduled("test."+which, fault.Every(50*time.Millisecond, 50*time.Millisecond), ch,
			func(d fault.Device, _ *fault.Injection) fault.Undo {
				run.Note("picked", which+" "+d.Name())
				return fault.Undo{}
			})
	}
	mix := fault.Mix{}.With(pick("net", fault.Devices[*tagNet]("net")), pick("disk", fault.Devices[*tagDisk]("disk")))
	// check notes what is wrong, for the test to read from the report (a
	// sweep's runs are in worker processes).
	check := func(ok bool, what string) {
		if !ok {
			run.Note("wrong", what)
		}
	}
	o := Options{Seeds: 1, Faults: mix, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1,
		Network: func(env sim.Env) device.Network { return &tagNet{DefaultNetwork(env)} }}
	rep := Sweep(t, o, func(h *Harness) {
		run = h
		tagged := func(host string) HostOption {
			return RootDisk(func(env sim.Env) device.Disk { return &tagDisk{DefaultDisk(env), host} })
		}
		idle := func(w *dst.World) { w.Sleep(time.Hour) }
		a := h.Host("a", idle, tagged("a"), Mount("wal"))
		b := h.Host("b", idle, tagged("b"))
		for _, name := range []string{"root", "net"} {
			msg := panics(func() { h.Host("c-"+name, idle, Device(name, func(sim.Env) vault { return vault{} })) })
			check(strings.Contains(msg, `"`+name+`" is taken`) && strings.Contains(msg, "another name"), "a device named "+name+": "+msg)
		}
		h.Final("the registry", func(w *dst.World) error {
			ra, rb := dst.Device[*tagDisk](a.World(), "root"), dst.Device[*tagDisk](b.World(), "root")
			check(ra.host == "a" && rb.host == "b", "root disks: "+ra.host+", "+rb.host)
			_, inner := dst.LookupDevice[*simdisk.Disk](a.World(), "root")
			check(inner, "the disk a's root wraps isn't found")
			_, isFS := dst.LookupDevice[dst.FS](a.World(), "root")
			check(isFS, "a's root isn't a dst.FS")
			na, nb, nh := dst.Device[*tagNet](a.World(), "net"), dst.Device[*tagNet](b.World(), "net"), dst.Device[*tagNet](w, "net")
			check(na == nb && nb == nh && nh == dst.Device[*tagNet](h.World(), "net"), "the network differs between Worlds")
			_, inner = dst.LookupDevice[*simnet.Network](w, "net")
			check(inner, "the network the run's wraps isn't found")
			check(dst.OnlyDevice[*tagNet](w) == nh, "OnlyDevice doesn't find the network")
			h.Note("reached", true)
			return nil
		})
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	if got, reached := NotesOf[string](rep, "wrong"), NotesOf[bool](rep, "reached"); len(got) > 0 || len(reached) != 1 {
		t.Fatalf("reached the end: %v\n%s", len(reached) == 1, strings.Join(got, "\n"))
	}
	var picked []string
	for _, k := range NotesOf[string](rep, "picked") {
		if !slices.Contains(picked, k) {
			picked = append(picked, k)
		}
	}
	slices.Sort(picked)
	if want := []string{"disk a/disk", "disk b/disk", "net a/net", "net b/net"}; !slices.Equal(picked, want) {
		t.Errorf("the faults chose %v, want %v", picked, want)
	}
}
