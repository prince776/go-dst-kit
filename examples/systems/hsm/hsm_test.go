package hsm_test

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/hsm"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// #region logged
// logged wraps the wal disk, logging each open. It implements none of a
// disk's optional interfaces: Unwrap keeps them (LockFile, disk.stall).
type logged struct {
	device.Disk
	env sim.Env
}

func (l logged) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	l.env.Logf("open %s", name)
	return l.Disk.OpenFile(name, flag, perm)
}
func (l logged) Unwrap() any { return l.Disk }

// #endregion logged

func harness(bugs hsm.Bugs) func(h *dsttest.Harness) { return harnessSaw(bugs, false) }

// harnessSaw is harness; with stalls, each run notes (Harness.Note) the
// wal disk's stalled periods ("wal stalls").
func harnessSaw(bugs hsm.Bugs, stalls bool) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		table := NewTable() // outside every host: its rows outlive an outage
		// The endpoint azuretable.* calls cross; its process only stays up.
		h.Service("azuretable", func(w *dst.World) { w.Sleep(time.Hour) })
		db1 := h.Host("db1", func(w *dst.World) {
			s, err := hsm.NewService(w, dst.Device[hsm.Module](w, "hsm-a"), faultyTable{table}, bugs)
			if err != nil {
				return // the process restarts with its host, or not at all
			}
			if ln, err := w.Net().Listen("tcp", "db1:1"); err == nil {
				s.Serve(ln)
			}
		},
			dsttest.Device("hsm-a", func(env sim.Env) *Fake { return NewFake(env) }),
			dsttest.Mount("wal", dsttest.Disk(func(env sim.Env) device.Disk { return logged{dsttest.DefaultDisk(env), env} }), dsttest.Named("wal")))
		h.Process(db1, "sidecar", func(w *dst.World) {
			hsm.Health(w, dst.Device[hsm.Module](w, "hsm-a"), 100*time.Millisecond)
		})
		unsigned, acked := map[string]bool{}, []string{}
		h.Go(func(w *dst.World) {
			// A client keeps at a request while the service is away,
			// however long a fault keeps it away (a termination can last
			// the whole fault phase), and gives up only a second before
			// the run ends: the recovery phase is the service's time to
			// come back and answer.
			start := w.Now()
			for i := 0; h.Phase() == dsttest.Faulty; i++ {
				msg := fmt.Sprint("m", i)
				unsigned[msg] = true
				for unsigned[msg] && w.Since(start) < 9*time.Second {
					if err := hsm.Sign(w, "db1:1", msg); err == nil {
						delete(unsigned, msg)
						acked = append(acked, msg)
					} else {
						w.Sleep(50 * time.Millisecond)
					}
				}
			}
		})
		h.Final("every request signed", func(*dst.World) error {
			if stalls {
				n := 0
				for _, e := range h.Timeline().For("db1") {
					if e.What == dsttest.Stalled && strings.Contains(e.Target, "wal") {
						n++
					}
				}
				h.Note("wal stalls", n)
			}
			if len(unsigned) > 0 {
				return fmt.Errorf("%d requests never signed", len(unsigned))
			}
			log, err := dst.ReadFile(db1.World().FS(), "wal/log")
			if err != nil {
				return err
			}
			for _, msg := range acked {
				if sig, ok := table.Get(msg); !ok || sig != "sig("+msg+")" {
					return fmt.Errorf("%s acknowledged, stored as %q, %v", msg, sig, ok)
				}
				if !strings.Contains(string(log), msg+" sig("+msg+")\n") {
					return fmt.Errorf("%s acknowledged, not in the log", msg)
				}
			}
			return nil
		})
	}
}

func opts(faults fault.Mix) dsttest.Options {
	return dsttest.Options{Seeds: 300, Faults: faults.With(Fail), FaultPhase: 5 * time.Second, RecoveryPhase: 5 * time.Second}
}

var everything = fault.Enable("process.terminate", "host.power-loss", "link.cut", "clock.step", "disk.stall", "hsm.fail", "points.latency")

// Verifies: [every-request-signed]
// Fails if: a request is never signed, or one acknowledged isn't in the
// log and the table with its signature, under terminations, power
// losses, cut links, clock steps, a stalled wal disk and a busy HSM
// (ReuseSession's plant shows the check can fail).
func TestHSM(t *testing.T) {
	dsttest.Run(t, opts(everything), harness(hsm.Bugs{}))
}

// ReuseSession is caught by a termination: the fake ends the dead
// process's session (ProcessGone), and the reused ID is no one's.
func TestPlantedReuseSession(t *testing.T) {
	o := opts(fault.Enable("process.terminate", "points.latency"))
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, harness(hsm.Bugs{ReuseSession: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught ReuseSession", rep.Runs)
	}
	if f := rep.Failed[0]; !strings.Contains(f.Err.Error(), `"every request signed"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
}

// Without crashes the session lives: the plant passes everything else.
func TestReuseSessionNeedsCrashes(t *testing.T) {
	o := opts(fault.Enable("link.cut", "clock.step", "disk.stall", "hsm.fail", "points.latency"))
	o.Seeds = 100 // a control: with the fault class it lacks, these 100 seeds catch the plant
	o.DeterminismChecks = -1
	if rep := dsttest.Sweep(t, o, harness(hsm.Bugs{ReuseSession: true})); len(rep.Failed) > 0 {
		t.Fatalf("ReuseSession failed without crashes: seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
}

// The wal disk is behind a wrapper that implements no capability: LockFile
// finds the simdisk's through Unwrap (else NewService fails, every seed),
// and so does disk.stall, which this shows strikes the wal disk itself.
func TestWrappedWalStalls(t *testing.T) {
	o := opts(fault.Enable("disk.stall"))
	o.Seeds, o.DeterminismChecks = 20, -1
	rep := dsttest.Run(t, o, harnessSaw(hsm.Bugs{}, true))
	if dsttest.SumNotes[int](rep, "wal stalls") == 0 && rep.Runs > 1 { // not a one-seed replay (-dst.seed)
		t.Fatalf("%d seeds of disk.stall never stalled the wrapped wal disk", rep.Runs)
	}
}
