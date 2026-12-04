package fault_test

import (
	"fmt"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// A Mix chooses the faults a test enables, by name: a name enables its
// family, and Off takes one back out.
func ExampleEnable() {
	m := fault.Enable("host.power-loss", "disk.errors").Enable(faults.Network()...).Off("disk.errors.close")
	for _, name := range []string{"host.power-loss", "disk.errors.fsync", "disk.errors.close", "link.reset", "link.cut"} {
		fmt.Println(name, m.Enables(name))
	}
	// Output:
	// host.power-loss true
	// disk.errors.fsync true
	// disk.errors.close false
	// link.reset true
	// link.cut false
}

// A test declares its own fault the way the built-ins are declared: a
// name, a schedule, a choice of target, and what to do to it. This one
// freezes a host for a moment (a long GC pause in a VM), and a Mix turns
// it on beside the built-ins.
func ExampleScheduled() {
	gcPause := fault.Scheduled("app.gc-pause", fault.Every(200*time.Millisecond, time.Second), fault.AnyHost(),
		func(h fault.Host, inj *fault.Injection) fault.Undo {
			if !h.Pause() { // refused: it is down, or paused already
				return fault.Undo{}
			}
			return inj.For(h.Resume)
		}, fault.Lasting(10*time.Millisecond, 100*time.Millisecond))

	opts := dsttest.Options{Faults: fault.Enable("app.gc-pause").With(gcPause), FaultPhase: 5 * time.Second}
	paused := false
	for seed := uint64(1); seed <= 10 && !paused; seed++ { // the fault is off in some seeds
		r := dsttest.RunSeed(seed, opts, func(h *dsttest.Harness) {
			h.Host("app", func(w *dst.World) { w.Sleep(time.Hour) })
		}, nil)
		paused = r.Coverage["fault: app.gc-pause"] > 0
	}
	fmt.Println("paused a host:", paused)
	// Output:
	// paused a host: true
}
