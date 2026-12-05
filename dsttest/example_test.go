package dsttest_test

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// exampleOpts are the examples' options: one seed's worth of short phases,
// on clocks that read true time.
var exampleOpts = dsttest.Options{
	FaultPhase:    time.Second,
	RecoveryPhase: time.Second,
	Clock:         dsttest.ClockOptions{Synchronized: true},
}

// A simulation test declares the system (hosts), the traffic (the
// workload) and the promises (checks); the runner supplies seeds, faults
// and a replay line for any failure. RunSeed runs one seed and returns
// its result: here the store's promise holds.
func Example() {
	setup := func(h *dsttest.Harness) {
		stored := 0
		h.Host("db", func(w *dst.World) { // the system: a host and its main process
			for h.Phase() == dsttest.Faulty {
				w.Sleep(10 * time.Millisecond)
				stored++
			}
		})
		h.Final("something was stored", func(*dst.World) error { // a promise
			if stored == 0 {
				return errors.New("nothing stored")
			}
			return nil
		})
	}
	r := dsttest.RunSeed(1, exampleOpts, setup, nil)
	fmt.Println("seed", r.Seed, "error:", r.Err)
	// Output:
	// seed 1 error: <nil>
}

// Run is how a test sweeps seeds: in a _test.go file, a test function
// passes its *testing.T. Each failing seed is reported with its faults and
// a replay command.
func ExampleRun() {
	testStore := func(t *testing.T) {
		opts := dsttest.Options{Faults: fault.Enable("host.power-loss").Enable(faults.PowerLossEffects()...)}
		dsttest.Run(t, opts, func(h *dsttest.Harness) {
			h.Host("db", func(w *dst.World) { /* the store's main */ })
			h.Go(func(w *dst.World) { /* clients, recording what they were told */ })
			h.Final("acknowledged writes survive", func(*dst.World) error { return nil })
		})
	}
	_ = testStore
}

// A host's start function is its main process: it runs at boot and again
// after every restart, on what the disk kept.
func ExampleHarness_Host() {
	setup := func(h *dsttest.Harness) {
		boots := 0
		db := h.Host("db", func(w *dst.World) {
			boots++
			if f, err := w.FS().OpenFile("marker", os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				f.Sync()
				f.Close()
				dst.SyncDir(w.FS(), ".")
			}
		})
		h.Go(func(w *dst.World) {
			w.Sleep(100 * time.Millisecond)
			db.PowerOff() // power off: the disk keeps what was synced
			db.PowerOn()  // and on again: start runs from the top
			w.Sleep(100 * time.Millisecond)
			_, err := db.World().FS().Stat("marker")
			fmt.Println("boots:", boots, "marker kept:", err == nil)
		})
	}
	dsttest.RunSeed(1, exampleOpts, setup, nil)
	// Output:
	// boots: 2 marker kept: true
}

// Workload goroutines (h.Go) play the clients, on the test's own host,
// which never fails. One that never returns fails the seed as stuck.
func ExampleHarness_Go() {
	setup := func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			reply := dst.MakeChan[string](w, 0)
			reply.Recv() // nobody sends: this client waits forever
		})
	}
	r := dsttest.RunSeed(1, exampleOpts, setup, nil)
	var stuck *dsttest.StuckError
	fmt.Println(errors.As(r.Err, &stuck), stuck.Stuck)
	// Output:
	// true [workload1: receive from chan#1 (empty)]
}

// Always is an invariant, checked after every step of the run.
func ExampleHarness_Always() {
	setup := func(h *dsttest.Harness) {
		balance := 100
		h.Go(func(w *dst.World) {
			for range 3 {
				w.Sleep(time.Millisecond)
				balance -= 40 // no check for funds
			}
		})
		h.Always("balance never negative", func() error {
			if balance < 0 {
				return fmt.Errorf("balance %d", balance)
			}
			return nil
		})
	}
	r := dsttest.RunSeed(1, exampleOpts, setup, nil)
	fmt.Println(r.Err)
	// Output:
	// invariant "balance never negative" broken: balance -20
}

// Final checks run once, at the end of the run, after the workload is
// done and the system has had a recovery phase without faults.
func ExampleHarness_Final() {
	setup := func(h *dsttest.Harness) {
		sent, received := 0, 0
		h.Go(func(w *dst.World) {
			for range 5 {
				sent++
				if sent != 3 { // a message lost
					received++
				}
			}
		})
		h.Final("every message received", func(*dst.World) error {
			if received != sent {
				return fmt.Errorf("sent %d, received %d", sent, received)
			}
			return nil
		})
	}
	r := dsttest.RunSeed(1, exampleOpts, setup, nil)
	fmt.Println(r.Err)
	// Output:
	// final check "every message received" failed: sent 5, received 4
}

// Sometimes declares, in setup, a behaviour some seed of the sweep must
// reach, and returns its marker; each call of the marker counts it in the
// run's coverage. A sweep in which no seed called it fails.
func ExampleHarness_Sometimes() {
	setup := func(h *dsttest.Harness) {
		retried := h.Sometimes("retried")
		h.Go(func(w *dst.World) {
			for i := range 10 {
				if i%4 == 0 {
					retried()
				}
			}
		})
	}
	r := dsttest.RunSeed(1, exampleOpts, setup, nil)
	fmt.Println(r.Coverage["retried"])
	// Output:
	// 3
}

// A service host is the fake of a service you don't run: dst.Call to
// "bank.*" crosses the simulated network to it, so an outage or a cut
// reaches the call.
func ExampleHarness_Service() {
	setup := func(h *dsttest.Harness) {
		balance := 0 // the fake's state: outside the host, so it outlives an outage
		bank := h.Service("bank", func(w *dst.World) {})
		h.Go(func(w *dst.World) {
			deposit := func() error {
				return dst.Do(w, "bank.deposit", func() error { balance += 10; return nil })
			}
			fmt.Println("up:", deposit(), balance)
			bank.PowerOff() // the service goes down
			err := deposit()
			fmt.Println("down:", err != nil, balance)
		})
	}
	dsttest.RunSeed(1, exampleOpts, setup, nil)
	// Output:
	// up: <nil> 10
	// down: true 10
}

// Mount puts part of a host's tree on a disk of its own, with faults of
// its own: a log on one disk, data on another. A rename between them
// fails, as across real disks.
func ExampleMount() {
	setup := func(h *dsttest.Harness) {
		h.Host("db", func(w *dst.World) {
			fsys := w.FS()
			fsys.MkdirAll("wal", 0o755)
			dst.WriteFile(fsys, "wal/seg1", []byte("record"), 0o644)
			err := fsys.Rename("wal/seg1", "seg1")
			fmt.Println(strings.Contains(fmt.Sprint(err), "cross-device"))
		}, dsttest.Mount("wal"))
	}
	dsttest.RunSeed(1, exampleOpts, setup, nil)
	// Output:
	// true
}

// DefaultFaults is a broad mix to start from; a Mix enables faults by
// name, and a name enables its family ("disk.errors" is every
// disk.errors.*).
func ExampleDefaultFaults() {
	all := dsttest.DefaultFaults()
	narrow := fault.Enable("host.power-loss", "link.cut").Enable(faults.PowerLossEffects()...)
	_, _ = all, narrow
	fmt.Println(faults.PowerLossEffects())
	// Output:
	// [disk.torn disk.power-loss-in-io disk.holes]
}

// Waiting says what each of a host's goroutines is blocked on: the first
// question for a run that never finishes.
func ExampleHost_Waiting() {
	setup := func(h *dsttest.Harness) {
		db := h.Host("db", func(w *dst.World) {
			var mu dst.Mutex
			mu.Lock()
			w.GoNamed("flusher", func() { mu.Lock() }) // waits for a lock nobody releases
			w.Sleep(time.Hour)
		})
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			for _, g := range db.Waiting() {
				fmt.Println(g)
			}
		})
	}
	dsttest.RunSeed(1, exampleOpts, setup, nil)
	// Output:
	// db.main: sleep until 1h0m0s
	// flusher: lock
}
