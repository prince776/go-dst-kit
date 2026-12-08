package dsttest

import (
	"context"
	"fmt"
	"io"
	"path"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// T is a testing.TB scoped to one run (a seed, or an explored path) of a
// simulation: hand it to test-side code that takes a testing.TB (a test
// helper, testify's assert and require, gotest.tools, quicktest) and that
// code runs inside the simulation unchanged. Harness.T makes it.
//
// A *T is safe to share: make it once in setup and capture it in any
// number of h.Go goroutines, nested w.Go children, fakes and service code.
// Error from any goroutine of the run fails the seed as the check the T
// is named for; FailNow, Fatal and require.* end the simulated goroutine
// that called them, whichever it is. That differs from testing.T, whose
// FailNow is legal only on the test's goroutine: here every simulated
// goroutine is the simulation's, so ending one is safe. Production code
// never takes a TB; only the test's side does (workloads, fakes, checks).
//
// Its methods, as testing.TB's, with these meanings:
//
//   - Error, Errorf, Fail: the seed fails as the check (an
//     *InvariantError of the T's name, which Plants match), with the
//     caller's file:line ahead of the message. The run stops at its next
//     step, as at any failure; only its first failure is the seed's
//     error, a later one is logged ("also failed").
//   - FailNow, Fatal, Fatalf: fail as Error does, then end the calling
//     goroutine (runtime.Goexit: its deferred calls run, and no recover
//     stops it). In an Always check, a State or Progress function, they
//     end the check instead.
//   - Skip, Skipf, SkipNow: a seed can't be skipped, so the seed fails (a
//     *MisuseError: skip before dsttest.Run, outside the simulation) and
//     the goroutine ends as with FailNow. Skipped is then true.
//   - Failed: whether the seed has failed, by any check.
//   - Log, Logf, Output, Attr: the run's event log (-dst.v, bundles),
//     with the caller's file:line; a failing seed's report shows the last
//     lines its T values logged (Result.TLog).
//   - Helper: as testing's: file:line is the helper's caller's.
//   - Cleanup: run once the seed's Final checks pass, last registered
//     first, on the test's host (a cleanup may use the World; its Error
//     fails the seed). A seed that fails runs none: its goroutines stop
//     where they are, as a killed process's do, and what a run makes is
//     simulated, so nothing real is left behind.
//   - ArtifactDir (Go 1.26's): as TempDir, but one directory per check,
//     the same at every call; it ends with the seed, as everything
//     simulated does.
//   - TempDir: a new empty directory on the calling goroutine's host's
//     disk, made durably (it survives a crash, as a directory made before
//     the system started would), named tmp/dsttest/<check>/NNN on that
//     process's filesystem: the same in every run of the seed. It is
//     simulated, so the disk's faults reach it; a host's start function
//     runs at each boot, so a data directory that must outlive restarts
//     is a fixed path, not a TempDir. Called from setup, which runs on no
//     host of the system, it fails the seed: a directory there would be on
//     the test's own host, where no host's code finds it.
//   - Context: a context carrying the calling goroutine's World, canceled
//     just before the cleanups run.
//   - Setenv, Chdir: the calling process's environment and working
//     directory (World.Setenv, dst.Chdir), never the test process's.
//   - Name: the test's name and the run's path ("TestStore/seed=5").
//
// From a goroutine the World didn't start, a T fails the seed (a
// *MisuseError) rather than reach the run's state, and FailNow, Fatal and
// Skip return instead of ending that goroutine, which isn't the run's.
// Used after its run has ended, it panics on the test's own goroutine;
// from any other (a finalizer, a raw goroutine) the call is dropped.
//
// Verified:
//   - [tb-error-fails-seed] Error, Errorf and Fail from any goroutine of
//     the run (setup, h.Go, a nested w.Go, a host's process, a Final
//     check) fail exactly the seeds that call them, in worker processes
//     and in-process, as an *InvariantError of the T's name whose first
//     line holds the caller's file:line; the T's name counts as a check
//     Plants match.
//   - [tb-failnow-ends-goroutine] FailNow, Fatal and a require-style
//     helper fail the seed as the check and end the calling goroutine:
//     the code after the call never runs, and its deferred calls do. In an
//     Always check they fail the seed and the run returns. (That
//     EndGoroutine's Goexit isn't reported as a stray one is the
//     scheduler's [goexit-reported].)
//   - [tb-helper-site] Helper moves the reported file:line to the
//     helper's caller, as testing's does.
//   - [tb-cleanup-lifo] Cleanups run after the Final checks of a seed
//     that hasn't failed, last registered first, on a simulated goroutine
//     that may use the World; a cleanup's Error fails the seed and the
//     cleanups after it don't run; a failed seed runs none.
//   - [tb-tempdir-simulated] TempDir makes a new, empty, durable directory
//     on the calling process's simulated filesystem, unique within the
//     run and named the same in every run of the seed; nothing is made on
//     the real disk; ArtifactDir gives the same directory at every
//     call. From setup either fails the seed.
//   - [tb-context] Context carries the calling goroutine's World and is
//     canceled before the cleanups run.
//   - [tb-skip-fails] Skip fails the seed with a *MisuseError and ends the
//     goroutine; Skipped is then true.
//   - [tb-foreign-misuse] A T used from a goroutine the World didn't start
//     fails the seed with a *MisuseError, and the goroutine goes on:
//     FailNow, Fatal and Skip from it return, never ending a goroutine
//     that isn't the run's (a finalizer's ends Go's finalizer goroutine,
//     [foreign-caller-survives]).
//   - [tb-after-run] A T used after its run has ended panics, naming it,
//     on the test's own goroutine (one running a test, subtest, benchmark
//     or fuzz function); from any other goroutine (a finalizer, a raw
//     goroutine, another run's) the call is dropped: a panic there would
//     end the process, and with it whatever seed it runs next.
//   - [tb-headline] A failure's first line is the caller's file:line and
//     the message's first line, or, for a testify message, its Error
//     field: two different assertions have two Signatures.
//   - [tb-complete] T defines every method of testing.TB itself: none
//     reaches the nil testing.TB it embeds.
//   - [tb-shared] Harness.T with one name returns the same *T, and the
//     run's T values share Failed, cleanups and temporary directories.
//   - [tb-log-and-process] A failed run's Result.TLog is the last 20 lines
//     its T values logged (Log, Logf, Output; its failure included); a run
//     that passed has none. Setenv and Chdir change the calling process's
//     environment and directory, not the test process's. Name is the
//     test's name and the run's path.
//   - [outer-tb-flip] A run during which the test's tree went from
//     passing to failed fails as a *MisuseError pointing at h.T, unless it
//     failed on its own. The tree, in a worker process (which runs this one
//     test), is every test of the process: the t given to Run or Sweep, its
//     parent, a mock controller's t; in this process, that t's top-level
//     test. A worker where it happened reports itself poisoned and is
//     replaced, so a later run there is judged on a tree that hadn't
//     failed. In this process the run is blamed only if it ran alone; with
//     others in flight no seed is blamed, and the test fails naming the
//     runs in flight and -dst.parallel=1. There the tree stays failed: only
//     the first such run is caught (testing fails the test anyway), and the
//     determinism check doesn't call its rerun, which can't see it, a
//     divergence. A tree that had failed before the run (a worker mirrors
//     the test's earlier failures) gives no report. In this process, a
//     flip of only a t above the one given to Run or Sweep (which a
//     subtest running in parallel beside it, or a race report, fails too)
//     says so: its message is that the test tree failed during the seed's
//     run and another subtest or a race report may be the cause; a flip of
//     that t itself, or in a worker, says the seed's code failed it.
type T struct {
	tb    // nil: a testing.TB method T doesn't define panics, never reaching a real *testing.T ([tb-complete])
	r     *tbRun
	check string
}

// tb is testing.TB, embedded unexported (its unexported method is what
// lets T satisfy the interface).
type tb = testing.TB

var _ testing.TB = (*T)(nil)

// tbLogKeep is how many of a run's T log lines its Result keeps.
const tbLogKeep = 20

// tbRun is a run's T state, shared by its T values.
type tbRun struct {
	h        *Harness
	byName   map[string]*T
	helpers  map[string]bool // functions that called Helper
	cleanups []func()
	temps    int
	skipped  bool
	log      []string // the last tbLogKeep lines logged
	ctx      context.Context
	cancel   context.CancelFunc
	ended    atomic.Bool // the run's Result is built: a T used now is misused (read from any goroutine)
	mu       sync.Mutex
}

// T returns the run's testing.TB whose failures are the check name (see
// T). Calling it again with the name returns the same *T. Make one per
// check you want failures labelled by (h.T("client"),
// h.T("ledger-invariant")), not one per goroutine. An empty name panics.
func (h *Harness) T(check string) *T {
	if check == "" {
		panic("dsttest: Harness.T with an empty check name")
	}
	if h.tb == nil {
		h.tb = &tbRun{h: h, byName: map[string]*T{}, helpers: map[string]bool{}}
	}
	if t := h.tb.byName[check]; t != nil {
		return t
	}
	t := &T{r: h.tb, check: check}
	h.tb.byName[check] = t
	if !slices.Contains(h.failChecks, check) {
		h.failChecks = append(h.failChecks, check) // a check the setup declares, for Plants
	}
	return t
}

// where says on which goroutine a T method runs: a task of its run, the
// run's loop (a check between steps), or neither (misused). Used after
// the run, it panics on the test's own goroutine, and is not ok (the call
// dropped) on any other ([tb-after-run]).
func (t *T) where(method string) (task *sched.Task, loop bool, ok bool) {
	r := t.r
	if r.ended.Load() {
		if !onTestGoroutine() {
			return nil, false, false
		}
		panic(fmt.Sprintf("dsttest: T(%q).%s of seed %d used after its run ended", t.check, method, r.h.seed))
	}
	s := r.h.sim.S
	if s.OnLoop() {
		return nil, true, true
	}
	if ct := sched.CurrentTask(); ct != nil && s.HeldByCaller() {
		return ct, false, true
	}
	r.h.Fail(&MisuseError{Message: fmt.Sprintf("dsttest: T(%q).%s from a goroutine the World didn't start (a raw go statement, a finalizer, another run's goroutine): use the T only on the run's own goroutines ([tb-foreign-misuse])", t.check, method), Stack: string(debug.Stack())})
	return nil, false, false
}

// onTestGoroutine reports whether the caller is a goroutine testing runs
// a test function on (a test's, a subtest's, a benchmark's, a fuzz
// target's): its stack holds testing's runner of it.
func onTestGoroutine() bool {
	pcs := make([]uintptr, 64)
	for {
		n := runtime.Callers(1, pcs)
		if n < len(pcs) {
			pcs = pcs[:n]
			break
		}
		pcs = make([]uintptr, 2*len(pcs))
	}
	frames := runtime.CallersFrames(pcs)
	for {
		f, more := frames.Next()
		switch f.Function {
		case "testing.tRunner", "testing.fRunner", "testing.(*B).runN":
			return true
		}
		if !more {
			return false
		}
	}
}

// site is the caller's file:line, past T's own methods and the functions
// that called Helper: the full path, and the base name for messages.
func (t *T) site() (full, short string) {
	pcs := make([]uintptr, 32)
	n := runtime.Callers(3, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	t.r.mu.Lock()
	defer t.r.mu.Unlock()
	for {
		f, more := frames.Next()
		if !strings.HasPrefix(f.Function, "github.com/prince776/go-dst-kit/dsttest.(*T).") && !t.r.helpers[f.Function] {
			return fmt.Sprintf("%s:%d", f.File, f.Line), fmt.Sprintf("%s:%d", path.Base(f.File), f.Line)
		}
		if !more {
			return "", "?"
		}
	}
}

// headline is a failure's first line: the message's first non-blank
// line, or, for a testify message, its Error field (all its lines) and
// its Messages ([tb-headline]).
func headline(msg string) string {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	if !strings.HasPrefix(lines[0], "Error Trace:") { // testify's layout
		return strings.TrimSpace(lines[0])
	}
	fields := map[string][]string{}
	label := ""
	for _, l := range lines {
		if m := testifyLabel.FindStringSubmatch(l); m != nil {
			label = m[1]
			l = l[len(m[0]):]
		}
		if l = strings.TrimSpace(l); l != "" {
			fields[label] = append(fields[label], l)
		}
	}
	h := strings.Join(fields["Error"], " ")
	if m := fields["Messages"]; len(m) > 0 {
		h += "; " + strings.Join(m, " ")
	}
	if h == "" {
		return strings.TrimSpace(lines[0])
	}
	return h
}

// testifyLabel is a testify field's label at the start of its line
// ("Error:", "Messages:"), the first line's indentation trimmed.
var testifyLabel = regexp.MustCompile(`^\t?([A-Z][A-Za-z ]*[a-z]):\s*\t`)

// fail fails the seed as t's check with msg.
func (t *T) fail(method, msg string) {
	if _, _, ok := t.where(method); !ok {
		return
	}
	full, short := t.site()
	head := headline(msg)
	text := short + ": " + head
	if strings.TrimSpace(msg) != head {
		text += "\n" + strings.TrimRight(msg, "\n")
	}
	h := t.r.h
	if h.sim.S.Err() != nil {
		h.Logf("also failed: %s: %s", t.check, text)
		return
	}
	t.r.keep("--- FAIL " + t.check + ": " + text)
	if h.rec != nil {
		h.rec.failing(h, full)
	}
	h.sim.S.Fail(&InvariantError{Name: t.check, Err: tbError(text)})
}

// tbError is a T failure's error: its text (it crosses processes as text
// anyway).
type tbError string

func (e tbError) Error() string { return string(e) }

// keep adds a line to the run's T log.
func (r *tbRun) keep(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log = append(r.log, line)
	if len(r.log) > tbLogKeep {
		r.log = r.log[len(r.log)-tbLogKeep:]
	}
}

// end ends the calling goroutine ([tb-failnow-ends-goroutine]) if it is
// the run's; to any other it returns ([tb-foreign-misuse]).
func (t *T) end() {
	t.r.h.sim.S.EndGoroutine()
}

func (t *T) Fail()                             { t.fail("Fail", "failed") }
func (t *T) Error(args ...any)                 { t.fail("Error", sprintln(args...)) }
func (t *T) Errorf(format string, args ...any) { t.fail("Errorf", fmt.Sprintf(format, args...)) }

func (t *T) FailNow() {
	t.fail("FailNow", "FailNow")
	t.end()
}

func (t *T) Fatal(args ...any) {
	t.fail("Fatal", sprintln(args...))
	t.end()
}

func (t *T) Fatalf(format string, args ...any) {
	t.fail("Fatalf", fmt.Sprintf(format, args...))
	t.end()
}

func (t *T) Failed() bool {
	if _, _, ok := t.where("Failed"); !ok {
		return true
	}
	return t.r.h.sim.S.Err() != nil
}

func (t *T) skip(method, msg string) {
	if _, _, ok := t.where(method); ok {
		_, short := t.site()
		t.r.skipped = true
		h := t.r.h
		h.Fail(&MisuseError{Message: fmt.Sprintf("dsttest: T(%q).%s at %s in seed %d: %s. A seed can't be skipped (the sweep would count it as passing): call t.Skip before dsttest.Run, outside the simulation ([tb-skip-fails])", t.check, method, short, h.seed, strings.TrimSpace(msg)), Stack: string(debug.Stack())})
	}
	t.end()
}

func (t *T) SkipNow()                         { t.skip("SkipNow", "SkipNow") }
func (t *T) Skip(args ...any)                 { t.skip("Skip", sprintln(args...)) }
func (t *T) Skipf(format string, args ...any) { t.skip("Skipf", fmt.Sprintf(format, args...)) }

func (t *T) Skipped() bool {
	t.where("Skipped")
	return t.r.skipped
}

func (t *T) log(method, msg string) {
	if _, _, ok := t.where(method); !ok {
		return
	}
	_, short := t.site()
	line := short + ": " + strings.TrimRight(msg, "\n")
	t.r.keep(line)
	t.r.h.Logf("[%s] %s", t.check, line)
}

func (t *T) Log(args ...any)                 { t.log("Log", sprintln(args...)) }
func (t *T) Logf(format string, args ...any) { t.log("Logf", fmt.Sprintf(format, args...)) }

func (t *T) Attr(key, value string) { t.log("Attr", "attr "+key+"="+value) }

// Output is a writer to the event log, as Log: each line written is
// logged once it ends.
func (t *T) Output() io.Writer {
	t.where("Output")
	return &tbWriter{t: t}
}

type tbWriter struct {
	t   *T
	buf []byte
}

func (w *tbWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := strings.IndexByte(string(w.buf), '\n')
		if i < 0 {
			return len(p), nil
		}
		w.t.log("Output", string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
}

func (t *T) Helper() {
	if _, _, ok := t.where("Helper"); !ok {
		return
	}
	pc, _, _, ok := runtime.Caller(1)
	if !ok {
		return
	}
	f := runtime.FuncForPC(pc)
	if f == nil {
		return
	}
	t.r.mu.Lock()
	t.r.helpers[f.Name()] = true
	t.r.mu.Unlock()
}

func (t *T) Name() string {
	t.where("Name")
	name := "seed=" + t.r.h.path.String()
	if tn := t.r.h.opts.testName; tn != "" {
		name = tn + "/" + name
	}
	return name
}

func (t *T) Cleanup(fn func()) {
	if _, _, ok := t.where("Cleanup"); ok && fn != nil {
		t.r.cleanups = append(t.r.cleanups, fn)
	}
}

// world is the calling task's World, failing the seed as t.method's
// misuse when there is none (the loop, a foreign goroutine).
func (t *T) world(method string) *dst.World {
	task, loop, ok := t.where(method)
	if !ok {
		return nil
	}
	if loop || task == nil {
		t.fail(method, fmt.Sprintf("T.%s in a check run between steps (Always, State, Progress): it uses the World, which a check there may not", method))
		return nil
	}
	return dst.Current()
}

func (t *T) TempDir() string {
	return t.mkdir("TempDir", func() string { // numbered once the call is known sound
		t.r.temps++
		return path.Join("tmp", "dsttest", sanitizeName(t.check), fmt.Sprintf("%03d", t.r.temps))
	})
}

// ArtifactDir is testing.TB's from Go 1.26: as testing's without
// -artifacts, a directory for the test's output files, the same one at
// every call (for the check, on the calling process's filesystem). It is
// simulated, as TempDir's is, and ends with the seed: an artifact to keep
// is written by the test after the run.
func (t *T) ArtifactDir() string {
	return t.mkdir("ArtifactDir", func() string { return path.Join("tmp", "dsttest-artifacts", sanitizeName(t.check)) })
}

// mkdir makes dir, durably, on the calling process's filesystem, for
// TempDir and ArtifactDir ([tb-tempdir-simulated]).
func (t *T) mkdir(method string, name func() string) string {
	w := t.world(method)
	if w == nil {
		t.end()
		return "" // a goroutine not the run's goes on
	}
	h := t.r.h
	if !h.setupDone && sched.CurrentTask() == h.root {
		h.Fail(&MisuseError{Message: fmt.Sprintf("dsttest: T(%q).%s in setup: setup runs on no host of the system, and a directory made here would be on the test's own host, where no host's code finds it. "+
			"Call %s in the host's start function or a workload goroutine, or give the host a fixed path ([tb-tempdir-simulated])", t.check, method, method), Stack: string(debug.Stack())})
		t.end()
		return ""
	}
	dir := name()
	fsys := w.FS()
	if err := fsys.MkdirAll(dir, 0o777); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	for d := dir; ; d = path.Dir(d) { // durable: each new name is in its parent's synced entries
		if err := dst.SyncDir(fsys, path.Dir(d)); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if path.Dir(d) == "." {
			break
		}
	}
	return dir
}

// sanitizeName makes a check name a path element, as testing does a test
// name for TempDir.
func sanitizeName(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func (t *T) Context() context.Context {
	w := t.world("Context")
	if w == nil {
		return context.Background()
	}
	if t.r.ctx == nil {
		t.r.ctx, t.r.cancel = dst.WithCancel(t.r.h.test.World, context.Background())
	}
	return dst.WithWorld(t.r.ctx, w)
}

func (t *T) Setenv(key, value string) {
	if w := t.world("Setenv"); w != nil {
		if err := w.Setenv(key, value); err != nil {
			t.Fatalf("Setenv: %v", err)
		}
	}
}

func (t *T) Chdir(dir string) {
	if w := t.world("Chdir"); w != nil {
		if err := dst.Chdir(w.FS(), dir); err != nil {
			t.Fatalf("Chdir: %v", err)
		}
	}
}

// cleanup runs the run's cleanups, on the test's main goroutine once the
// Final checks passed: the context canceled first, then the cleanups,
// last registered first ([tb-cleanup-lifo]).
func (r *tbRun) cleanup() {
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	for len(r.cleanups) > 0 && r.h.sim.S.Err() == nil {
		fn := r.cleanups[len(r.cleanups)-1]
		r.cleanups = r.cleanups[:len(r.cleanups)-1]
		fn()
	}
}

// finish ends the run's T values: a cleanup not run is logged, and a T
// used from now on panics.
func (r *tbRun) finish() []string {
	if r == nil {
		return nil
	}
	if n := len(r.cleanups); n > 0 {
		r.h.Logf("%d T cleanups not run: the seed failed", n)
	}
	r.ended.Store(true)
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.log...)
}

// sprintln is fmt.Sprintln without its newline, as testing's Log formats.
func sprintln(args ...any) string {
	return strings.TrimSuffix(fmt.Sprintln(args...), "\n")
}
