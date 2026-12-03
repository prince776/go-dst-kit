// Package runhook lets the module's own tools (experimental/shrink, the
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
