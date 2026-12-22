package dsttest

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// Verifies: [empty-sweep-noted]
// Fails if: a sweep whose workload never touches what the enabled faults
// act on (the built-in disk, or a device of the test's own with a fault
// of its own) gets no note naming them, or one naming a property; the
// same sweep with a workload that does gets a note; a sweep that declares
// no Sometimes isn't told that it requires nothing, or one that does is;
// or a failing sweep, or a shard of one, gets notes.
func TestEmptySweepNoted(t *testing.T) {
	shard := false
	sweep := func(busy, require, fail bool) []string {
		o := Options{Seeds: 8, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1,
			Faults: fault.Enable("disk.errors.write", "disk.fsync-strict").Set("disk.errors.write", fault.OffShare(0), fault.Chance(1, 1)).
				Set("disk.fsync-strict", fault.OffShare(0)).With(flakyFault)}
		return emptySweepNotes(Sweep(t, o, func(h *Harness) {
			wrote := func() {}
			if require {
				wrote = h.Sometimes("wrote")
			}
			h.Host("db", func(w *dst.World) {
				wrote()
				if busy {
					f, err := w.FS().OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
					if err == nil {
						f.Write([]byte("x"))
					}
					for range 100 {
						dst.Device[*flaky](w, "flaky").env.Happens(flakyFault)
					}
				}
			}, Device("flaky", func(env sim.Env) *flaky { return &flaky{env: env} }))
			h.Final("ok", func(*dst.World) error {
				if fail {
					return io.ErrUnexpectedEOF
				}
				return nil
			})
		}), shard)
	}
	idle := sweep(false, false, false)
	if len(idle) != 2 || !strings.Contains(idle[0], "not one fault fired") || !strings.Contains(idle[0], "disk.errors.write, my.flaky.") || !strings.Contains(idle[1], "nothing is declared") {
		t.Errorf("an idle workload's notes: %q; want the two faults named (not the property), and that nothing is required", idle)
	}
	if n := sweep(true, true, false); len(n) != 0 {
		t.Errorf("a workload that meets every fault, with a Sometimes, has notes: %q", n)
	}
	if n := sweep(false, true, false); len(n) != 1 || strings.Contains(n[0], "nothing is declared") {
		t.Errorf("an idle workload with a Sometimes: %q; want only the faults' note", n)
	}
	shard = true
	if n := sweep(false, false, false); len(n) != 0 {
		t.Errorf("a shard, which ran some of the sweep's seeds, has notes: %q", n)
	}
	shard = false
	if n := sweep(false, false, true); len(n) != 0 {
		t.Errorf("a failing sweep has notes beside its failure: %q", n)
	}
}

// Verifies: [empty-sweep-noted]
// Fails if: a built-in fault that did fire is listed as never fired,
// because it counts its injections under another name: a system that uses
// disk, TCP and UDP, with the default faults on in every seed and enough
// seeds, leaves one listed. points.latency fires only without
// fault.Points, whose own slowness it is otherwise (the negative case: a
// fault that does nothing is listed).
func TestDefaultFaultsAllCount(t *testing.T) {
	if testing.Short() {
		t.Skip("a longer sweep")
	}
	if rep := busySweep(t, DefaultFaults().Off(fault.Points).Enable("points.latency")); len(rep.unfired) > 0 {
		t.Errorf("never fired in %d busy seeds: %v", rep.Runs, rep.unfired)
	}
	if rep := busySweep(t, DefaultFaults().Enable("points.latency")); len(rep.unfired) != 1 || rep.unfired[0] != "points.latency" {
		t.Errorf("with fault.Points on, never fired: %v; want only points.latency", rep.unfired)
	}
}

// busySweep runs a system that does all the default faults act on.
func busySweep(t *testing.T, mix fault.Mix) Report {
	return Sweep(t, Options{Seeds: 150, Faults: mix, DeterminismChecks: -1, KeepGoing: true}, func(h *Harness) {
		h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		serve := func(w *dst.World) {
			w.Go(func() {
				for {
					pc, err := w.Net().ListenPacket("udp", ":8")
					for b := make([]byte, 8); err == nil; {
						_, _, err = pc.ReadFrom(b)
					}
					w.Sleep(100 * time.Millisecond)
				}
			})
			w.Go(func() {
				for i := 0; ; i++ {
					if f, err := w.FS().OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644); err == nil {
						f.WriteAt(make([]byte, 9000), int64(i%7)*4096)
						f.ReadAt(make([]byte, 10), 0)
						f.Sync()
						f.Close()
					}
					dst.SyncDir(w.FS(), ".")
					w.FS().Rename("f", "g")
					w.Sleep(20 * time.Millisecond)
				}
			})
			ln, err := w.Net().Listen("tcp", ":9")
			for err == nil {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				w.Go(func() { io.Copy(c, c); c.Close() })
			}
		}
		h.Host("a", serve)
		h.Host("b", serve)
		h.Go(func(w *dst.World) {
			for h.Phase() == Faulty {
				dst.Inject(w, "svc.op")
				if c, err := dst.DialTimeout(w, "tcp", "a:9", time.Second); err == nil {
					c.SetDeadline(w.Now().Add(time.Second))
					c.Write([]byte("hi"))
					io.ReadFull(c, make([]byte, 2))
					c.Close()
				}
				if c, err := w.Net().Dial("udp", "b:8"); err == nil {
					c.Write([]byte("hi"))
					c.Close()
				}
				w.Sleep(20 * time.Millisecond)
			}
		})
	})
}
