// Package runhook lets the module's own tools (dsttest/shrink, the
// determinism golden test) run a test's paths through dsttest's runner,
// which isn't public API: dsttest sets New when it is linked in. The
// types travel as any, since this package can't import dsttest; the
// callers know them.
package runhook

import (
	"testing"
	"time"
)

// Runner runs a test's paths (dsttest.Path) in its worker processes,
// with the faults off switched off and, if non-zero, the fault phase
// replaced, and returns their dsttest.Results, in order.
type Runner interface {
	Run(paths []any, off []string, faultPhase time.Duration) []any
	Close()
}

// New returns a Runner for test t's paths under opts (a dsttest.Options)
// and setup (a func(*dsttest.Harness)). Set by dsttest's init.
var New func(t testing.TB, opts, setup any) Runner

// InProcess returns opts (a dsttest.Options) with its runs made in the
// calling process instead of worker processes, as dsttest's InProcessForTest
// does for dsttest's own tests. Set by dsttest's init; for the module's
// other packages whose own tests chain many sweeps (device/devicetest's
// contract checks), behind their test-only hooks: the shipped code paths
// keep their runs in worker processes.
var InProcess func(opts any) any

// StepsOf is how many steps the run of w (a *dst.World) has taken, and
// whether w is simulated at all (false for the real World). Set by dst's
// init; for device/devicetest's check that a connection's address getters
// take no step.
var StepsOf func(w any) (uint64, bool)

// RaceOffWhy says why a sweep of test t would run its seeds in the test's
// own process, where race detection (which runs in worker processes) is
// off: "-dst.inprocess", no worker processes on this platform, a TB with
// no name; "" when its seeds run in workers. Set by dsttest's init; for
// device/devicetest's race check, which can't judge a device without it.
var RaceOffWhy func(t testing.TB) string
