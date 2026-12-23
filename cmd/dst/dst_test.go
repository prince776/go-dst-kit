package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/sim"
)

// ---- fixtures: small systems with planted bugs ----

var fixtureOpts = dsttest.Options{Seeds: 3, Faults: fault.Enable("host.pause").Set("host.pause", fault.OffShare(0)),
	FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}

// ledger moves money between accounts; the plant indexes past the end
// once the count reaches 30.
func ledger(h *dsttest.Harness) {
	accounts := make([]int, 3)
	h.Host("bank", func(w *dst.World) {
		for i := 0; ; i++ {
			w.Sleep(10 * time.Millisecond)
			from := i % 3
			to := from + 1
			if i < 30 {
				to %= 3
			}
			accounts[from]--
			accounts[to]++ // PLANT: to is 3 at i == 30, past the end
			dst.Logf(w, "moved %d to %d", from, to)
		}
	})
}

// counter breaks an Always.
func counter(h *dsttest.Harness) {
	n := 0
	pause := 10 * time.Millisecond
	if os.Getenv("DST_DRIFT") != "" { // a "code edit", for the drift test
		pause = 11 * time.Millisecond
	}
	h.Host("a", func(w *dst.World) {
		for {
			w.Sleep(pause) // the step
			n++
			h.Mark("ticked")
		}
	})
	h.Watch("n", func() any { return n })
	h.Always("count under 30", func() error { // the check
		if n >= 30 {
			return fmt.Errorf("count is %d", n)
		}
		return nil
	})
}

// planted is counter with its bug planted from the environment, as the
// tutorial's chapter 6 plants its own from KV_PLANT: without
// FIXTURE_PLANT the run is another one, and passes.
func planted(h *dsttest.Harness) {
	limit := 1 << 30
	if os.Getenv("FIXTURE_PLANT") != "" {
		limit = 30
	}
	_, _ = os.LookupEnv("FIXTURE_ABSENT") // read, and not set when the seed failed
	n := 0
	h.Host("a", func(w *dst.World) {
		for {
			w.Sleep(10 * time.Millisecond)
			n++
		}
	})
	h.Always("count under the limit", func() error {
		if n >= limit {
			return fmt.Errorf("count is %d", n)
		}
		return nil
	})
}

// lines is a server that reads a request line through bufio on a conn whose
// first write has no newline: the goroutine that serves it wakes, reads the
// bytes, finds no line and waits again inside bufio.(*Reader).ReadString, so
// a step of it never returns to the program's frame (the step ends inside
// the standard library's call). The Always fails once a line was read.
func lines(h *dsttest.Harness) {
	got := 0
	h.Host("srv", func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "srv:7000")
		if err != nil {
			return
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			w.Go(func() {
				defer c.Close()
				if _, err := bufio.NewReader(c).ReadString('\n'); err == nil { // the server waits here
					got++
				}
			})
		}
	})
	h.Host("cli", func(w *dst.World) {
		for {
			c, err := w.Net().Dial("tcp", "srv:7000")
			if err != nil {
				w.Sleep(time.Millisecond)
				continue
			}
			fmt.Fprint(c, "PUT k") // no newline: the server's read waits again
			w.Sleep(5 * time.Millisecond)
			fmt.Fprint(c, "v\n")
			w.Sleep(5 * time.Millisecond)
			c.Close()
		}
	})
	h.Always("no line read", func() error {
		if got > 0 {
			return fmt.Errorf("read a line")
		}
		return nil
	})
}

// stuck leaves a workload goroutine waiting for good.
func stuck(h *dsttest.Harness) {
	h.Host("a", func(w *dst.World) { w.Sleep(time.Hour) })
	h.Go(func(w *dst.World) {
		var wg dst.WaitGroup
		wg.Add(1)
		wg.Wait() // STUCK: nothing calls Done
	})
}

// TestFixtureLedger and TestFixtureCounter run the fixtures only for
// dst replay's own run of them (DST_FIXTURE=1): they fail by design.
func TestFixtureLedger(t *testing.T)  { fixture(t, ledger) }
func TestFixtureCounter(t *testing.T) { fixture(t, counter) }
func TestFixtureLines(t *testing.T)   { fixture(t, lines) }
func TestFixtureStuck(t *testing.T)   { fixture(t, stuck) }
func TestFixturePlanted(t *testing.T) { fixture(t, planted) }

// TestFixtureParentSub is a test whose own Run (one that passes) comes
// before a subtest's Run (the ledger, which fails): a replay of the
// subtest alone (-run '^TestFixtureParentSub$/^sub$') still plays the
// parent's Run.
func TestFixtureParentSub(t *testing.T) {
	if !fixtureOn() {
		t.Skip("a fixture for the subtest replay (DST_FIXTURE=1)")
	}
	dsttest.Run(t, fixtureOpts, func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) {
			for {
				w.Sleep(10 * time.Millisecond)
			}
		})
	})
	t.Run("sub", func(t *testing.T) { dsttest.Run(t, fixtureOpts, ledger) })
}

func TestFixturePoison(t *testing.T) {
	if !fixtureOn() {
		t.Skip("a fixture for dst why (DST_FIXTURE=1)")
	}
	dsttest.Run(t, poisonOpts, poison)
}

// poisonFault is the poison fixture's per-call fault, on a device of its
// own (a user-written one).
var poisonFault = fault.PerCall("fixture.poison", fault.Chance(0.0003, 0.0003), fault.OffShare(0))

var poisonOpts = dsttest.Options{Seeds: 30, Faults: fault.Enable("host.pause").Set("host.pause", fault.OffShare(0)).With(poisonFault),
	FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}

type poisonDev struct{ env sim.Env }

// poison: host a asks its device every millisecond whether the poison
// fault happens; once it has, a final check fails.
func poison(h *dsttest.Harness) {
	poisoned := false
	h.Host("a", func(w *dst.World) {
		d := dst.Device[*poisonDev](w, "poisoner")
		for {
			if d.env.Happens(poisonFault) {
				poisoned = true // PLANT
			}
			w.Sleep(time.Millisecond)
		}
	}, dsttest.Device("poisoner", func(env sim.Env) *poisonDev { return &poisonDev{env: env} }))
	h.Host("b", spinHost)
	h.Final("never poisoned", func(*dst.World) error {
		if poisoned {
			return fmt.Errorf("poisoned")
		}
		return nil
	})
}

func spinHost(w *dst.World) {
	for {
		w.Sleep(3 * time.Millisecond)
	}
}

// fixtureOn says whether the fixtures run in this process: when a test
// asks for it (DST_FIXTURE=1), and in the environment capture's replay,
// which starts with the environment this test process started with
// (not what a test set since) and is given a seed (-dst.seed).
func fixtureOn() bool {
	if os.Getenv("DST_FIXTURE") != "" {
		return true
	}
	f := flag.Lookup("dst.seed")
	return os.Getenv("DST_TEST_USERENV") != "" && f != nil && f.Value.String() != "0"
}

func fixture(t *testing.T, setup func(h *dsttest.Harness)) {
	if !fixtureOn() {
		t.Skip("a fixture for dst replay (DST_FIXTURE=1)")
	}
	dsttest.Run(t, fixtureOpts, setup)
}

// namedTB is a testing.TB with the fixture's test name, that keeps its
// errors.
type namedTB struct {
	testing.TB
	name string
	errs []string
}

func (n *namedTB) Name() string { return n.name }
func (n *namedTB) Errorf(format string, args ...any) {
	n.errs = append(n.errs, fmt.Sprintf(format, args...))
}
func (n *namedTB) Error(args ...any)   { n.errs = append(n.errs, fmt.Sprint(args...)) }
func (n *namedTB) Logf(string, ...any) {}
func (n *namedTB) Helper()             {}

// bundleFor sweeps setup as the test named name and returns its first
// failing seed's bundle.
func bundleFor(t *testing.T, name string, setup func(h *dsttest.Harness)) string {
	t.Helper()
	return bundleForOpts(t, name, fixtureOpts, setup)
}

// bundleForOpts is bundleFor with the fixture's own options.
func bundleForOpts(t *testing.T, name string, fixtureOpts dsttest.Options, setup func(h *dsttest.Harness)) string {
	t.Helper()
	dir := t.TempDir()
	prev := flag.Lookup("dst.bundle").Value.String()
	flag.Set("dst.bundle", dir)
	t.Cleanup(func() { flag.Set("dst.bundle", prev) })
	// The seeds run in workers, which run the fixture's test (name) up to
	// its Run: let them (see dsttest's "Worker processes").
	t.Setenv("DST_FIXTURE", "1")
	tb := &namedTB{TB: t, name: name}
	dsttest.Run(tb, fixtureOpts, setup)
	if len(tb.errs) == 0 {
		t.Fatalf("%s didn't fail", name)
	}
	m := regexp.MustCompile(`\nbundle: (\S+) \(dst explain`).FindStringSubmatch(tb.errs[0])
	if m == nil {
		t.Fatalf("no bundle line:\n%s", tb.errs[0])
	}
	return m[1]
}

// lineOf is the file:line of the first line of this file holding mark.
func lineOf(t *testing.T, mark string) string {
	_, file, _, _ := runtime.Caller(0)
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		if strings.Contains(sc.Text(), mark) && !strings.Contains(sc.Text(), "lineOf(") {
			return fmt.Sprintf("%s:%d", file, n)
		}
	}
	t.Fatalf("no line holds %q", mark)
	return ""
}

// Verifies: [explain-points-home]
// On a planted bug that panics (ledger's index past the end), explain
// says it is a panic and ranks the planted line first among the places
// to look. On a broken Always (counter), it names the check, ranks first
// the code the failing step ran (where its goroutine resumed: the loop's
// Sleep, just before the increment) and the check's own line second, and
// names a.main, on host a, as the goroutine that took the failing step;
// it lists at most 5 places, each by file:line. A failing goroutine that
// logged nothing is named with its host (from the task, "host/name#id"),
// as is the failure's event (trace's failure line);
// and only involved goroutines' waits are listed. Fails if any of those
// is ranked or named otherwise.
func TestExplainPointsHome(t *testing.T) {
	b, err := bundle.Read(bundleFor(t, "TestFixtureLedger", ledger))
	if err != nil {
		t.Fatal(err)
	}
	x := explain(b, time.Second, 5)
	if x.Kind != "panic" || len(x.Sources) == 0 || x.Sources[0].At != lineOf(t, "// PLANT") {
		t.Fatalf("ledger: kind %s, sources %+v; want the planted line %s first", x.Kind, x.Sources, lineOf(t, "// PLANT"))
	}
	if len(x.Workers) == 0 || x.Workers[0].Name != "bank.main" {
		t.Fatalf("ledger: goroutines %+v, want bank.main first", x.Workers)
	}
	cdir := bundleFor(t, "TestFixtureCounter", counter)
	b, err = bundle.Read(cdir)
	if err != nil {
		t.Fatal(err)
	}
	x = explain(b, time.Second, 5)
	if x.Kind != "always" || x.Check != "count under 30" || len(x.Sources) < 2 || x.Sources[0].At != lineOf(t, "// the step") || x.Sources[1].At != lineOf(t, "// the check") {
		t.Fatalf("counter: kind %s check %q sources %+v; want the step's line %s, then the check's %s", x.Kind, x.Check, x.Sources, lineOf(t, "// the step"), lineOf(t, "// the check"))
	}
	if len(x.Workers) == 0 || x.Workers[0].Name != "a.main" || x.Workers[0].Where != "a" || x.Workers[0].Why != "took the failing step" {
		t.Fatalf("counter: goroutines %+v, want a.main on a, which took the failing step", x.Workers)
	}
	if fe := b.Events[failureIndex(b.Events)]; fe.Host != "a" || fe.Goroutine != "a.main" {
		t.Errorf("counter: the failure's event is on %q, goroutine %q; want a, a.main (dst trace's failure line)", fe.Host, fe.Goroutine)
	}
	for _, xs := range []Explanation{explain(b, time.Second, 5), x} {
		if len(xs.Sources) > maxSources {
			t.Errorf("%d places to look first, want at most %d", len(xs.Sources), maxSources)
		}
		for _, s := range xs.Sources {
			if !regexp.MustCompile(`\.go:\d+$`).MatchString(s.At) {
				t.Errorf("a place to look first isn't file:line first: %+v", s)
			}
		}
	}
	// The failing goroutine logged nothing: its host is the task's. The
	// step it took resumed in a function no stack holds: its file:line is
	// the bundle's (resumed_at). Of the goroutines waiting, only the
	// involved ones' waits are listed, up to maxSources places.
	stacks := "== the failing goroutine (Go stack) ==\ngoroutine 9 [running]:\n\n== every goroutine (Go stacks) =="
	for i := range 7 {
		stacks += fmt.Sprintf("\ngoroutine %d [select]:\nexample.com/store.(*Store).wait%d(0x1)\n\t/src/store/store.go:%d +0x10\nexample.com/store.(*Store).Serve.func1()\n\t/src/store/store.go:30 +0x10\n", 20+i, i, 40+i)
	}
	stacks += "\ngoroutine 40 [select]:\nexample.com/other.wait()\n\t/src/other/other.go:7 +0x10\nexample.com/other.Loop()\n\t/src/other/other.go:3 +0x10\n"
	syn := &bundle.Bundle{Stacks: stacks, Manifest: bundle.Manifest{Failure: bundle.Failure{Kind: "always", Task: "store/store.(*Store).Serve.func1#33", Step: 9,
		Resumed: "example.com/store.(*Store).handle:60", ResumedAt: "/src/store/handle.go:60"}},
		Events: []bundle.Event{{Step: 3, Host: "store", Goroutine: "store.main", Kind: "sched", Msg: "spawn store/store.(*Store).Serve.func1#33"}, {Step: 9, Kind: "check", Msg: "failed"}}}
	sx := explain(syn, time.Second, 5)
	if len(sx.Workers) == 0 || sx.Workers[0].Name != "store.(*Store).Serve.func1" || sx.Workers[0].Where != "store" {
		t.Errorf("a failing goroutine that logged nothing: %+v, want store.(*Store).Serve.func1 on store", sx.Workers)
	}
	if len(sx.Sources) != maxSources || sx.Sources[0].At != "/src/store/handle.go:60" || sx.MoreSources != 3 {
		t.Errorf("places to look first %+v (%d more), want the resumed site's /src/store/handle.go:60, then the involved goroutine's waits, %d in all, and 3 more", sx.Sources, sx.MoreSources, maxSources)
	}
	for _, src := range sx.Sources {
		if strings.Contains(src.At, "other") {
			t.Errorf("an uninvolved goroutine's wait is listed: %+v", src)
		}
	}
}

// Verifies: [explain-names-stuck]
// A workload goroutine stuck in a WaitGroup that nothing finishes (stuck):
// explain says the run is stuck, lists workload1 on test first among the
// goroutines involved as stuck in the wait, ranks the Wait's line among
// the places to look first, and the bundle's summary lists workload1
// under test. Fails if the stuck goroutine is missing from any of them,
// or isn't first.
func TestExplainNamesStuck(t *testing.T) {
	b, err := bundle.Read(bundleFor(t, "TestFixtureStuck", stuck))
	if err != nil {
		t.Fatal(err)
	}
	x := explain(b, time.Second, 5)
	if x.Kind != "stuck" || len(x.Workers) == 0 || x.Workers[0].Name != "workload1" || x.Workers[0].Where != "test" ||
		!strings.HasPrefix(x.Workers[0].Why, "stuck: ") {
		t.Fatalf("kind %s, goroutines %+v; want workload1 on test first, stuck", x.Kind, x.Workers)
	}
	if !slices.ContainsFunc(x.Sources, func(s Source) bool { return s.At == lineOf(t, "// STUCK") }) {
		t.Errorf("places to look first %+v; want the Wait's line %s", x.Sources, lineOf(t, "// STUCK"))
	}
	if !regexp.MustCompile(`\ntest \(the test's own host: the workload\):\n(  .*\n)*  workload1: `).MatchString(b.Stacks) {
		t.Errorf("the bundle's summary doesn't list workload1 under test:\n%s", section(b.Stacks, "== goroutines by host"))
	}
}

// Verifies: [diff-first-divergence]
// Two bundles that are the same but for event k (its message changed in
// a copy): diff names event k, at its step, as the first divergence;
// a bundle and itself are "the same run". Fails if diff names another
// event, or calls different runs the same.
func TestDiffFirstDivergence(t *testing.T) {
	a := bundleFor(t, "TestFixtureCounter", counter)
	b := filepath.Join(t.TempDir(), "b")
	ba, err := bundle.Read(a)
	if err != nil {
		t.Fatal(err)
	}
	k := len(ba.Events) / 2
	bb := *ba
	bb.Events = append([]bundle.Event(nil), ba.Events...)
	bb.Events[k].Msg += " (changed)"
	if err := bundle.Write(b, &bb, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"diff", a, b}, &out, &out); code != 1 {
		t.Fatalf("diff of different runs: exit %d, want 1\n%s", code, out.String())
	}
	want := fmt.Sprintf("first divergence at event %d (step %d in A, %d in B)", k, ba.Events[k].Step, ba.Events[k].Step)
	if !strings.Contains(out.String(), want) {
		t.Fatalf("diff says:\n%s\nwant %q", out.String(), want)
	}
	out.Reset()
	if code := run([]string{"diff", a, a}, &out, &out); code != 0 || !strings.Contains(out.String(), "the bundles are the same run") {
		t.Fatalf("a bundle against itself: exit %d\n%s", code, out.String())
	}
}

// Verifies: [diff-shows-the-step]
// Two bundles of the same run but for one step's handoff site (a copy
// with step k changed, its fingerprint too, every event the same): diff
// names step k+1 (1-based) and both runs' code there, and the steps
// before it. With the step logs removed, it says the bundles hold none
// rather than that the events are the same. Fails if diff calls the
// runs the same, names another step, or doesn't say which side ran what.
func TestDiffShowsTheStep(t *testing.T) {
	a := bundleFor(t, "TestFixtureCounter", counter)
	ba, err := bundle.Read(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(ba.Steps) < 10 || uint64(len(ba.Steps)) != ba.Manifest.Steps {
		t.Fatalf("the bundle holds %d steps, its run took %d: every step should be in it", len(ba.Steps), ba.Manifest.Steps)
	}
	k := len(ba.Steps) / 2
	bb := *ba
	bb.Steps = append([]bundle.Step(nil), ba.Steps...)
	bb.Steps[k].Handoff = "example.com/elsewhere.f:1"
	bb.Manifest.Fingerprint = "0000000000000001"
	b := filepath.Join(t.TempDir(), "b")
	if err := bundle.Write(b, &bb, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"diff", a, b}, &out, &out); code != 1 {
		t.Fatalf("diff of differently scheduled runs: exit %d, want 1\n%s", code, out.String())
	}
	for _, want := range []string{fmt.Sprintf("first difference at step %d, in the code that ran", k+1), "run B at", "to example.com/elsewhere.f:1", "the steps before it", "the runs differ in their steps"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("diff says:\n%s\nwant %q", out.String(), want)
		}
	}
	if strings.Contains(out.String(), "the bundles are the same run") {
		t.Errorf("diff calls differently scheduled runs the same:\n%s", out.String())
	}
	// Without step logs (an older bundle): it says so.
	c := filepath.Join(t.TempDir(), "c")
	bc := bb
	bc.Steps = nil
	if err := bundle.Write(c, &bc, nil); err != nil {
		t.Fatal(err)
	}
	ac := filepath.Join(t.TempDir(), "a")
	bac := *ba
	bac.Steps = nil
	if err := bundle.Write(ac, &bac, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"diff", ac, c}, &out, &out); code != 1 || !strings.Contains(out.String(), "holds no step log") {
		t.Errorf("bundles without step logs, fingerprints apart: exit %d\n%s", code, out.String())
	}
}

// Verifies: [dst-exit-codes]
// Fails if: dst alone doesn't exit 2 with the usage; dst help, dst -h,
// dst help diff or diff -h don't exit 0 with the usage (diff's naming its
// -around flag); an unknown command or flag, or a missing bundle, doesn't
// exit 2 naming the command's usage; diff of a bundle it can't read
// doesn't exit 2; or timeline doesn't write the page and print its URL.
func TestDstExitCodes(t *testing.T) {
	code := func(args ...string) (int, string) {
		var out bytes.Buffer
		return run(args, &out, &out), out.String()
	}
	for _, c := range []struct {
		args []string
		want int
		says string
	}{
		{nil, 2, "usage:"},
		{[]string{"help"}, 0, "dst timeline BUNDLE"},
		{[]string{"-h"}, 0, "dst diff A B [-around N]"},
		{[]string{"help", "diff"}, 0, "-around"},
		{[]string{"diff", "-h"}, 0, "events shown before and after"},
		{[]string{"nosuch"}, 2, `unknown command "nosuch"`},
		{[]string{"trace", "-nosuch", "x"}, 2, "usage: dst trace"},
		{[]string{"explain"}, 2, "usage: dst explain"},
		{[]string{"diff", "/nonexistent/a", "/nonexistent/b"}, 2, "dst diff:"},
		{[]string{"open", "x"}, 2, `unknown command "open"`},
	} {
		if got, out := code(c.args...); got != c.want || !strings.Contains(out, c.says) {
			t.Errorf("dst %q: exit %d, want %d, saying %q:\n%s", c.args, got, c.want, c.says, out)
		}
	}
	a := bundleFor(t, "TestFixtureCounter", counter)
	os.Remove(filepath.Join(a, "index.html"))
	got, out := code("timeline", a)
	if _, err := os.Stat(filepath.Join(a, "index.html")); got != 0 || err != nil || !strings.Contains(out, "file://") {
		t.Errorf("dst timeline: exit %d, page %v:\n%s", got, err, out)
	}
}

// Verifies: [dst-replay-checks]
// dst replay runs a bundle's replay command (the fixture's test, as go
// test runs it) and finds the bundle's fingerprint in its output; with
// the bundle's fingerprint changed, it reports that the replay didn't
// reproduce it. Fails if a true replay is reported different, or a
// changed fingerprint passes. (Slow: it builds the fixture's test; not
// with -short.)
func TestReplayChecks(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	var out bytes.Buffer
	if code := run([]string{"replay", dir}, &out, &out); code != 0 || !strings.Contains(out.String(), "replayed: fingerprint") {
		t.Fatalf("replay: exit %d\n%s", code, tail(out.String()))
	}
	b, _ := bundle.Read(dir)
	b.Manifest.Fingerprint = "0000000000000000"
	if err := bundle.Write(dir, b, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"replay", dir}, &out, &out); code == 0 || !strings.Contains(out.String(), "didn't replay the same run") {
		t.Fatalf("replay with a changed fingerprint: exit %d\n%s", code, tail(out.String()))
	}
}

func tail(s string) string {
	if len(s) > 3000 {
		return "..." + s[len(s)-3000:]
	}
	return s
}

// The debug command line names the test, the path and the step.
func TestDebugCommand(t *testing.T) {
	m := bundle.Manifest{Package: "example.com/p", Tags: "dstbugs", Replay: `go test -tags dstbugs -run '^TestX$' -v example.com/p -dst.path=17/"m"#2:99 -dst.v`}
	got := debugCommand(m, 1234)
	want := `dlv test example.com/p --build-flags='-tags=dstbugs -gcflags=all=-N' -- -test.run '^TestX$' '-dst.path=17/"m"#2:99' -dst.breakat=1234`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	// A swap's goroutine with a single quote: the replay line writes it '\''.
	m.Replay = `go test -run '^TestX$' -v example.com/p -dst.path='2/@653="a/it'\''s w#3"' -dst.v`
	got = debugCommand(m, 7)
	want = `dlv test example.com/p --build-flags='-tags=dstbugs -gcflags=all=-N' -- -test.run '^TestX$' '-dst.path=2/@653="a/it'\''s w#3"' -dst.breakat=7`
	if got != want {
		t.Fatalf("a quote in the path: got  %s\nwant %s", got, want)
	}
}

// Verifies: [dst-reads-released-bundles]
// Fails if: a bundle an earlier release wrote (the fixture directories of
// internal/compat/testdata) is refused by this dst, or explain, trace or
// timeline exits other than 0, or explain doesn't name the failure the
// bundle holds (its expect.json: kind, check, goroutine).
func TestReleasedBundlesOpen(t *testing.T) {
	dirs, _ := filepath.Glob(filepath.Join("..", "..", "internal", "compat", "testdata", "v*"))
	if len(dirs) == 0 {
		t.Fatal("no release fixtures under internal/compat/testdata")
	}
	for _, d := range dirs {
		var x struct {
			Check, Kind, Goroutine, Format string
			Steps                          uint64
			Fingerprint                    string
		}
		data, err := os.ReadFile(filepath.Join(d, "expect.json"))
		if err == nil {
			err = json.Unmarshal(data, &x)
		}
		if err != nil || x.Check == "" || x.Goroutine == "" {
			t.Fatalf("%s: expect.json: %v (%+v)", d, err, x)
		}
		src := filepath.Join(d, "bundle")
		// timeline writes its page into the bundle: work on a copy.
		dir := filepath.Join(t.TempDir(), "bundle")
		if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
			t.Fatal(err)
		}
		if b, err := bundle.Read(src); err != nil || b.Manifest.Fingerprint != x.Fingerprint || b.Manifest.Steps != x.Steps || b.Manifest.Format != x.Format {
			t.Errorf("%s: bundle read as %+v, %v; want format %s, fingerprint %s, %d steps", d, b, err, x.Format, x.Fingerprint, x.Steps)
		}
		code := func(args ...string) (int, string) {
			var out bytes.Buffer
			return run(args, &out, &out), out.String()
		}
		got, out := code("explain", dir)
		if got != 0 || !strings.Contains(out, x.Check) || !strings.Contains(out, x.Goroutine) {
			t.Errorf("%s: dst explain exit %d:\n%s", d, got, out)
		}
		got, out = code("explain", "-json", dir)
		if got != 0 || !strings.Contains(out, `"kind": "`+x.Kind+`"`) && !strings.Contains(out, `"kind":"`+x.Kind+`"`) {
			t.Errorf("%s: dst explain -json exit %d:\n%s", d, got, out)
		}
		if got, out = code("trace", dir); got != 0 || !strings.Contains(out, x.Check) {
			t.Errorf("%s: dst trace exit %d:\n%s", d, got, out)
		}
		if got, out = code("timeline", dir); got != 0 || !strings.Contains(out, "file://") {
			t.Errorf("%s: dst timeline exit %d:\n%s", d, got, out)
		}
	}
}

// explainJSON runs dst explain with -json and decodes it.
func explainJSON(t *testing.T, args ...string) (Explanation, string, int) {
	t.Helper()
	var out, errw bytes.Buffer
	code := run(append([]string{"explain"}, append(args, "-json", "-dir", ".")...), &out, &errw)
	var x Explanation
	if code == 0 {
		if err := json.Unmarshal(out.Bytes(), &x); err != nil {
			t.Fatalf("explain -json: %v\n%s", err, tail(out.String()))
		}
	}
	return x, errw.String(), code
}

// Verifies: [explain-moment-is-the-step]
// Fails if: dst explain DIR MOMENT, on a real bundle, doesn't replay to the
// step the moment names (its Step, and the goroutine it says takes it,
// are the step list's); doesn't list the live goroutines with their
// waits and wakers (each of a's goroutines, with a waker that names a step
// at or before this one); prints a different cluster for the same moment
// twice; doesn't reuse the cached test binary on the second call; or
// changes explain's output with no moment (the failing goroutine is
// still named, and gets its waker from the step list).
func TestExplainMoment(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	fail := b.Manifest.Failure.Step
	for _, m := range []string{"fail -3", "t=100ms", "7", "fail"} {
		if m == "fail" { // the offline form
			x, _, code := explainJSON(t, dir)
			if code != 0 || x.Moment != "" || x.Step != fail {
				t.Fatalf("explain with no moment: exit %d, moment %q step %d", code, x.Moment, x.Step)
			}
			var waker bool
			for _, g := range x.Workers {
				waker = waker || g.Waker != nil
			}
			if !waker {
				t.Errorf("the failure's goroutines have no waker from the step list: %+v", x.Workers)
			}
			continue
		}
		want := map[string]uint64{"fail -3": fail - 3, "t=100ms": 0, "7": 7}[m]
		if want == 0 {
			for i, s := range b.Steps {
				if time.Duration(s.Time) >= 100*time.Millisecond {
					want = uint64(i + 1)
					break
				}
			}
		}
		x, msg, code := explainJSON(t, dir, m)
		if code != 0 {
			t.Fatalf("explain %q: exit %d\n%s", m, code, msg)
		}
		if x.Step != want || x.Next != b.Steps[want-1].Goroutine {
			t.Errorf("%q: step %d taken by %s, want step %d taken by %s", m, x.Step, x.Next, want, b.Steps[want-1].Goroutine)
		}
		found := false
		for _, g := range x.Workers {
			if strings.HasPrefix(g.Task, "a/a.main#") {
				found = true
				if g.Waker == nil || g.Waker.Step > want || g.Waits == "" && g.State != "next" {
					t.Errorf("%q: a.main's waits and waker: %+v", m, g)
				}
			}
		}
		if !found {
			t.Errorf("%q: no a/a.main goroutine in %+v", m, x.Workers)
		}
		x2, msg2, _ := explainJSON(t, dir, m)
		if !reflect.DeepEqual(x, x2) {
			t.Errorf("%q: two calls differ", m)
		}
		if strings.Contains(msg2, "built the test binary") {
			t.Errorf("%q: the second call rebuilt the test binary", m)
		}
	}
	// An unresolvable moment is an error with candidates, and no replay.
	if _, msg, code := explainJSON(t, dir, "fault 3"); code == 0 || !strings.Contains(msg, "no fault event 3") {
		t.Errorf("fault 3 in a run with no faults: exit %d: %s", code, msg)
	}
}

// Verifies: [explain-moment-detects-drift]
// Fails if: dst explain DIR MOMENT, with the program's code changed since
// the bundle was written (the fixture's pause, changed by DST_DRIFT), gives
// a cluster instead of saying so and naming the first step that differs;
// that step isn't the first step past 5ms (the edit moves the first
// wake-up, at about 10ms, to 11ms); or a moment before the first
// difference is refused.
func TestExplainMomentDetectsDrift(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	b, _ := bundle.Read(dir)
	t.Setenv("DST_DRIFT", "1")
	_, msg, code := explainJSON(t, dir, "fail -3")
	first := 0
	for i, s := range b.Steps {
		if time.Duration(s.Time) >= 5*time.Millisecond { // the first wake-up, 10ms less the host clock's offset
			first = i + 1
			break
		}
	}
	if code == 0 || !strings.Contains(msg, "no longer plays the bundle's run") || !strings.Contains(msg, fmt.Sprintf("first difference at step %d,", first)) {
		t.Errorf("a drifted run: exit %d, want a drift error naming step %d:\n%s", code, first, msg)
	}
	if x, msg, code := explainJSON(t, dir, fmt.Sprint(first-1)); code != 0 || x.Step != uint64(first-1) {
		t.Errorf("a moment before the first difference (step %d) is refused: exit %d\n%s", first-1, code, msg)
	}
}

// Verifies: [trace-takes-moments]
// Fails if: trace -at MOMENT doesn't center on the step the moment names
// (its events with -around N before and after, the first of them at or
// after that step), or -from and -to with moments don't keep exactly the
// events from the first step to the last, or a duration there stops
// working.
func TestTraceTakesMoments(t *testing.T) {
	dir := bundleFor(t, "TestFixtureLedger", ledger)
	b, _ := bundle.Read(dir)
	var logs []bundle.Event
	for _, e := range b.Events {
		if e.Kind == "user" {
			logs = append(logs, e)
		}
	}
	if len(logs) < 6 {
		t.Fatalf("only %d log lines", len(logs))
	}
	trace := func(args ...string) []bundle.Event {
		var out bytes.Buffer
		if code := run(append([]string{"trace", dir, "-json"}, args...), &out, &out); code != 0 {
			t.Fatalf("trace %v: exit %d\n%s", args, code, out.String())
		}
		var evs []bundle.Event
		for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			var e bundle.Event
			if err := json.Unmarshal([]byte(l), &e); err != nil {
				t.Fatal(err)
			}
			evs = append(evs, e)
		}
		return evs
	}
	evs := trace("-at", `log "moved 1 to 2"`, "-around", "2")
	i := slices.IndexFunc(evs, func(e bundle.Event) bool { return strings.Contains(e.Msg, "moved 1 to 2") })
	if i < 0 || len(evs) > 5 || evs[i].Step != logs[1].Step {
		t.Errorf("trace -at: %d events, the line at %d", len(evs), i)
	}
	from, to := logs[1].Step, logs[4].Step
	evs = trace("-from", fmt.Sprint(from), "-to", fmt.Sprint(to))
	want := 0
	for _, e := range b.Events {
		if e.Step >= from && e.Step <= to {
			want++
		}
	}
	if len(evs) != want || want == 0 || evs[0].Step < from || evs[len(evs)-1].Step > to {
		t.Errorf("-from/-to moments kept %d events, want %d", len(evs), want)
	}
	evs = trace("-from", time.Duration(logs[1].Time).String(), "-to", time.Duration(logs[4].Time).String())
	if len(evs) == 0 || time.Duration(evs[0].Time) < time.Duration(logs[1].Time) {
		t.Errorf("-from/-to durations: %d events", len(evs))
	}
}

// Verifies: [explain-says-just-after]
// Fails if: explain with an event moment (a log line, a marker, a watch's
// change) doesn't show the state at the start of the step after the
// event's (its Step is the event's plus one, MomentAfter is set, the text
// says "just after" and names the event), or with a step moment doesn't
// say "just before" and the goroutine that runs; a marker or a watch's
// moment doesn't land on its own event (the second tick's, the second
// change of n); or the watch's value in the listing isn't the value at
// that moment (n is 1 after its first change, 2 after its second).
func TestExplainSaysJustAfter(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	b, _ := bundle.Read(dir)
	var ticks, changes []bundle.Event
	kinds := map[string]int{}
	for _, e := range b.Events {
		kinds[e.Kind]++
		switch {
		case e.Kind == "mark" && e.Attrs["name"] == "ticked":
			ticks = append(ticks, e)
		case e.Kind == "watch" && e.Attrs["name"] == "n":
			changes = append(changes, e)
		}
	}
	if len(ticks) < 3 || len(changes) < 3 || ticks[1].Attrs["count"] != "2" || changes[1].Attrs["new"] != "2" {
		t.Fatalf("the bundle's mark and watch events: %d ticks, %d changes: %+v %+v", len(ticks), len(changes), ticks[:1], changes[:1])
	}
	for _, c := range []struct {
		m    string
		ev   bundle.Event
		want string
	}{
		{`mark "ticked" #2`, ticks[1], ""},
		{`watch n #2`, changes[1], "2"},
		{`watch n`, changes[0], "1"},
	} {
		x, msg, code := explainJSON(t, dir, c.m)
		if code != 0 {
			t.Fatalf("explain %q: exit %d\n%s", c.m, code, msg)
		}
		if x.Step != c.ev.Step+1 || !x.MomentAfter || x.MomentEvent != c.ev.Step {
			t.Errorf("%q: step %d after=%v event step %d, want just after the event in step %d", c.m, x.Step, x.MomentAfter, x.MomentEvent, c.ev.Step)
		}
		if c.want != "" && x.Watches["n"] != c.want {
			t.Errorf("%q: n = %q at the moment, want %q", c.m, x.Watches["n"], c.want)
		}
		var out bytes.Buffer
		writeCluster(&out, x)
		if !strings.Contains(out.String(), "just after ") {
			t.Errorf("%q: the text doesn't say just after:\n%s", c.m, out.String())
		}
	}
	x, _, _ := explainJSON(t, dir, "fail -3")
	var out bytes.Buffer
	writeCluster(&out, x)
	if x.MomentAfter || !strings.Contains(out.String(), "just before "+x.Next+" runs") {
		t.Errorf("a step moment: after=%v:\n%s", x.MomentAfter, out.String())
	}
	// trace: -kind mark and -kind watch list the events.
	for kind, n := range map[string]int{"mark": kinds["mark"], "watch": kinds["watch"]} {
		var o bytes.Buffer
		if code := run([]string{"trace", dir, "-json", "-kind", kind}, &o, &o); code != 0 || strings.Count(o.String(), "\n") != n {
			t.Errorf("trace -kind %s: exit %d, %d lines, want %d", kind, code, strings.Count(o.String(), "\n"), n)
		}
	}
}

// Verifies: [explain-groups-and-shortens]
// Fails if: goroutines of one host in the same state with the same wait
// and stack aren't printed once (as "host/a#2, b#3, c#4 [waiting] wait"),
// with each one's own waker under the group; one with another wait or
// stack is folded in; a stack site shows more than the package's last
// element, the function, and the file's base name and line (-json keeps
// the full path in stack_full); the next goroutine isn't "runs this
// step"; or a waker doesn't say what woke it (a timer's, a callback's
// owner, a Cond's object).
func TestExplainGroupsAndShortens(t *testing.T) {
	full := []string{"example.com/mod/ch2.(*Client).try (/home/u/mod/ch2/kv.go:130)", "example.com/mod/ch2.(*Client).Put (/home/u/mod/ch2/kv.go:120)"}
	g := func(task, state, waits, on string, stack []string, w bundle.AtWake) Goroutine {
		return Goroutine{Task: task, Where: "test", State: state, Waits: waits, On: on, Stack: shortSites(stack), StackFull: stack, Waker: &w}
	}
	x := Explanation{Test: "T", Path: "1", Time: "1s", Moment: "fault 1", MomentIs: "fault event 1 (link.reset kv>test) fired in step 4", MomentAfter: true, Step: 5, Next: "test/main#0", Workers: []Goroutine{
		g("test/main#0", "next", "", "", nil, bundle.AtWake{How: "timer", Step: 4, ArmedAt: 2}),
		g("test/w1#2", "waiting", "dial kv:7000", "dst.Cond#7", full, bundle.AtWake{How: "timer", Step: 3, ArmedAt: 1}),
		g("test/w2#3", "waiting", "dial kv:7000", "dst.Cond#9", full, bundle.AtWake{How: "callback", Step: 2, Owner: "net", Via: "dst.Cond#9"}),
		g("test/w3#4", "waiting", "dial kv:7000", "dst.Cond#8", full, bundle.AtWake{How: "timer", Step: 3, ArmedAt: 2}),
		g("test/w5#6", "waiting", "dial kv:7000", "dst.Cond#2", full[:1], bundle.AtWake{How: "spawn", Step: 1}),
		g("test/w4#5", "waiting", "read from kv:7000", "dst.Cond#1", full, bundle.AtWake{How: "task", Step: 1, By: "test/w1#2"}),
	}}
	var out bytes.Buffer
	writeCluster(&out, x)
	text := out.String()
	for _, want := range []string{
		"just after fault event 1 (link.reset kv>test) fired in step 4",
		"test/main#0 runs this step\n", // no bracketed state word before it
		"test/w1#2, w2#3, w3#4 [waiting] dial kv:7000\n",
		"w2#3 (waits on dst.Cond#9): last woken from its wait on dst.Cond#9 by a callback of net",
		"w1#2 (waits on dst.Cond#7): last woken by the timer of its own Sleep (in its code, or in a device call it made, such as a disk's Sync), armed at step 1",
		"ch2.(*Client).try (kv.go:130)",
		"test/w4#5 [waiting] read from kv:7000 on dst.Cond#1",
		"test/w5#6 [waiting] dial kv:7000 on dst.Cond#2", // the same wait, another stack: not in the group
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Count(text, "ch2.(*Client).try") != 3 || strings.Contains(text, "/home/u") || strings.Contains(text, "example.com") {
		t.Errorf("stacks: want the group's once and each other's once, as short sites:\n%s", text)
	}
	if got := x.Workers[1].StackFull; got[0] != full[0] {
		t.Errorf("stack_full lost the full path: %v", got)
	}
}

// Verifies: [explain-events-say-their-kind-once]
// Fails if a recent event under a goroutine repeats its kind in its text
// ("net network: ...", "mark mark: ..."), or drops the start of a message
// of another kind that begins with the same word.
func TestExplainEventsSayTheirKindOnce(t *testing.T) {
	for _, c := range []struct {
		e    bundle.Event
		want string
	}{
		{bundle.Event{Step: 4, Kind: "net", Msg: "network: link cut"}, " net    link cut"},
		{bundle.Event{Step: 4, Kind: "mark", Msg: "mark: probe #2"}, " mark   probe #2"},
		{bundle.Event{Step: 4, Kind: "watch", Msg: "watch: n: 1 -> 2"}, " watch  n: 1 -> 2"},
		{bundle.Event{Step: 4, Kind: "user", Msg: "network: said by the program"}, " user   network: said by the program"},
		{bundle.Event{Step: 4, Kind: "fault", Msg: "inject: link.cut"}, " fault  inject: link.cut"},
	} {
		// explain's recent events and trace's lines print each kind once.
		for name, got := range map[string]string{"explain": recentLine(c.e), "trace": line(c.e)} {
			if !strings.HasSuffix(got, c.want) {
				t.Errorf("%s: %s event %q is shown as %q, want it to end with %q", name, c.e.Kind, c.e.Msg, got, c.want)
			}
		}
	}
}

// Verifies: [bundle-names-env]
// Fails if a failing seed's bundle, whose run read a variable that was set
// (FIXTURE_PLANT: the planted bug) and one that was not (FIXTURE_ABSENT),
// doesn't name each with whether it was set; names a variable the kit or Go
// reads itself (DST_FIXTURE, GOMAXPROCS); holds the value of any of them
// anywhere in its files; or leaves the variable out of the replay line.
func TestBundleNamesEnv(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	const secret = fixtureSecret
	t.Setenv("FIXTURE_PLANT", secret)
	t.Setenv("GOMAXPROCS", "2")
	dir := bundleFor(t, "TestFixturePlanted", planted)
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []bundle.EnvVar{{Name: "FIXTURE_ABSENT", Set: false}, {Name: "FIXTURE_PLANT", Set: true}}
	if !reflect.DeepEqual(b.Manifest.Env, want) {
		t.Errorf("the bundle's environment = %+v, want %+v", b.Manifest.Env, want)
	}
	if got := bundle.EnvPrefix(b.Manifest.Env); got != "FIXTURE_PLANT=\"${FIXTURE_PLANT?}\" " {
		t.Errorf("the replay prefix = %q, want the set variable alone, with … for its value", got)
	}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, ".dst-at") {
			if data, _ := os.ReadFile(p); bytes.Contains(data, []byte(secret)) {
				t.Errorf("%s holds the variable's value", p)
			}
		}
		return nil
	})
	var out, errw bytes.Buffer
	if code := run([]string{"explain", dir}, &out, &errw); code != 0 || !strings.Contains(out.String(), "replay: FIXTURE_PLANT=\"${FIXTURE_PLANT?}\" go test ") {
		t.Errorf("explain's replay line: exit %d\n%s%s", code, out.String(), errw.String())
	}
}

// Verifies: [env-checked-before-replay]
// Fails if dst explain or dst debug DIR MOMENT, on a bundle whose run read
// FIXTURE_PLANT (set then), replays when it is unset now instead of
// stopping with the plain message that names it; if a variable that was
// unset then and is set now passes; if the same command with the variable
// set doesn't replay; or if a bundle that records no environment (counter's)
// is refused for anything in the environment.
func TestEnvCheckedBeforeReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	t.Setenv("FIXTURE_PLANT", fixtureSecret)
	dir := bundleFor(t, "TestFixturePlanted", planted)
	abs, _ := filepath.Abs(dir)

	os.Unsetenv("FIXTURE_PLANT")
	_, msg, code := explainJSON(t, dir, "7")
	wantMsg := "dst explain: the run read FIXTURE_PLANT, which was set when the seed failed and is unset now: set it as it was, e.g. FIXTURE_PLANT=... dst explain " + abs + " 7"
	if code == 0 || strings.TrimSpace(msg) != wantMsg {
		t.Errorf("explain without the variable: exit %d\n%s\nwant\n%s", code, msg, wantMsg)
	}
	var out, errw bytes.Buffer
	if code := run([]string{"debug", dir, "7", "-dir", "."}, &out, &errw); code == 0 || !strings.Contains(errw.String(), "the run read FIXTURE_PLANT, which was set when the seed failed and is unset now") {
		t.Errorf("debug without the variable: exit %d\n%s", code, errw.String())
	}

	t.Setenv("FIXTURE_PLANT", fixtureSecret)
	t.Setenv("FIXTURE_ABSENT", "now set")
	if _, msg, code := explainJSON(t, dir, "7"); code == 0 || !strings.Contains(msg, "FIXTURE_ABSENT, which was unset when the seed failed and is set now") {
		t.Errorf("explain with a variable set that wasn't: exit %d\n%s", code, msg)
	}
	os.Unsetenv("FIXTURE_ABSENT")
	if x, msg, code := explainJSON(t, dir, "7"); code != 0 || x.Step != 7 {
		t.Errorf("explain with the environment as it was: exit %d step %d\n%s", code, x.Step, msg)
	}
}

// selfenv is planted with the variables set by the test itself: one
// before the Run (the fixture function's t.Setenv, FIXTURE_SELF2) and one
// inside it (the setup's os.Setenv, FIXTURE_SELF). Its bug needs them.
func selfenv(h *dsttest.Harness) {
	os.Setenv("FIXTURE_SELF", "1")
	limit := 1 << 30
	if os.Getenv("FIXTURE_SELF") != "" && os.Getenv("FIXTURE_SELF2") != "" {
		limit = 30
	}
	_, _ = os.LookupEnv("FIXTURE_ABSENT")
	n := 0
	h.Host("a", func(w *dst.World) {
		for {
			w.Sleep(10 * time.Millisecond)
			n++
		}
	})
	h.Always("count under the limit", func() error {
		if n >= limit {
			return fmt.Errorf("count is %d", n)
		}
		return nil
	})
}

func TestFixtureSelfEnv(t *testing.T) {
	t.Setenv("FIXTURE_SELF2", "1")
	fixture(t, selfenv)
}

// Verifies: [env-set-by-test-not-asked]
// Fails if a bundle whose run read a variable the test set before the
// Run (t.Setenv), one it set inside it (os.Setenv) and one the user's
// environment decides (unset) doesn't mark the first two set_by_test and
// not the third; names either in the replay line's NAME=…; or dst explain
// at a step, or dst why, refuses for them when they are unset now (the
// test sets them again in the replay).
func TestEnvSetByTest(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	t.Setenv("FIXTURE_SELF2", "1")
	dir := bundleFor(t, "TestFixtureSelfEnv", selfenv)
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []bundle.EnvVar{{Name: "FIXTURE_ABSENT"}, {Name: "FIXTURE_SELF", Set: true, SetByTest: true}, {Name: "FIXTURE_SELF2", Set: true, SetByTest: true}}
	if !reflect.DeepEqual(b.Manifest.Env, want) {
		t.Fatalf("the bundle's environment = %+v, want %+v", b.Manifest.Env, want)
	}
	if got := bundle.EnvPrefix(b.Manifest.Env); got != "" {
		t.Errorf("the replay prefix = %q, want none: the test sets both itself", got)
	}
	os.Unsetenv("FIXTURE_SELF2") // the user's shell has neither
	if x, msg, code := explainJSON(t, dir, "7"); code != 0 || x.Step != 7 {
		t.Errorf("explain at a step, the variables the test sets being unset now: exit %d step %d\n%s", code, x.Step, msg)
	}
	var out, errw bytes.Buffer
	if code := run([]string{"why", dir, "-json", "-dir", "."}, &out, &errw); code != 0 {
		t.Errorf("why, the variables the test sets being unset now: exit %d\n%s", code, errw.String())
	}
}

// Verifies: [replay-fails-as-bundle]
// Fails if dst explain at the failing step, dst why or dst debug there
// replays a bundle whose run read FIXTURE_PLANT when the variable is set
// to another value (here empty, which plays the run that passes) and
// prints the bundle's failure as if the replay had it, instead of
// refusing with the sentence that says the replay doesn't fail as the
// bundle's run did and names FIXTURE_PLANT as names only; refuses when
// the variable is as it was; or, at a moment before the failure, leaves
// out the line that says the replay can't confirm env values.
func TestReplayFailsAsBundle(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	dir := bundleFor(t, "TestFixturePlanted", planted)
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	fail := strconv.FormatUint(b.Manifest.Failure.Step, 10)
	const refusal = "the replay doesn't fail as the bundle's run did (it passes, the bundle's run: always \"count under the limit\"): an env var's value or the code differs (the bundle records names only: FIXTURE_ABSENT, FIXTURE_PLANT)"

	if x, msg, code := explainJSON(t, dir, fail); code != 0 || x.EnvNote != "" {
		t.Errorf("explain at the failing step, the environment as it was: exit %d note %q\n%s", code, x.EnvNote, msg)
	}
	if x, msg, code := explainJSON(t, dir, "7"); code != 0 || !strings.Contains(x.EnvNote, "can't confirm env values (the bundle records names only)") {
		t.Errorf("explain before the failure: exit %d note %q\n%s", code, x.EnvNote, msg)
	}

	t.Setenv("FIXTURE_PLANT", "") // set, as then, with another value
	if _, msg, code := explainJSON(t, dir, fail); code == 0 || !strings.Contains(msg, refusal) {
		t.Errorf("explain at the failing step with another value: exit %d\n%s\nwant it to contain\n%s", code, msg, refusal)
	}
	var out, errw bytes.Buffer
	if code := run([]string{"why", dir, "-dir", "."}, &out, &errw); code == 0 || !strings.Contains(errw.String(), refusal) {
		t.Errorf("why with another value: exit %d\n%s", code, errw.String())
	}
	errw.Reset()
	if code := run([]string{"debug", dir, "fail", "-dir", "."}, &out, &errw); code == 0 || !strings.Contains(errw.String(), refusal) {
		t.Errorf("debug at fail with another value: exit %d\n%s", code, errw.String())
	}
}

// fixtureSecret is the value FIXTURE_PLANT has in the environment these
// tests start with (TestMain).
const fixtureSecret = "s3cr3t-value-xyz"

// TestMain starts the tests in a process whose environment has
// FIXTURE_PLANT, as a user's shell would: a variable a test sets with
// t.Setenv is the test's own (the bundle marks it set_by_test), and the
// tests that play the user's variable need it set before the process
// starts. The first process runs the second with it and exits with its
// status.
func TestMain(m *testing.M) {
	if os.Getenv("DST_TEST_USERENV") == "" {
		cmd := exec.Command(os.Args[0], os.Args[1:]...)
		cmd.Env = append(os.Environ(), "DST_TEST_USERENV=1", "FIXTURE_PLANT="+fixtureSecret)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		err := cmd.Run()
		var ee *exec.ExitError
		switch {
		case errors.As(err, &ee):
			os.Exit(ee.ExitCode())
		case err != nil:
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Verifies: [replay-fails-as-bundle]
// Fails if dst explain at the failing step, or at a step before it, of a
// bundle of a subtest's Run (here the ledger's panic) is judged by the
// outcome of its parent's Run, which the subtest's replay plays first (it
// passes): it refuses the replay as one that doesn't fail as the
// bundle's run did, or can't read the state at the step.
func TestSubtestReplayJudgesItsOwnRun(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	// The bundle of a real run of the fixture (a worker reruns the test up
	// to the call, so the subtest's call must come from the test itself).
	tmp := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFixtureParentSub$", "-dst.bundle="+tmp)
	cmd.Env = append(os.Environ(), "DST_FIXTURE=1")
	_ = cmd.Run() // it fails by design
	found, _ := filepath.Glob(filepath.Join(tmp, "*", "TestFixtureParentSub_sub", "1"))
	if len(found) != 1 {
		t.Fatalf("the fixture left no bundle for its subtest: %v", found)
	}
	dir := found[0]
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	fail := strconv.FormatUint(b.Manifest.Failure.Step, 10)
	if x, msg, code := explainJSON(t, dir, fail); code != 0 || x.Step != b.Manifest.Failure.Step {
		t.Errorf("explain at the failing step: exit %d\n%s", code, msg)
	}
	if x, msg, code := explainJSON(t, dir, "7"); code != 0 || x.Step != 7 {
		t.Errorf("explain before the failure: exit %d\n%s", code, msg)
	}
}
