package dsttest_test

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// countingNet wraps a network as a test's own device would (to count, to
// trace), delegating device.Network alone, and gives what it wraps.
type countingNet struct{ inner device.Network }

func (c countingNet) Attach(h sim.Host) dst.Net { return c.inner.Attach(h) }
func (c countingNet) HostDown(host string)      { c.inner.HostDown(host) }
func (c countingNet) ProcessGone(p string)      { c.inner.ProcessGone(p) }
func (c countingNet) Block(from, to string)     { c.inner.Block(from, to) }
func (c countingNet) Heal()                     { c.inner.Heal() }
func (c countingNet) StopFaults()               { c.inner.StopFaults() }
func (c countingNet) Unwrap() any               { return c.inner }

// Verifies: [latency-through-wrappers]
// Fails if: a run whose network wraps the default one (Unwrap, no
// Latency of its own) reports no latency in its Settings, or other
// latency than the same seed unwrapped.
func TestLatencyThroughWrappers(t *testing.T) {
	setup := func(h *dsttest.Harness) { h.Go(func(w *dst.World) { w.Sleep(time.Millisecond) }) }
	// With link.latency-spike on, only the network knows the run's mean
	// (the drawn one, x20): a runner that misses the wrapped network's
	// Latency reports the drawn mean.
	o := dsttest.Options{FaultPhase: 10 * time.Millisecond, RecoveryPhase: time.Millisecond, DeterminismChecks: -1,
		Faults: fault.Enable("link.latency-spike").Set("link.latency-spike", fault.OffShare(0))}
	plain := dsttest.RunSeed(3, o, setup, nil)
	o.Network = func(env sim.Env) device.Network { return countingNet{dsttest.DefaultNetwork(env)} }
	wrapped := dsttest.RunSeed(3, o, setup, nil)
	if plain.Settings.MeanLatency == 0 {
		t.Fatalf("vacuous: the default network reports no latency")
	}
	if wrapped.Settings.MinLatency != plain.Settings.MinLatency || wrapped.Settings.MeanLatency != plain.Settings.MeanLatency {
		t.Errorf("wrapped, the run's latency is %v+%v; unwrapped %v+%v", wrapped.Settings.MinLatency, wrapped.Settings.MeanLatency, plain.Settings.MinLatency, plain.Settings.MeanLatency)
	}
}
