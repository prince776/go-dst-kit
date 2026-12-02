package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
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
	h.Host("a", func(w *dst.World) {
		for {
			w.Sleep(10 * time.Millisecond) // the step
			n++
		}
	})
	h.Always("count under 30", func() error { // the check
		if n >= 30 {
			return fmt.Errorf("count is %d", n)
		}
		return nil
	})
}

// TestFixtureLedger and TestFixtureCounter run the fixtures only for
// dst replay's own run of them (DST_FIXTURE=1): they fail by design.
func TestFixtureLedger(t *testing.T)  { fixture(t, ledger) }
func TestFixtureCounter(t *testing.T) { fixture(t, counter) }

func fixture(t *testing.T, setup func(h *dsttest.Harness)) {
	if os.Getenv("DST_FIXTURE") == "" {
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
	dir := t.TempDir()
	prev := flag.Lookup("dst.bundle").Value.String()
	flag.Set("dst.bundle", dir)
	t.Cleanup(func() { flag.Set("dst.bundle", prev) })
	// The seeds run in workers, which run the fixture's test (name) up to
	// its Run: let them (see dsttest.Runner).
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
// names a.main as the goroutine that took the failing step. Fails if
// any of those is ranked or named otherwise.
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
	if len(x.Workers) == 0 || x.Workers[0].Name != "a.main" || x.Workers[0].Why != "took the failing step" {
		t.Fatalf("counter: goroutines %+v, want a.main, which took the failing step", x.Workers)
	}
	var out bytes.Buffer
	if code := run([]string{"explain", "-json", cdir}, &out, &out); code != 0 || !strings.Contains(out.String(), `"check": "count under 30"`) {
		t.Fatalf("explain -json: exit %d\n%s", code, out.String())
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
	if code := run([]string{"diff", a, b}, &out, &out); code != 0 {
		t.Fatalf("diff: exit %d\n%s", code, out.String())
	}
	want := fmt.Sprintf("first divergence at event %d (step %d in A, %d in B)", k, ba.Events[k].Step, ba.Events[k].Step)
	if !strings.Contains(out.String(), want) {
		t.Fatalf("diff says:\n%s\nwant %q", out.String(), want)
	}
	out.Reset()
	run([]string{"diff", a, a}, &out, &out)
	if !strings.Contains(out.String(), "the bundles are the same run") {
		t.Fatalf("a bundle against itself:\n%s", out.String())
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
	want := `dlv test example.com/p --build-flags='-tags=dstbugs' -- -test.run '^TestX$' '-dst.path=17/"m"#2:99' -dst.breakat=1234`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
