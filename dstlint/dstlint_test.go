package dstlint_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/prince776/go-dst-kit/dstlint"
)

// Verifies: [flags-escapes], [respects-opt-in], [respects-ok], [flags-current]
// Fails if: an escape in an opted-in package goes unreported, a package
// without //dst:simulated is reported for anything but dst.Current, a use
// of dst.Current goes unreported in either kind of package, or //dst:ok
// doesn't suppress.
func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "sim", "plain")
}

// Verifies: [flags-unset-world], [respects-ok]
// Fails if: a literal leaving its World unset while one is at hand goes
// unreported (from a parameter, or a receiver two fields away, or with a
// method called on it that isn't a setter), or one is reported that sets
// it (in the literal, unkeyed, by a later assignment or setter, directly
// or through another setter), has no World at hand but its own variable,
// is excused with //dst:ok, or is in a _test.go file.
func TestUnsetWorld(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "unsetworld")
}

// Verifies: [flags-shared-primitive], [respects-ok]
// Fails if: a package-level variable that is or holds a waiting dst
// primitive (directly, in a var block, through NewCond, in an array or a
// nested struct) goes unreported, or one is reported that doesn't (a
// Pool, a pointer to a lock, a type's field), or //dst:ok doesn't excuse.
func TestSharedPrimitive(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "sharedprim")
}

// Verifies: [flags-pooled-world-value], [respects-ok]
// Fails if: a pool whose New makes a value holding a dst.Chan, Timer or
// Ticker (directly, through a nested struct, a pointer, a recursive
// type, a .New assignment, a sync.Pool) goes unreported, or one is
// reported that holds none, or //dst:ok doesn't excuse it.
func TestPooledWorldValue(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "pooled")
}

// Verifies: [flags-now-sub], [respects-ok]
// Fails if: Sub, Before, After, Compare or Equal goes unreported with a
// World's Now as either operand (the call, a variable only set from it,
// Now().Add, in parentheses) and the other another Now or of unknown
// origin (a parameter, a local also set otherwise or through its
// address); or one is reported against a time with no monotonic reading
// (time.Unix, UnixMilli, Date, Parse's first result, the zero Time, UTC,
// In, Round, Truncate, such a time plus a duration, a local only set
// from one: rosedb's batchid shape), on Since and Until, times with no
// World's Now in them, a variable set from something else too, a method
// that compares nothing (Round, Unix), or a line excused with //dst:ok.
func TestNowSub(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "nowsub")
}

// Verifies: [flags-ctx-watcher], [flags-real-clock-methods]
// Fails if: a go statement capturing a context, or a Done channel taken
// before it, or passing a context, isn't reported with the cancel-watcher
// fix (even excused with //dst:ok); an excused goroutine waiting on no
// context is reported; a plain go statement gets the cancel-watcher
// message; or x/time/rate's real-clock methods aren't reported while
// the time-taking forms are.
func TestCtxWatcherAndRealClockMethods(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "ctxwatch")
}

// Verifies: [flags-mutable-global], [respects-ok], [respects-opt-in]
// Fails if: a package-level variable written outside init (incremented,
// assigned, an element set or appended to, a field set, deleted from,
// changed through atomic.Int64.Add or sync.Map.Store, a pointer
// reassigned, op-assigned) goes unreported or names the wrong first
// write; or one is reported that is only set in its declaration or init,
// only read, written only in a _test.go file, shadowed by a local,
// excused with //dst:ok, or in a package that isn't opted in.
func TestMutableGlobal(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "mutglobal", "plain")
}
