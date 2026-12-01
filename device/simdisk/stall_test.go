package simdisk_test

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [disk-stall], [fill-stall-report] (Stall)
// Fails if: an operation reaching a stalled disk (a write, a Sync, a
// create, a directory Sync, a read) completes before the stall ends; one
// after the end, or on a disk never stalled, waits at all; a later,
// shorter Stall cuts a longer one short; a power loss leaves the disk
// stalled; or a kill ends the stall.
func TestDiskStall(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	disk := sim.AddMachine("disk", simworld.MachineOptions{})
	var failure string
	fail := func(format string, args ...any) {
		if failure == "" {
			failure = fmt.Sprintf(format, args...)
		}
	}
	res := sim.Run(func(w *dst.World) {
		fsys := disk.World.FS()
		f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			fail("create: %v", err)
			return
		}
		took := func(what string, op func() error) time.Duration {
			start := w.Now()
			if err := op(); err != nil {
				fail("%s: %v", what, err)
			}
			return w.Now().Sub(start)
		}
		ops := map[string]func() error{
			"write": func() error { _, err := f.Write([]byte("x")); return err },
			"sync":  f.Sync,
			"create": func() error {
				g, err := fsys.OpenFile("g", os.O_CREATE|os.O_RDWR, 0o644)
				if err == nil {
					g.Close()
				}
				return err
			},
			"syncdir": func() error { return dst.SyncDir(fsys, ".") },
			"read":    func() error { _, err := dst.ReadFile(fsys, "f"); return err },
		}
		for _, name := range []string{"write", "sync", "create", "syncdir", "read"} {
			if d := took(name, ops[name]); d != 0 {
				fail("%s on a disk never stalled took %v", name, d)
			}
			if !disk.SimDisk(0).Stall(time.Second) {
				fail("a stall of a disk not stalled reported nothing done")
			}
			if disk.SimDisk(0).Stall(10 * time.Millisecond) { // shorter: must not cut it short, and is nothing
				fail("a stall inside a longer one reported something done")
			}
			if d := took(name, ops[name]); d < time.Second {
				fail("%s on a disk stalled for 1s returned after %v", name, d)
			}
			if d := took(name, ops[name]); d != 0 {
				fail("%s after the stall ended took %v", name, d)
			}
		}
		// A kill keeps the stall; a power loss ends it.
		disk.SimDisk(0).Stall(time.Second)
		disk.Kill()
		disk.PowerOn()
		fsys = disk.World.FS()
		if d := took("read after a kill", ops["read"]); d < 900*time.Millisecond {
			fail("a read after a kill mid-stall returned after %v: the kill ended the stall", d)
		}
		disk.SimDisk(0).Stall(time.Hour)
		disk.Crash()
		disk.PowerOn()
		fsys = disk.World.FS()
		if d := took("read after a power loss", func() error { _, err := fsys.Stat("."); return err }); d != 0 {
			fail("an operation after a power loss mid-stall took %v: the stall survived it", d)
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if failure != "" {
		t.Fatal(failure)
	}
}

// Verifies: [disk-stall]
// Timeline reports each stall ("stalled"), overlapping ones merged: a 1s stall, a 2s
// stall 500ms in (one span, 0 to 2.5s), then a 300ms stall at 3s cut short
// by a power loss 100ms in (3s to 3.1s), and an ongoing one Open. Fails on
// any other list.
func TestDiskStallsReported(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	disk := sim.AddMachine("disk", simworld.MachineOptions{})
	var got, ongoing []device.Span
	res := sim.Run(func(w *dst.World) {
		disk.SimDisk(0).Stall(time.Second)
		w.Sleep(500 * time.Millisecond)
		disk.SimDisk(0).Stall(2 * time.Second)
		w.Sleep(2500 * time.Millisecond)
		disk.SimDisk(0).Stall(300 * time.Millisecond)
		w.Sleep(100 * time.Millisecond)
		disk.Crash()
		got = stalls(disk.SimDisk(0))
		w.Sleep(time.Second)
		disk.SimDisk(0).Stall(time.Second)
		ongoing = stalls(disk.SimDisk(0))
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	want := []device.Span{{From: 0, To: 2500 * time.Millisecond}, {From: 3 * time.Second, To: 3100 * time.Millisecond}}
	if !slices.Equal(got, want) {
		t.Errorf("stalls %v, want %v", got, want)
	}
	if n := len(ongoing); n != 3 || !ongoing[2].Open || ongoing[2].From != 4100*time.Millisecond {
		t.Errorf("with a stall going on: %v, want a third, Open, from 4.1s", ongoing)
	}
}

// stalls is the disk's "stalled" periods' spans.
func stalls(f *simdisk.FS) []device.Span {
	var out []device.Span
	for _, sp := range f.Timeline() {
		if sp.What == "stalled" {
			out = append(out, sp.Span)
		}
	}
	return out
}

// Verifies: [stop-faults-ends-stall]
// Fails if: after StopFaults an operation still waits for a stall (one
// already blocked when it is called goes on then; one called after it
// doesn't wait), or the stall's "stalled" span doesn't end then. Against
// vacuity, the same stall without StopFaults holds an operation its full
// length.
func TestStopFaultsEndsStall(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	disk := sim.AddMachine("disk", simworld.MachineOptions{})
	other := sim.AddMachine("other", simworld.MachineOptions{})
	var blocked, after, unstopped time.Duration
	var spans []device.Span
	res := sim.Run(func(w *dst.World) {
		took := func(fsys dst.FS) time.Duration {
			start := w.Now()
			if _, err := fsys.Stat("."); err != nil {
				t.Errorf("stat: %v", err)
			}
			return w.Now().Sub(start)
		}
		// Without StopFaults: the whole stall.
		other.SimDisk(0).Stall(time.Second)
		unstopped = took(other.World.FS())

		disk.SimDisk(0).Stall(time.Hour)
		done := dst.MakeChan[time.Duration](w, 1)
		w.Go(func() { done.Send(took(disk.World.FS())) })
		w.Sleep(10 * time.Millisecond)
		disk.SimDisk(0).StopFaults()
		blocked, _ = done.Recv()
		after = took(disk.World.FS())
		spans = stalls(disk.SimDisk(0))
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if unstopped < time.Second {
		t.Fatalf("vacuous: a 1s stall held an operation only %v", unstopped)
	}
	if blocked != 10*time.Millisecond {
		t.Errorf("an operation blocked by a 1h stall returned after %v; StopFaults came at 10ms", blocked)
	}
	if after != 0 {
		t.Errorf("an operation after StopFaults took %v", after)
	}
	if want := []device.Span{{From: time.Second, To: time.Second + 10*time.Millisecond}}; !slices.Equal(spans, want) {
		t.Errorf("stall spans %v, want %v", spans, want)
	}
}
