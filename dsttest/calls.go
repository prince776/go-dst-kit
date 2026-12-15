package dsttest

import (
	"flag"
	"fmt"
	"sync"
	"testing"
)

// flagRun picks one call of Run, Sweep, Explore or Plants in a test.
var flagRun = flag.Int("dst.run", 0, "run only the K-th call of Run, Sweep, Explore or Plants in the test (counted from 1); the other calls return at once. A replay line carries it when the failing call is not the test's first")

// A test may call Run (or Sweep, Explore, Plants) more than once. The
// calls are numbered per test, in the order the test makes them, from 1:
// a bundle, a replay line and the manifest's "run" name the call, and
// -dst.run=K makes a replay play that call alone, so one replay reaches
// exactly one Run.

var (
	callsMu sync.Mutex
	calls   = map[any]int{} // by the test's testing.T: the calls made so far
)

// beginCall numbers a call of Run, Sweep, Explore or Plants made with t,
// and says whether -dst.run leaves it out. A call that is left out logs
// one line and returns at once (an empty report: a test that asserts on
// it in a replay of another call sees that).
func beginCall(t testing.TB, kind string) (k int, skip bool) {
	t.Helper()
	key := realTB(t)
	callsMu.Lock()
	calls[key]++
	k = calls[key]
	callsMu.Unlock()
	if *flagRun != 0 && k != *flagRun {
		t.Logf("dst: -dst.run=%d: this %s (call %d in this test) is skipped", *flagRun, kind, k)
		return k, true
	}
	return k, false
}

// inheritCall makes sub, a subtest Plants runs, belong to Plants' call k:
// its bundles and replay line name that call.
func inheritCall(sub testing.TB, k int) {
	callsMu.Lock()
	calls[realTB(sub)] = k
	callsMu.Unlock()
}

// callOf is the number of the latest call made with t: 1 for a test that
// made none (a subtest Plants runs).
func callOf(t testing.TB) int {
	callsMu.Lock()
	defer callsMu.Unlock()
	return max(calls[realTB(t)], 1)
}

// callSuffix is the bundle directory's mark for call k of a test: none for
// the first (the layout of a test that calls Run once), "#2" for the
// second. '#' is a character the test's own name loses in a directory
// name, so no test's name makes it.
func callSuffix(k int) string {
	if k < 2 {
		return ""
	}
	return fmt.Sprintf("#%d", k)
}

// withCall is o for call k of the test, when the request says (0: o's own).
func (o Options) withCall(k int) Options {
	if k > 0 {
		o.call = k
	}
	return o
}
