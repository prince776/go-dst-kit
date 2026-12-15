package dsttest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/sim"
)

// crashFault is a user-written component's per-call fault: it cuts its
// host's power inside the call (CrashSelf).
var crashFault = fault.PerCall("test.crash-in-call", fault.Chance(0.02, 0.02), fault.OffShare(0))

type crasher struct{ env sim.Env }

func (c *crasher) call() {
	if c.env.Happens(crashFault) {
		c.env.CrashSelf()
	}
}

// Verifies: [timeline-names-call-fault]
// Fails if a bundle's timeline entry begun by a per-call fault (a user
// component's power loss inside its call, 3 seeds) has no call fault
// number, or one that isn't the number the event log gives that fault's
// firing ("inject: call fault N ... test.crash-in-call"); or (vacuous) no
// seed has such an entry.
func TestTimelineNamesCallFault(t *testing.T) {
	o := Options{Faults: fault.Enable("host.pause").Set("host.pause", fault.OffShare(0)).With(crashFault),
		FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	setup := func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			d := dst.Device[*crasher](w, "crasher")
			for {
				d.call()
				w.Sleep(5 * time.Millisecond)
			}
		}, Device("crasher", func(env sim.Env) *crasher { return &crasher{env: env} }))
	}
	seen := 0
	for seed := uint64(1); seed <= 3; seed++ {
		dir := t.TempDir()
		if _, err := bundleAt("TestTimelineNamesCallFault", o, setup, Path{Seed: seed}, 0, dir, nil); err != nil {
			t.Fatal(err)
		}
		b, err := bundle.Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		fired := map[int]bool{}
		for _, e := range b.Events {
			var n int
			if _, err := fmt.Sscanf(e.Msg, "inject: call fault %d", &n); err == nil && strings.Contains(e.Msg, "test.crash-in-call") {
				fired[n] = true
			}
		}
		for _, e := range b.Timeline {
			if e.Fault != "test.crash-in-call" {
				continue
			}
			seen++
			if e.Call == 0 || !fired[e.Call] {
				t.Errorf("seed %d: timeline entry %+v: its call fault number isn't one the log fired (%v)", seed, e, fired)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no timeline entry of the call fault in 3 seeds: vacuous")
	}
}
