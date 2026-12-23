package dstlint_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/prince776/go-dst-kit/dstlint"
)

// Verifies: [flags-escapes], [respects-opt-in], [respects-ok], [flags-dst-current]
// Fails if: an escape in an opted-in package, or in one that imports dst
// without a marker, goes unreported; a package out of scope (marked
// //dst:real, or importing dst only in its tests) is reported for
// anything but dst.Current; a use
// of dst.Current goes unreported in either kind of package, or //dst:ok
// doesn't suppress.
func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "sim", "plain", "implicit", "testonly")
}

// Verifies: [real-world-tests-unchecked]
// Fails if: a test file that builds the real World and doesn't import
// dsttest is reported (the wal trial's migrated tests were, for every
// sync/atomic call), or a simulation test (imports dsttest, even beside
// realworld) or a helper importing only dst goes unchecked.
func TestRealWorldTestsUnchecked(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "realtests")
}

// Verifies: [flags-unset-world], [respects-ok]
// Fails if: a literal leaving its World unset while one is at hand goes
// unreported (from a parameter, or a receiver two fields away, or with a
// method called on it that isn't a setter), or one is reported that sets
// it (in the literal, unkeyed, by a later assignment or setter, directly
// or through another setter), has no World at hand but its own variable,
// is excused with //dst:ok, or is in a _test.go file; or a nested
// literal's field set later (p.child.w = w) excuses the outer literal's
// own World, or a set of the outer's excuses the nested one's; or a set
// that may not run (in an if, in both branches, in a defer or closure,
// a deferred setter) excuses the literal, or one that always runs (after
// an early return, after the branch that made the literal) doesn't.
func TestUnsetWorld(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "unsetworld")
}

// Verifies: [flags-global-primitive], [respects-ok]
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

// Verifies: [flags-context-watcher], [flags-real-clock-methods]
// Fails if: a go statement capturing a context, or a Done channel taken
// before it, or passing a context, isn't reported with the cancel-watcher
// fix (even excused with //dst:ok), including through a local function
// variable assigned a literal that waits; an excused goroutine waiting on
// no context is reported; a plain go statement gets the cancel-watcher
// message; or x/time/rate's real-clock methods (Wait, WaitN, Allow,
// Reserve, Tokens, SetLimit, SetBurst, Delay, Cancel) aren't reported
// while the time-taking forms are.
func TestCtxWatcherAndRealClockMethods(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "ctxwatch")
}

// Verifies: [flags-global-mutable], [respects-ok], [respects-opt-in]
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

// Verifies: [respects-ok], [names-rules]
// Fails if: a trailing //dst:ok excuses the next line; one alone on its
// line doesn't excuse the next; "rule: why" excuses another rule, or
// doesn't excuse its own; a //dst:ok with no reason (or none after the
// rule), or naming an unknown rule, excuses anything or isn't reported;
// //dst:okay excuses; a leading "Note:" (any case, or several words
// with commas) excuses every rule instead of being reported; the report
// of an unknown or renamed rule doesn't say how to write a bare reason;
// or //dst:ok: why doesn't excuse every rule; or a report lacks its
// rule's name.
func TestOkScope(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "okscope")
}

// Verifies: [flags-escapes], [server-advice]
// Fails if: an http.Client literal or new(http.Client) without a
// Transport, a Client's Timeout (in the literal or set later), an
// http.Transport literal, TLS serving, TimeoutHandler, httptest servers,
// name resolution (functions, DefaultResolver, ListenConfig), Unix
// sockets, os.Symlink, Pipe, OpenRoot, Getwd or os/exec goes unreported;
// a *http.Client declaration, a Client with a Transport, the http.Server
// type or its Shutdown is reported; or http.Server's serving methods are
// reported without advice that keeps the server in production.
func TestNetEscapes(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "netescape")
}

// Verifies: [flags-escapes], [flags-dst-current]
// Fails if: a dot import of a listed package or of dst goes unreported,
// or a name reached through one (a function, a type, dst.Current) does.
func TestDotImport(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "dotimport", "dotdst")
}

// Verifies: [names-rules]
// Fails if: -disable=now-sub leaves now-sub's report or takes another
// rule's with it, or an unknown rule name isn't an error.
func TestDisable(t *testing.T) {
	set := func(v string) {
		if err := dstlint.Analyzer.Flags.Set("disable", v); err != nil {
			t.Fatal(err)
		}
	}
	set("now-sub")
	defer set("")
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "disabled")
	set("no-such-rule")
	rt := &recorder{T: t}
	analysistest.Run(rt, analysistest.TestData(), dstlint.Analyzer, "disabled")
	if !strings.Contains(rt.msgs, `unknown rule "no-such-rule"`) {
		t.Errorf("-disable=no-such-rule: want an unknown-rule error, got %q", rt.msgs)
	}
}

// Verifies: [only-rules]
// Fails if: -only=now-sub reports another rule (escape, on the fixture's
// time.Sleep) or misses now-sub; with -only=now-sub,escape and
// -disable=now-sub, now-sub is still reported or escape isn't; a broken //dst:ok
// goes unreported under -only; or an unknown name, or an empty one
// (a trailing comma), isn't an error that lists the rules.
func TestOnly(t *testing.T) {
	set := func(only, disable string) {
		for name, v := range map[string]string{"only": only, "disable": disable} {
			if err := dstlint.Analyzer.Flags.Set(name, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer set("", "")
	set("now-sub", "")
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "only")
	set("now-sub,escape", "now-sub")
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "onlyless")
	for _, bad := range []string{"no-such-rule", "now-sub,"} {
		set(bad, "")
		rt := &recorder{T: t}
		analysistest.Run(rt, analysistest.TestData(), dstlint.Analyzer, "only")
		if !strings.Contains(rt.msgs, "-only: unknown rule") || !strings.Contains(rt.msgs, "rules: escape, ") {
			t.Errorf("-only=%s: want an unknown-rule error listing the rules, got %q", bad, rt.msgs)
		}
	}
}

// recorder collects analysistest's errors instead of failing.
type recorder struct {
	*testing.T
	msgs string
}

func (r *recorder) Errorf(format string, args ...any) { r.msgs += fmt.Sprintf(format, args...) + "\n" }

// Verifies: [flags-exit], [flags-iter-pull], [flags-gc-timing],
// [flags-process-state], [flags-map-order], [flags-hidden-order],
// [flags-escapes] (os/signal beyond NotifyContext)
// Fails if: os.Exit, log.Fatal*, a Logger's Fatal*, klog's Fatal and
// Exit, zap's and logrus's Fatal* (functions and methods), log.Panic*,
// iter.Pull and Pull2, SetFinalizer, AddCleanup, weak.Make, os's process
// identity and environment, a registry call outside init (expvar, the
// default mux, flag, prometheus, promauto), a map range whose body makes
// a World operation (directly, through a call given the World, or
// through the package's own functions and methods), sync.Map.Range,
// reflect's MapRange and MapKeys, maphash.MakeSeed, NumGoroutine, an
// ordering of addresses, or signal.Ignore, Reset or Stop goes unreported;
// or one is reported that is fine: logging that doesn't exit, ranging
// over a sequence, a registry call in init, in main of package main or in
// a package-level initializer, a registry or mux or flag set of its own,
// a map range with a pure body or one that only logs, address equality.
func TestRuntimeRules(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "runtimerules", "regmain")
}

// Verifies: [flags-cgo]
// Fails if: import "C" in a simulated package goes unreported.
func TestCgoImport(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "cgoimport")
}

// Verifies: [flags-setup-state]
// Fails if: a setup given to dsttest.Run, Sweep, Explore, Plants or a Runner's
// Run (a function literal, a function of the package, a local variable
// holding a literal, or what a local or package factory returns) that
// assigns, increments, appends to, sets an element or field of, deletes
// from, calls a pointer-receiver method of the package on, or changes
// through sync/atomic or a sync.Map a variable declared outside it, or
// hands its address (or a map) to a package function that writes
// through it (directly, through a method on it, by handing it on, or
// variadically), in a _test.go file, goes unreported when the test reads
// the variable after the run (or, for a package variable, another test
// reads it), also from a goroutine the setup starts; or one is reported
// that is fine: state made inside the setup or the factory, a variable
// read only before the run or overwritten after it, a package variable
// only the package's code reads, a helper that rebinds or only reads its
// pointer parameter, RunSeed (one seed in this process), a non-test
// file, an excused line.
//
// Verifies: [flags-run-order]
// Fails if: a run inside a map range goes unreported, also with a
// condition between them and inside a subtest's function; or one is
// reported that is fine: a run in a slice range, in a subtest (t.Run)
// per map entry, or under an if, loop or switch reading an earlier
// Report, or a stop (t.Fatalf, a stopping helper) on one before a later
// run.
func TestSetupState(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "setupstate")
}

// Verifies: [flags-atomic], [flags-step-result]
// Fails if: a sync/atomic function or type goes unreported in a
// simulated package, dst's typed atomic is reported, an excused line is
// reported; or dst.Step's result thrown away (a statement, _ =, defer)
// goes unreported, or a checked or kept one is reported.
func TestAtomicAndStepResult(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "atomics", "stepresult")
}

// Verifies: [flags-real-world], [respects-ok], [respects-opt-in]
// Fails if: realworld.Default or realworld.New in a simulated package's
// non-test file goes unreported (a nil World's fallback, a plain call, a
// function value, a func main outside package main, a helper of package
// main, an excuse naming another rule); or one is reported that is fine:
// dst.Or or dst.Current as the fallback, a line excused with //dst:ok
// real-world (trailing or alone above), main of package main (and a
// closure in it), a _test.go file (even a simulation test's), or a
// //dst:real package.
func TestRealWorld(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "realworlduse", "realworldmain", "realworldreal")
}

// Verifies: [flags-root-context], [flags-from-context], [respects-ok]
// Fails if: a context.Background or TODO where a context parameter or a
// World is at hand goes unreported (a parameter, a receiver field), or is
// reported with neither at hand, in a _test.go file, in package main
// func main, or excused with //dst:ok; or a dst.FromContext where a
// World is at hand goes unreported, or one is reported where none is.
func TestRootContext(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "rootctx", "rootctxmain")
}

// Verifies: [flags-call-op-ctx]
// Fails if: a dst.Call whose operation literal ignores its context
// parameter while capturing an outer context that reaches dst.FromContext
// goes unreported; or one is reported that uses its parameter (directly
// or passed on), needs no context, or is a named function.
func TestCallOpCtx(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "callopctx")
}

// Verifies: [flags-map-order]
// Fails if: a range over maps.Keys, Values or All (directly, collected,
// or through a variable) making World operations goes unreported, or one
// over a sorted copy is reported.
func TestMapsOrder(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "maporder")
}

// Verifies: [flags-escapes]
// Fails if: a standard-library entry point that reaches the network, the
// disk, processes, the host or the clock (crypto/tls, syscall, os's
// process calls and Stdin, net/smtp, textproto, rpc, syslog, database/sql,
// ServeFile and http.Dir, zip and template file readers, debug/*, plugin,
// os/user, cookiejar, a ReverseProxy with no Transport) goes unreported,
// or a proxy given a Transport is reported, or "use nothing ..." is
// written.
func TestRealIO(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), dstlint.Analyzer, "realio")
}

// Verifies: [flags-map-order]
// Fails if: finding what implements an interface takes time that grows with
// the square of the package's types or worse: 1,500 types with a call
// through an interface each took minutes, and take under a second.
func TestMapOrderBigPackage(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "src", "github.com"), os.DirFS(filepath.Join(analysistest.TestData(), "src", "github.com"))); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("//dst:simulated\npackage big\n\nimport \"github.com/prince776/go-dst-kit/dst\"\n\ntype I interface{ Close(); Extra() }\n")
	for i := range 1500 {
		fmt.Fprintf(&b, "type T%[1]d struct{ w *dst.World; i I }\nfunc (t *T%[1]d) Close() { t.w.Sleep(1) }\nfunc (t *T%[1]d) Use() { t.i.Close() }\n", i)
	}
	if err := os.MkdirAll(filepath.Join(dir, "src", "big"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "big", "big.go"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	analysistest.Run(t, dir, dstlint.Analyzer, "big")
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("a package of 1,500 types took %v", d)
	}
}
