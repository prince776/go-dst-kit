package dsttest

import (
	"reflect"
	"testing"
	"time"
)

// Verifies: [disk-error-latency]
// Fails if: over 300 seeds and four fault sets, a seed's Swarm differs
// from its draw without error latencies in any field but EIOLatency and
// NoSpaceLatency; a seed without DiskErrors has them; an EIO latency is
// outside [1ms, 1s) or an ENOSPC one isn't 10µs; or (against vacuity) the
// EIO latencies don't reach both below 10ms and above 100ms.
func TestDiskErrorLatency(t *testing.T) {
	const seeds = 300
	all := Faults{Crash: true, Kill: true, Partition: true, Disk: true, Network: true, Pause: true, Gray: true, Loss: true, DiskErrors: true}
	fast, slow := 0, 0
	for _, f := range []Faults{{DiskErrors: true}, {Crash: true, Disk: true}, all, {Crash: true, Disk: true, DiskErrors: true}} {
		for seed := uint64(1); seed <= seeds; seed++ {
			noErrLatency = true
			base := newSwarm(seed, f, time.Minute)
			noErrLatency = false
			got := newSwarm(seed, f, time.Minute)
			eio, nospace := got.EIOLatency, got.NoSpaceLatency
			switch {
			case !f.DiskErrors && (eio != 0 || nospace != 0):
				t.Fatalf("seed %d (%+v): error latencies without DiskErrors: %v, %v", seed, f, eio, nospace)
			case f.DiskErrors && (eio < time.Millisecond || eio >= time.Second || nospace != 10*time.Microsecond):
				t.Fatalf("seed %d (%+v): error latencies %v, %v", seed, f, eio, nospace)
			}
			if f.DiskErrors && eio < 10*time.Millisecond {
				fast++
			}
			if eio > 100*time.Millisecond {
				slow++
			}
			got.EIOLatency, got.NoSpaceLatency = 0, 0
			if !reflect.DeepEqual(got, base) {
				t.Fatalf("seed %d (%+v): Swarm differs from its draw without error latencies in more than their fields", seed, f)
			}
		}
	}
	if fast == 0 || slow == 0 {
		t.Errorf("EIO latencies below 10ms: %d, above 100ms: %d; want both", fast, slow)
	}
}
