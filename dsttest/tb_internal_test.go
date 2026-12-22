package dsttest

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// tbOpts are short runs for the T tests.
var tbOpts = Options{Seeds: 6, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, KeepGoing: true}

// tbBad: the seeds that call the T in the sweeps below.
func tbBad(seed uint64) bool { return seed%3 == 2 }

// requireNoError is a require.NoError: testify's shape (Helper, Errorf,
// FailNow), without the dependency.
func requireNoError(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Errorf("Received unexpected error:\n%v", err)
		t.FailNow()
	}
}

// seedsOf is the seeds of a report's failures.
func failedSeeds(rep Report) []uint64 {
	var out []uint64
	for _, f := range rep.Failed {
		out = append(out, f.Seed)
	}
	slices.Sort(out)
	return out
}

// thisLine is the caller's line in this file.
func thisLine() string {
	_, _, line, _ := runtime.Caller(1)
	return fmt.Sprintf("tb_internal_test.go:%d", line)
}

// Verifies: [tb-error-fails-seed]
// Fails if: a T's Errorf from h.Go or a host's process doesn't fail
// exactly the seeds that call it, in worker processes and in-process (a
// worker's run passing is the silent pass this replaces), or fails them
// as something other than an *InvariantError of the T's name with the
// call's file:line, or the name isn't a check of the run; or Errorf from
// setup, a nested w.Go or a Final check doesn't fail the run.
func TestTBErrorFailsSeed(t *testing.T) {
	setup := func(h *Harness) {
		c := h.T("c")
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			if h.Seed() == 2 {
				c.Errorf("workload saw seed %d", h.Seed())
			}
		})
		h.Host("db", func(w *dst.World) {
			if h.Seed() == 5 {
				c.Error("host saw seed", h.Seed())
			}
		})
	}
	in := tbOpts
	in.inProcess = true
	reps := map[string]Report{"in-process": Sweep(t, in, setup)}
	if !*flagInProcess {
		reps["workers"] = Sweep(t, tbOpts, setup)
	}
	for mode, rep := range reps {
		if got := failedSeeds(rep); !slices.Equal(got, []uint64{2, 5}) {
			t.Fatalf("%s: failing seeds %v, want [2 5]; %v", mode, got, rep.Failed)
		}
		for _, f := range rep.Failed {
			var ie *InvariantError
			if !errors.As(f.Err, &ie) || ie.Name != "c" || !strings.Contains(firstLine(f.Err), "tb_internal_test.go:") {
				t.Fatalf("%s: seed %d failed with %v; want an InvariantError \"c\" naming the call's file:line", mode, f.Seed, f.Err)
			}
			if f.Seed == 2 && !strings.Contains(firstLine(f.Err), "workload saw seed 2") {
				t.Fatalf("%s: seed 2's first line is %q", mode, firstLine(f.Err))
			}
			if !slices.Contains(f.checks, "c") {
				t.Fatalf("%s: the run's checks %v lack the T's name", mode, f.checks)
			}
		}
	}

	where := map[string]func(h *Harness, c *T){
		"setup":  func(h *Harness, c *T) { c.Fail() },
		"nested": func(h *Harness, c *T) { h.Go(func(w *dst.World) { w.Go(func() { c.Errorf("nested") }) }) },
		"Final": func(h *Harness, c *T) {
			h.Final("f", func(*dst.World) error { c.Errorf("in a Final"); return nil })
		},
	}
	for name, call := range where {
		r := RunSeed(1, tbOpts, func(h *Harness) { call(h, h.T("c")) }, nil)
		var ie *InvariantError
		if !errors.As(r.Err, &ie) || ie.Name != "c" {
			t.Fatalf("%s: got %v, want the check \"c\" failed", name, r.Err)
		}
	}
}

// Verifies: [tb-failnow-ends-goroutine]
// Fails if: a require-style helper (Errorf then FailNow) or Fatalf, from
// h.Go, a nested w.Go, a host, setup, a Final check or an Always check,
// doesn't fail the run as the check, lets the code after it run, skips
// the goroutine's deferred calls, or is reported as a stray Goexit; or,
// in a Final check, the later Final checks run.
func TestTBFailNowEndsGoroutine(t *testing.T) {
	type flags struct{ after, deferred bool }
	end := func(c *T, f *flags, fatal bool) {
		defer func() { f.deferred = true }()
		if fatal {
			c.Fatalf("fatal")
		} else {
			requireNoError(c, errors.New("boom"))
		}
		f.after = true
	}
	where := map[string]func(h *Harness, body func()){
		"h.Go":   func(h *Harness, body func()) { h.Go(func(*dst.World) { body() }) },
		"nested": func(h *Harness, body func()) { h.Go(func(w *dst.World) { w.Go(body) }) },
		"host":   func(h *Harness, body func()) { h.Host("db", func(*dst.World) { body() }) },
		"setup":  func(h *Harness, body func()) { body() },
		"Final":  func(h *Harness, body func()) { h.Final("f", func(*dst.World) error { body(); return nil }) },
	}
	for name, place := range where {
		for _, fatal := range []bool{false, true} {
			var f flags
			var later bool
			r := RunSeed(1, tbOpts, func(h *Harness) {
				c := h.T("c")
				place(h, func() { end(c, &f, fatal) })
				h.Final("later", func(*dst.World) error { later = true; return nil })
			}, nil)
			var ie *InvariantError
			if !errors.As(r.Err, &ie) || ie.Name != "c" || f.after || !f.deferred || later {
				t.Fatalf("%s (fatal %v): got %v; after ran %v, deferred ran %v, a later Final ran %v; want the check failed, the goroutine ended, its defers run",
					name, fatal, r.Err, f.after, f.deferred, later)
			}
		}
	}
	// In an Always check: the check ends, the run fails as the check and returns.
	var after bool
	done := make(chan Result, 1)
	go func() {
		done <- RunSeed(1, tbOpts, func(h *Harness) {
			c := h.T("c")
			h.Always("a", func() error {
				if h.Elapsed() > 10*time.Millisecond {
					requireNoError(c, errors.New("boom"))
					after = true
				}
				return nil
			})
			h.Go(func(w *dst.World) { w.Sleep(50 * time.Millisecond) })
		}, nil)
	}()
	select {
	case r := <-done:
		var ie *InvariantError
		if !errors.As(r.Err, &ie) || ie.Name != "c" || after {
			t.Fatalf("Always: got %v, after ran %v; want the check \"c\" failed", r.Err, after)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Always: FailNow hung the run")
	}
}

// Verifies: [goexit-reported] (through dsttest)
// Fails if: a bare runtime.Goexit, or FailNow on a TB that isn't the
// run's (testing's, which ends the goroutine with runtime.Goexit), in a
// workload passes the seed, in a worker process or in-process, or the
// failure doesn't point at h.T.
func TestStrayGoexitFailsSeed(t *testing.T) {
	setup := func(h *Harness) {
		h.Go(func(*dst.World) {
			if tbBad(h.Seed()) {
				runtime.Goexit()
			}
		})
	}
	in := tbOpts
	in.inProcess = true
	reps := map[string]Report{"in-process": Sweep(t, in, setup)}
	if !*flagInProcess {
		reps["workers"] = Sweep(t, tbOpts, setup)
	}
	for mode, rep := range reps {
		if got := failedSeeds(rep); !slices.Equal(got, []uint64{2, 5}) {
			t.Fatalf("%s: failing seeds %v, want [2 5]", mode, got)
		}
		for _, f := range rep.Failed {
			var me *MisuseError
			if !errors.As(f.Err, &me) || !strings.Contains(me.Message, "h.T(check)") {
				t.Fatalf("%s: seed %d: %v; want a MisuseError pointing at h.T", mode, f.Seed, f.Err)
			}
		}
	}
}

// fakeOuter is a test's own testing.TB as simulated code would misuse
// it: a failure with the message "outer" marks it failed without failing
// the real test (so this test can watch the runner see it); any other
// (the kit's own) fails the real test.
type fakeOuter struct {
	*testing.T
	failed atomic.Bool
	// keep: the kit's own failures are kept here rather than failing the
	// real test (a test of the backstop's report).
	keep bool
	mu   sync.Mutex
	kept []string
}

func (f *fakeOuter) Failed() bool { return f.failed.Load() || f.T.Failed() }
func (f *fakeOuter) Errorf(format string, a ...any) {
	if format == "outer" {
		f.failed.Store(true)
		return
	}
	if f.keep {
		f.mu.Lock()
		f.kept = append(f.kept, fmt.Sprintf(format, a...))
		f.mu.Unlock()
		return
	}
	f.T.Helper()
	f.T.Errorf(format, a...)
}

// Verifies: [outer-tb-flip]
// Fails if: simulated code failing the test's own testing.TB (Errorf, no
// Goexit) passes the seed: in worker processes, the second seed that
// does it in one worker (the worker not replaced once its t stayed
// failed) or either seed at all; in-process, the first seed that does.
// Or, the negative case, a sweep whose code never touches it fails.
func TestOuterTBFlip(t *testing.T) {
	f := &fakeOuter{T: t}
	var outer testing.TB = f // what the setup captures, as a test's t
	one := tbOpts
	one.Parallel = 1 // one worker: it must be replaced to see the second seed
	setup := func(h *Harness) {
		h.Go(func(*dst.World) {
			if tbBad(h.Seed()) {
				outer.Errorf("outer")
			}
		})
	}
	in := one
	in.inProcess = true
	// Workers first: a worker mirrors the test's earlier failures (it
	// fails its t where the test's had failed by then), after which the
	// backstop can't see a flip.
	var workers Report
	if !*flagInProcess {
		workers = Sweep(f, one, setup)
	}
	clean := Sweep(f, in, func(h *Harness) { h.Go(func(*dst.World) {}) })
	inRep := Sweep(f, in, setup)
	if len(clean.Failed) != 0 {
		t.Fatalf("a sweep that never touched the test's t failed: %v", clean.Failed)
	}
	check := func(mode string, rep Report, want []uint64) {
		if got := failedSeeds(rep); !slices.Equal(got, want) {
			t.Fatalf("%s: failing seeds %v, want %v", mode, got, want)
		}
		for _, r := range rep.Failed {
			var me *MisuseError
			if !errors.As(r.Err, &me) || !strings.Contains(me.Message, "test's own *testing.T") {
				t.Fatalf("%s: seed %d: %v; want the outer-t MisuseError", mode, r.Seed, r.Err)
			}
		}
	}
	check("in-process", inRep, []uint64{2}) // the t stays failed: the first seed only
	if !*flagInProcess {
		check("workers", workers, []uint64{2, 5})
	}
}

// Verifies: [tb-helper-site]
// Fails if: a failure through a helper that calls Helper names the
// helper's line rather than its caller's, or one through a helper that
// doesn't names its caller's.
func TestTBHelperSite(t *testing.T) {
	var call, inside string
	marked := func(c testing.TB) { c.Helper(); c.Errorf("marked") }
	plain := func(c testing.TB) { inside = thisLine(); c.Errorf("plain") }
	r1 := RunSeed(1, tbOpts, func(h *Harness) { call = thisLine(); marked(h.T("c")) }, nil)
	r2 := RunSeed(1, tbOpts, func(h *Harness) { plain(h.T("c")) }, nil)
	inside = strings.Replace(inside, fmt.Sprint(lineOf(inside)), fmt.Sprint(lineOf(inside)), 1)
	if !strings.HasPrefix(firstLine(errors.Unwrap(r1.Err)), call+": marked") {
		t.Fatalf("with Helper: %q, want it at the caller, %s", firstLine(errors.Unwrap(r1.Err)), call)
	}
	if !strings.HasPrefix(firstLine(errors.Unwrap(r2.Err)), inside+": plain") {
		t.Fatalf("without Helper: %q, want it in the helper, %s", firstLine(errors.Unwrap(r2.Err)), inside)
	}
}

func lineOf(site string) int {
	var n int
	fmt.Sscanf(site[strings.LastIndexByte(site, ':')+1:], "%d", &n)
	return n
}

// Verifies: [tb-cleanup-lifo]
// Verifies: [tb-context]
// Fails if: cleanups run first-registered first, before the Final
// checks, or can't use the World; the context isn't canceled by then or
// doesn't carry the caller's World; a cleanup's Errorf doesn't fail the
// seed or a later cleanup still runs; or a failed seed's cleanups run.
func TestTBCleanupLIFO(t *testing.T) {
	var order []string
	var finalRan, ctxDone, ctxWorld bool
	r := RunSeed(1, tbOpts, func(h *Harness) {
		c := h.T("c")
		ctx := c.Context()
		ctxWorld = dst.FromContext(ctx) == h.World()
		for i := range 3 {
			c.Cleanup(func() {
				h.World().Sleep(time.Millisecond) // the World, in a cleanup
				order = append(order, fmt.Sprint(i, finalRan))
				ctxDone = ctx.Err() != nil
			})
		}
		h.Final("f", func(*dst.World) error { finalRan = true; return nil })
	}, nil)
	if r.Err != nil || !slices.Equal(order, []string{"2 true", "1 true", "0 true"}) || !ctxDone || !ctxWorld {
		t.Fatalf("got %v, order %v (index, after the Finals), context canceled %v, carries the World %v; want 2,1,0 after the Finals",
			r.Err, order, ctxDone, ctxWorld)
	}
	r = RunSeed(1, tbOpts, func(h *Harness) { h.T("c").Cleanup(func() { h.T("c").Errorf("in a cleanup") }) }, nil)
	var ie *InvariantError
	if !errors.As(r.Err, &ie) || ie.Name != "c" {
		t.Fatalf("a cleanup's Errorf: %v", r.Err)
	}
	ran := false
	r = RunSeed(1, tbOpts, func(h *Harness) {
		c := h.T("c")
		c.Cleanup(func() { ran = true })              // runs second: must not
		c.Cleanup(func() { c.Errorf("first fails") }) // runs first
	}, nil)
	if !errors.As(r.Err, &ie) || ran {
		t.Fatalf("a failing cleanup: %v, the next cleanup ran %v; want it failed and the next not run", r.Err, ran)
	}
	r = RunSeed(1, tbOpts, func(h *Harness) {
		h.T("c").Cleanup(func() { ran = true })
		h.Final("f", func(*dst.World) error { return errors.New("no") })
	}, nil)
	if r.Err == nil || ran {
		t.Fatalf("a failed seed: %v, its cleanup ran %v; want it failed and the cleanup not run", r.Err, ran)
	}
}

// Verifies: [tb-tempdir-simulated]
// Fails if: TempDir's directory isn't on the calling process's simulated
// filesystem (it's on another host's, or on the real disk), isn't empty
// and new at each call, is named differently in a second run of the
// seed, doesn't survive a power loss, or TempDir from setup doesn't fail
// the seed; or ArtifactDir isn't one directory, the same at each call.
func TestTBTempDirSimulated(t *testing.T) {
	type got struct {
		dirs           []string
		onHost, onTest bool
		empty, durable bool
		artifacts      bool
	}
	run := func() (got, Result) {
		var g got
		// ExactTime: the first boot is done before the power goes at 10ms.
		r := RunSeed(1, Options{ExactTime: true, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 300 * time.Millisecond}, func(h *Harness) {
			c := h.T("c")
			boots := 0
			var db *Host
			db = h.Host("db", func(w *dst.World) {
				boots++
				if boots == 1 {
					a, b := c.TempDir(), c.TempDir()
					g.dirs = append(g.dirs, a, b)
					art := c.ArtifactDir()
					_, aerr := w.FS().Stat(art)
					g.artifacts = aerr == nil && c.ArtifactDir() == art && art != a && art != b
					_, err := w.FS().Stat(a)
					ents, err2 := w.FS().ReadDir(b)
					g.onHost, g.empty = err == nil, err2 == nil && len(ents) == 0
					return
				}
				_, err := w.FS().Stat(g.dirs[0])
				g.durable = err == nil
			})
			h.Go(func(w *dst.World) {
				w.Sleep(10 * time.Millisecond)
				_, err := w.FS().Stat(g.dirs[0])
				g.onTest = err == nil
				db.PowerOff() // power loss: unsynced names are lost
				w.Sleep(10 * time.Millisecond)
				db.PowerOn()
				w.Sleep(10 * time.Millisecond)
			})
		}, nil)
		return g, r
	}
	g1, r1 := run()
	g2, _ := run()
	_, realErr := os.Stat(g1.dirs[0])
	if r1.Err != nil || !g1.artifacts || !g1.onHost || g1.onTest || !g1.empty || !g1.durable || g1.dirs[0] == g1.dirs[1] || !slices.Equal(g1.dirs, g2.dirs) || realErr == nil {
		t.Fatalf("got %v, %+v (second run %v), on the real disk %v; want two new empty durable dirs on the host's disk alone, named alike in both runs",
			r1.Err, g1, g2.dirs, realErr == nil)
	}
	r := RunSeed(1, tbOpts, func(h *Harness) { h.T("c").TempDir() }, nil)
	var me *MisuseError
	if !errors.As(r.Err, &me) || !strings.Contains(me.Message, "TempDir in setup") {
		t.Fatalf("TempDir in setup: %v; want a MisuseError", r.Err)
	}
}

// Verifies: [tb-skip-fails]
// Fails if: Skip in a workload passes the seed, fails it as anything but
// a *MisuseError, lets the code after it run, or leaves Skipped false.
func TestTBSkipFails(t *testing.T) {
	var after, skipped bool
	r := RunSeed(1, tbOpts, func(h *Harness) {
		c := h.T("c")
		h.Go(func(*dst.World) {
			defer func() { skipped = c.Skipped() }()
			c.Skip("needs root")
			after = true
		})
	}, nil)
	var me *MisuseError
	if !errors.As(r.Err, &me) || !strings.Contains(me.Message, "needs root") || after || !skipped {
		t.Fatalf("got %v, after ran %v, Skipped %v; want a MisuseError, the goroutine ended, Skipped true", r.Err, after, skipped)
	}
}

// Verifies: [tb-foreign-misuse]
// Verifies: [tb-after-run]
// Fails if: a T used from a raw go statement doesn't fail the seed with a
// *MisuseError, or one used after its run doesn't panic naming it; or,
// the negative case, the same T used on the run's goroutines fails it.
func TestTBForeignAndAfter(t *testing.T) {
	var kept *T
	r := RunSeed(1, tbOpts, func(h *Harness) {
		c := h.T("c")
		kept = c
		h.Go(func(w *dst.World) {
			var done atomic.Bool
			go func() { c.Log("from a raw goroutine"); done.Store(true) }()
			for i := 0; !done.Load() && i < 1e6; i++ {
				w.Sleep(time.Microsecond)
			}
		})
	}, nil)
	var me *MisuseError
	if !errors.As(r.Err, &me) || !strings.Contains(me.Message, "didn't start") {
		t.Fatalf("a raw goroutine's Log: %v; want a MisuseError", r.Err)
	}
	if r := RunSeed(1, tbOpts, func(h *Harness) { h.Go(func(*dst.World) { h.T("c").Log("fine") }) }, nil); r.Err != nil {
		t.Fatalf("the run's own goroutine: %v", r.Err)
	}
	defer func() {
		if p := fmt.Sprint(recover()); !strings.Contains(p, `T("c").Log of seed 1 used after its run ended`) {
			t.Fatalf("after the run: %q; want a panic naming the T", p)
		}
	}()
	kept.Log("late")
}

// Verifies: [tb-headline]
// Fails if: a testify-style message's first line isn't its Error field
// (two different assertions then share a Signature), or a plain one's
// isn't its own first line.
func TestTBHeadline(t *testing.T) {
	testify := func(e string) string {
		return "\n\tError Trace:\t/a/b.go:60\n\tError:      \t" + e + "\n\tTest:       \tTestX\n"
	}
	sig := func(msg string) string {
		r := RunSeed(1, tbOpts, func(h *Harness) { h.T("c").Errorf("%s", msg) }, nil)
		if !strings.Contains(firstLine(r.Err), headline(msg)) {
			t.Fatalf("first line %q lacks the headline %q", firstLine(r.Err), headline(msg))
		}
		return Signature(r.Err)
	}
	if h := headline(testify("Not equal: 1 != 2")); h != "Not equal: 1 != 2" {
		t.Fatalf("testify headline %q", h)
	}
	multi := "\n\tError Trace:\t/a/b.go:60\n\tError:      \tNot equal: \n\t            \texpected: 300\n\t            \tactual  : 295\n\tTest:       \tTestX\n\tMessages:   \tmoney vanished\n"
	if h := headline(multi); h != "Not equal: expected: 300 actual  : 295; money vanished" {
		t.Fatalf("a multi-line testify message's headline %q", h)
	}
	if h := headline("plain\nmore"); h != "plain" {
		t.Fatalf("plain headline %q", h)
	}
	if a, b := sig(testify("Not equal")), sig(testify("Should be true")); a == b {
		t.Fatalf("two testify assertions share the signature %q", a)
	}
}

// missingMethods is the testing.TB methods the file's type typ doesn't
// declare itself (a promoted one would reach the nil TB it embeds).
func missingMethods(t *testing.T, file, typ string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	own := map[string]bool{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv == nil {
			continue
		}
		if st, ok := fd.Recv.List[0].Type.(*ast.StarExpr); ok {
			if id, ok := st.X.(*ast.Ident); ok && id.Name == typ {
				own[fd.Name.Name] = true
			}
		}
	}
	var missing []string
	tb := reflect.TypeOf((*testing.TB)(nil)).Elem()
	for i := range tb.NumMethod() {
		if m := tb.Method(i); m.PkgPath == "" && !own[m.Name] {
			missing = append(missing, m.Name)
		}
	}
	return missing
}

// partialTB is the negative case for [tb-complete]: it declares one
// method of testing.TB.
type partialTB struct{ testing.TB }

func (*partialTB) Log(...any) {}

// Verifies: [tb-complete]
// Fails if: a testing.TB method (one a new Go adds, say) isn't declared
// on T itself; or, the negative case, a type declaring one method isn't
// found missing the rest.
func TestTBComplete(t *testing.T) {
	if m := missingMethods(t, "tb.go", "T"); len(m) > 0 {
		t.Fatalf("T doesn't declare %v: such a call reaches the nil testing.TB it embeds and panics", m)
	}
	if m := missingMethods(t, "tb_internal_test.go", "partialTB"); len(m) == 0 || slices.Contains(m, "Log") || !slices.Contains(m, "Errorf") {
		t.Fatalf("the check missed partialTB's missing methods: %v", m)
	}
}

// Verifies: [tb-shared]
// Fails if: Harness.T with one name gives two Ts, or a failure through
// one T isn't seen by another's Failed.
func TestTBShared(t *testing.T) {
	var same, seen, before bool
	RunSeed(1, tbOpts, func(h *Harness) {
		same = h.T("a") == h.T("a")
		before = h.T("b").Failed()
		h.T("a").Errorf("x")
		seen = h.T("b").Failed()
	}, nil)
	if !same || before || !seen {
		t.Fatalf("same T %v, Failed before %v, after %v", same, before, seen)
	}
}

// Verifies: [tb-log-and-process]
// Fails if: a failing seed's TLog isn't the last 20 lines (Logf, Output,
// the failure last), a passing seed has one, Setenv reaches the test
// process's environment or not the host's, Chdir doesn't move the host
// process, or Name isn't "seed=N" (RunSeed) and the test's name with it
// in a sweep.
func TestTBMisc(t *testing.T) {
	var name, env, wd string
	var realEnv bool
	r := RunSeed(5, tbOpts, func(h *Harness) {
		c := h.T("c")
		name = c.Name()
		h.Host("db", func(w *dst.World) {
			c.Setenv("TB_MISC", "1")
			env, realEnv = w.Getenv("TB_MISC"), os.Getenv("TB_MISC") != ""
			if err := w.FS().MkdirAll("sub", 0o755); err != nil {
				c.Fatal(err)
			}
			c.Chdir("sub")
			wd, _ = dst.Getwd(w.FS())
			for i := range 25 {
				c.Logf("line %d", i)
			}
			fmt.Fprintf(c.Output(), "via Output\n")
			c.Errorf("done")
		})
	}, nil)
	if name != "seed=5" || env != "1" || realEnv || !strings.HasSuffix(wd, "sub") {
		t.Fatalf("Name %q, env %q (real %v), wd %q", name, env, realEnv, wd)
	}
	if len(r.TLog) != tbLogKeep || !strings.Contains(r.TLog[tbLogKeep-2], "via Output") || !strings.Contains(r.TLog[tbLogKeep-1], "FAIL c") || !strings.Contains(r.TLog[0], "line 7") {
		t.Fatalf("TLog %q", r.TLog)
	}
	if r := RunSeed(1, tbOpts, func(h *Harness) { h.T("c").Log("x") }, nil); r.Err != nil || r.TLog != nil {
		t.Fatalf("a passing seed: %v, TLog %q", r.Err, r.TLog)
	}
	rep := Sweep(t, Options{Seeds: 1, FirstSeed: 3, inProcess: true}, func(h *Harness) { h.Note("name", h.T("c").Name()) })
	if n := NotesOf[string](rep, "name"); len(n) != 1 || n[0] != t.Name()+"/seed=3" {
		t.Fatalf("Name in a sweep: %q", n)
	}
}

// Verifies: [outer-tb-flip] (beside other runs)
// Fails if: in this process with eight runs at once, a flip of the test's
// t during seed 2 alone is blamed on any other seed, or on none without
// the test being told which runs were in flight (with seed 2 among them)
// and to rerun with -dst.parallel=1.
func TestOuterTBFlipParallel(t *testing.T) {
	f := &fakeOuter{T: t, keep: true}
	var outer testing.TB = f
	o := Options{Seeds: 24, Parallel: 8, KeepGoing: true, inProcess: true, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}
	rep := Sweep(f, o, func(h *Harness) {
		h.Go(func(w *dst.World) {
			for range 20 {
				w.Sleep(time.Millisecond)
			}
			if h.Seed() == 2 {
				outer.Errorf("outer")
			}
		})
	})
	var blamed []uint64
	for _, r := range rep.Failed {
		if outerFlip(r.Err) {
			blamed = append(blamed, r.Seed)
		}
	}
	f.mu.Lock()
	kept := f.kept
	f.mu.Unlock()
	switch {
	case slices.Equal(blamed, []uint64{2}) && len(kept) == 0: // seed 2 happened to run alone
	case len(blamed) == 0 && len(kept) == 1 && strings.Contains(kept[0], "-dst.parallel=1") && slices.Contains(strings.Split(strings.SplitN(strings.SplitN(kept[0], "during one of the runs ", 2)[1], ", which", 2)[0], ", "), "2"):
	default:
		t.Fatalf("blamed seeds %v, told the test %q; want seed 2 alone blamed, or none and the runs in flight (2 among them) told", blamed, kept)
	}
}

// treeProbe is TestOuterTBTree's child: the probe it runs.
const treeProbe = "DSTTEST_TB_TREE_PROBE"

// fakeCtrl is a mock controller (gomock's shape): it holds the t it was
// made with and fails it when an expected call is missing.
type fakeCtrl struct{ t testing.TB }

func (c *fakeCtrl) missing(what string) { c.t.Errorf("missing call(s) to %s", what) }

// Verifies: [outer-tb-flip] (a t other than the sweep's)
// Fails if: simulated code failing a t other than the one the sweep was
// given (the parent of the subtest that called it, with Errorf or Fail; a
// mock controller made with the parent) passes the seed in a worker
// process (both failing seeds must be reported) or in this process (the
// first); or, the negative case, a probe touching no t reports a seed.
// In this process, a seed blamed for a flip only above its t (the parent;
// a parallel sibling subtest failing during seed 2's run) isn't told that
// another subtest or a race report may be the cause, or one blamed for a
// flip of its own t is.
// The probes fail their test, so each runs in a child process.
func TestOuterTBTree(t *testing.T) {
	if probe := os.Getenv(treeProbe); probe != "" {
		runTreeProbe(t, probe)
		return
	}
	if testing.Short() {
		t.Skip("spawns test processes")
	}
	needWorkers(t)
	for _, c := range []struct {
		probe     string
		inProcess bool
		want      []uint64
		maybe     bool // in-process: the message says another subtest or a race may be the cause
	}{
		{"errorf", false, []uint64{2, 5}, false},
		{"fail", false, []uint64{2, 5}, false},
		{"mock", false, []uint64{2, 5}, false},
		{"errorf", true, []uint64{2}, true},
		{"own", true, []uint64{2}, false},
		{"sibling", true, []uint64{2}, true},
		{"none", false, nil, false},
	} {
		args := []string{"-test.run=^TestOuterTBTree$"}
		if c.inProcess {
			args = append(args, "-dst.inprocess")
		}
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), treeProbe+"="+c.probe)
		out, _ := cmd.CombinedOutput()
		var got []uint64
		for _, l := range strings.Split(string(out), "\n") {
			var seed uint64
			if i := strings.Index(l, "seed "); i >= 0 && strings.Contains(l, "test's own *testing.T") {
				if _, err := fmt.Sscanf(l[i:], "seed %d failed", &seed); err == nil {
					got = append(got, seed)
				}
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s (in-process %v): seeds blamed %v, want %v:\n%s", c.probe, c.inProcess, got, c.want, lastLines(string(out), 30))
		}
		if maybe := strings.Contains(string(out), "another subtest or a race report may be the cause"); maybe != c.maybe {
			t.Errorf("%s (in-process %v): the message says another subtest or a race may be the cause: %v, want %v:\n%s", c.probe, c.inProcess, maybe, c.maybe, lastLines(string(out), 30))
		}
	}
}

// runTreeProbe is the child's test: a sweep in a subtest, whose
// simulated code fails the parent t (or a controller holding it) on seeds
// 2 and 5.
func runTreeProbe(t *testing.T, probe string) {
	ctrl := &fakeCtrl{t: t}
	if probe == "sibling" { // a parallel sibling fails during seed 2's run
		var once sync.Once
		start := make(chan struct{})
		var failed atomic.Bool
		t.Run("group", func(g *testing.T) {
			g.Run("sibling", func(s *testing.T) {
				s.Parallel()
				<-start
				s.Errorf("the sibling fails")
				failed.Store(true)
			})
			g.Run("x", func(st *testing.T) {
				st.Parallel()
				o := tbOpts
				o.Parallel = 1
				Run(st, o, func(h *Harness) {
					h.Go(func(*dst.World) {
						if h.Seed() != 2 {
							return
						}
						once.Do(func() { close(start) })
						for i := 0; i < 1000 && !failed.Load(); i++ { // a real wait, holding the baton
							time.Sleep(time.Millisecond)
						}
					})
				})
			})
		})
		return
	}
	t.Run("x", func(st *testing.T) {
		o := tbOpts
		o.Parallel = 1
		Run(st, o, func(h *Harness) {
			h.Go(func(*dst.World) {
				if !tbBad(h.Seed()) {
					return
				}
				switch probe {
				case "errorf":
					t.Errorf("parent fails, seed %d", h.Seed())
				case "own":
					st.Errorf("own t fails, seed %d", h.Seed())
				case "fail":
					t.Fail()
				case "mock":
					ctrl.missing("Store")
				}
			})
		})
	})
}

func lastLines(s string, n int) string {
	l := strings.Split(s, "\n")
	return strings.Join(l[max(0, len(l)-n):], "\n")
}

type tbFinObj struct{ b [64]byte }

// Verifies: [tb-foreign-misuse]
// Fails if: FailNow, Fatalf or SkipNow from Go's finalizer goroutine
// during a run doesn't fail the seed with a *MisuseError, or ends that
// goroutine: the finalizer's code after each call doesn't run, or a
// finalizer set afterwards never runs.
func TestTBFailNowFromFinalizer(t *testing.T) {
	var fired, past atomic.Int32
	r := RunSeed(1, tbOpts, func(h *Harness) {
		c := h.T("c")
		h.Go(func(w *dst.World) {
			func() {
				o := &tbFinObj{}
				runtime.SetFinalizer(o, func(*tbFinObj) {
					fired.Add(1)
					c.FailNow()
					past.Add(1)
					c.Fatalf("from a finalizer")
					past.Add(1)
					c.SkipNow()
					past.Add(1)
				})
			}()
			for i := 0; i < 1000 && fired.Load() == 0; i++ {
				runtime.GC()
				w.Sleep(time.Millisecond)
			}
		})
	}, nil)
	for i := 0; i < 1000 && fired.Load() == 1 && past.Load() < 3; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if fired.Load() != 1 {
		t.Fatal("the finalizer never ran during the run")
	}
	var me *MisuseError
	if !errors.As(r.Err, &me) || !strings.Contains(me.Message, "didn't start") {
		t.Fatalf("FailNow from a finalizer: %v; want a MisuseError", r.Err)
	}
	if past.Load() != 3 {
		t.Fatalf("the finalizer went on past %d of FailNow, Fatalf and SkipNow, want 3: they ended Go's finalizer goroutine", past.Load())
	}
	done := make(chan struct{})
	func() {
		o := &tbFinObj{}
		runtime.SetFinalizer(o, func(*tbFinObj) { close(done) })
	}()
	for i := 0; ; i++ {
		runtime.GC()
		select {
		case <-done:
			return
		case <-time.After(10 * time.Millisecond):
		}
		if i == 500 {
			t.Fatal("a finalizer set after the run never ran: the finalizer goroutine was ended")
		}
	}
}

// Verifies: [tb-after-run]
// Fails if: seed 1's T, used from a finalizer that runs while its worker
// runs seed 2, ends the worker (a panic on the finalizer goroutine): seed
// 2 or 3 then fails ("ended the process") or is called nondeterministic;
// or the finalizer never ran (the test proves nothing), or didn't go on
// past the call.
func TestTBAfterRunForeignDropped(t *testing.T) {
	needWorkers(t)
	const env = "DSTTEST_TB_AFTER_DIR"
	dir := os.Getenv(env) // the test process's, in its workers too
	if dir == "" {
		dir = t.TempDir()
		t.Setenv(env, dir)
	}
	mark := func(name string) { os.WriteFile(dir+"/"+name, nil, 0o644) }
	o := tbOpts
	o.Seeds, o.Parallel, o.DeterminismChecks = 3, 1, 3
	rep := Sweep(t, o, func(h *Harness) {
		if h.Seed() == 1 { // a finalizer keeps the T past the run
			c := h.T("c")
			obj := &tbFinObj{}
			runtime.SetFinalizer(obj, func(*tbFinObj) {
				mark("fired")
				c.Errorf("seed 1's T, after its run")
				mark("survived")
			})
			h.Final("keep", func(*dst.World) error { runtime.KeepAlive(obj); return nil })
			return
		}
		h.Host("a", func(w *dst.World) { // long enough, in real time, for the finalizer to run
			for range 50 {
				runtime.GC()
				w.Sleep(time.Millisecond)
			}
		})
	})
	for _, f := range rep.Failed {
		if f.Seed != 1 {
			t.Errorf("seed %d failed: %v", f.Seed, f.Err)
		}
	}
	for _, d := range rep.Nondeterministic {
		if d.Seed != 1 {
			t.Errorf("seed %d called nondeterministic: %v", d.Seed, d)
		}
	}
	for _, name := range []string{"fired", "survived"} {
		if _, err := os.Stat(dir + "/" + name); err != nil {
			t.Errorf("the finalizer: no %q mark: %v", name, err)
		}
	}
}

// Verifies: [outer-tb-flip] (the runs in flight)
// Fails if: a run that ran alone isn't reported alone, one that overlapped
// another (in flight when it started, or started during it) is, or its
// runs beside it are wrong; or the record keeps runs that have ended
// (it grew with every run a process made).
func TestFlightsForgetEndedRuns(t *testing.T) {
	var f flights
	for i := range 1000 {
		fl := f.start(fmt.Sprint(i))
		if alone, during := f.end(fl); !alone || !slices.Equal(during, []string{fmt.Sprint(i)}) {
			t.Fatalf("run %d alone: alone %v, during %v", i, alone, during)
		}
	}
	a := f.start("a")
	b := f.start("b") // b starts during a
	if alone, during := f.end(a); alone || !slices.Equal(during, []string{"a", "b"}) {
		t.Fatalf("a: alone %v, during %v; want b beside it", alone, during)
	}
	c := f.start("c") // during b, after a ended
	if alone, during := f.end(b); alone || !slices.Equal(during, []string{"b", "a", "c"}) {
		t.Fatalf("b: alone %v, during %v; want a (before) and c (since)", alone, during)
	}
	if alone, during := f.end(c); alone || !slices.Equal(during, []string{"c", "b"}) {
		t.Fatalf("c: alone %v, during %v; want b", alone, during)
	}
	if len(f.now) != 0 {
		t.Fatalf("%d runs still recorded after every run ended", len(f.now))
	}
}
