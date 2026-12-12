package dsttest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/bundle/htmlpage"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// counting is a system that breaks its invariant at about 400ms in every
// seed, with faults on so the timeline has entries.
func counting(h *Harness) {
	n := 0
	h.Host("a", func(w *dst.World) {
		for {
			w.Sleep(10 * time.Millisecond)
			n++
			dst.Logf(w, "count %d", n)
		}
	})
	h.Host("b", spin)
	h.Always("count under 40", func() error {
		if n >= 40 {
			return fmt.Errorf("count is %d", n)
		}
		return nil
	})
}

var countingOpts = Options{Seeds: 4, Faults: fault.Enable("host.pause", "link.cut").Set("host.pause", fault.OffShare(0)).Set("link.cut", fault.OffShare(0)),
	FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}

// fakeTB is a testing.TB that keeps Errorf and Fatalf instead of failing.
type fakeTB struct {
	testing.TB
	errs []string
}

func (f *fakeTB) Errorf(format string, args ...any) {
	f.errs = append(f.errs, fmt.Sprintf(format, args...))
}
func (f *fakeTB) Error(args ...any)   { f.errs = append(f.errs, fmt.Sprint(args...)) }
func (f *fakeTB) Logf(string, ...any) {}
func (f *fakeTB) Helper()             {}

func withBundleDir(t *testing.T) string {
	dir := t.TempDir()
	prev := *flagBundle
	*flagBundle = dir
	t.Cleanup(func() { *flagBundle = prev })
	return dir
}

// bundleOf runs counting's sweep through Run and returns the bundle
// directory its failure printed.
func bundleOf(t *testing.T) (string, string) {
	t.Helper()
	withBundleDir(t)
	tb := &fakeTB{TB: t}
	Run(tb, countingOpts, counting)
	if len(tb.errs) == 0 {
		t.Fatal("the sweep didn't fail")
	}
	m := regexp.MustCompile(`\nbundle: (\S+) \(dst explain`).FindStringSubmatch(tb.errs[0])
	if m == nil {
		t.Fatalf("no bundle line under the failure:\n%s", tb.errs[0])
	}
	return m[1], tb.errs[0]
}

// Verifies: [bundle-replays]
// A failing sweep's first failing seed gets a bundle, named under its
// replay line; the bundle's path, replayed, has the manifest's
// fingerprint, which is the sweep's ("trace:" line). A Result whose
// fingerprint the rerun doesn't reproduce gets no bundle, and says why.
// Fails if no bundle is written, its fingerprint isn't the sweep's or
// its path's, or an unreproduced run gets a bundle.
func TestBundleReplays(t *testing.T) {
	dir, msg := bundleOf(t)
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "trace: "+b.Manifest.Fingerprint+"\n") {
		t.Fatalf("the manifest's fingerprint %s isn't the sweep's:\n%s", b.Manifest.Fingerprint, msg)
	}
	p, err := ParsePath(b.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	if r := RunPath(p, countingOpts, counting, nil); fmt.Sprintf("%016x", r.Fingerprint) != b.Manifest.Fingerprint || r.Err == nil {
		t.Fatalf("replaying %s: fingerprint %016x, err %v; the manifest's %s", b.Manifest.Path, r.Fingerprint, r.Err, b.Manifest.Fingerprint)
	}
	if !strings.Contains(b.Manifest.Replay, p.flag()) {
		t.Fatalf("the replay command %q doesn't name the path %s", b.Manifest.Replay, p.flag())
	}
	r := RunPath(p, countingOpts, counting, nil)
	r.Fingerprint++
	if dir, err := writeBundle("TestX", countingOpts, counting, r); err == nil || dir != "" {
		t.Fatalf("a run the rerun doesn't reproduce got a bundle: %q, %v", dir, err)
	}
}

// Verifies: [bundle-zero-cost]
// A passing sweep makes no recorder (nothing is recorded while seeds
// pass); a failing sweep makes exactly one, for its first failing seed.
// Fails if a passing sweep records, or a failing one records more than
// once.
func TestBundleZeroCost(t *testing.T) {
	withBundleDir(t)
	before := recorders.Load()
	tb := &fakeTB{TB: t}
	// In this process, where the count of recorders is (in workers, each
	// worker counts its own).
	pass := countingOpts
	pass.FaultPhase, pass.Seeds, pass.inProcess = 200*time.Millisecond, 8, true
	Run(tb, pass, counting)
	if len(tb.errs) > 0 || recorders.Load() != before {
		t.Fatalf("a passing sweep: %d errors, %d recorders", len(tb.errs), recorders.Load()-before)
	}
	fail := countingOpts
	fail.inProcess = true
	Run(tb, fail, counting)
	if len(tb.errs) == 0 || recorders.Load() != before+1 {
		t.Fatalf("a failing sweep: %d errors, %d recorders (want 1)", len(tb.errs), recorders.Load()-before)
	}
}

// Verifies: [bundle-complete]
// The bundle of an Always failure: the manifest names the check, its
// kind ("always") and the failing step; events.jsonl holds the failure
// event last, the user's log lines with their host, and an event for
// every fault event of the timeline; stacks.txt names every process;
// the timeline is the run's. Fails if any of those is missing.
func TestBundleComplete(t *testing.T) {
	dir, _ := bundleOf(t)
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := b.Manifest
	if m.Failure.Kind != "always" || m.Failure.Check != "count under 40" || m.Failure.Step == 0 || !strings.Contains(m.Failure.Message, "count is 40") {
		t.Fatalf("failure %+v", m.Failure)
	}
	last := b.Events[len(b.Events)-1]
	if last.Kind != "check" || last.Step != m.Failure.Step {
		t.Fatalf("the last event %+v isn't the failure at step %d", last, m.Failure.Step)
	}
	user := 0
	for _, e := range b.Events {
		if e.Kind == "user" && strings.HasPrefix(e.Msg, "count ") {
			user++
			if e.Host != "a" || e.Process != "a" || e.Step == 0 {
				t.Fatalf("a user event without its host, process or step: %+v", e)
			}
		}
	}
	if user < 39 {
		t.Fatalf("%d user events, want the 39 counts before the failure", user)
	}
	if len(b.Timeline) == 0 {
		t.Fatal("an empty timeline with host.pause and link.cut on every 2s run")
	}
	for _, e := range b.Timeline {
		if e.N == 0 {
			continue
		}
		want := fmt.Sprintf("inject: fault event %d at ", e.N)
		found := false
		for _, ev := range b.Events {
			if ev.Kind == "fault" && strings.HasPrefix(ev.Msg, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("timeline entry %+v has no fault event", e)
		}
	}
	for _, p := range []string{"\na (", "\nb ("} {
		if !strings.Contains(b.Stacks, p) {
			t.Fatalf("stacks.txt doesn't name %q:\n%s", p, b.Stacks)
		}
	}
}

// Verifies: [bundle-complete] (the failure's kind)
// Verifies: [lockdep-joins-seed-failure] (the kinds a LockOrderError
// takes: its own, and a joined seed failure's -- the joiner is last, so
// the other failure decides)
// Fails if failureOf names the wrong kind for an error as a Result carries
// it: the runner's checks, and the scheduler's errors after ownErrors (an
// escape or a strict stall is dsttest's own type there, not sched's).
func TestFailureKinds(t *testing.T) {
	for _, c := range []struct {
		err  error
		kind string
	}{
		{&InvariantError{Name: "a", Err: errors.New("x")}, "always"},
		{fmt.Errorf("wrapped: %w", &FinalError{Name: "f", Err: errors.New("x")}), "final"},
		{&StuckError{Stuck: []string{"t"}}, "stuck"},
		{&StuckError{}, "unfinished"},
		{&sched.DeadlockError{}, "deadlock"},
		{&sched.EscapeError{Stack: "s"}, "escape"},
		{&sched.StallError{}, "escape"},
		{&sched.PanicError{Task: "t", Value: "v"}, "panic"},
		{&sched.MisuseError{Stack: "s"}, "misuse"},
		{&sched.LimitError{}, "limit"},
		{&LockOrderError{Message: "m"}, "lockorder"},
		// A lock-order failure joined with the seed's real failure: the
		// other failure decides the kind (the lockorder case is last).
		{&LockOrderError{Message: "m", err: &FinalError{Name: "f", Err: errors.New("x")}}, "final"},
		{&LockOrderError{Message: "m", err: errors.New("x")}, "fail"},
		{errors.New("other"), "fail"},
	} {
		if got := failureOf(ownErrors(c.err)).Kind; got != c.kind {
			t.Errorf("%T: kind %q, want %q", c.err, got, c.kind)
		}
	}
}

// Verifies: [html-self-contained]
// A bundle's index.html loads nothing from outside (no src or href to a
// URL, no stylesheet link), and carries every host's lane, one with no
// events or faults too. Fails if the page refers out, or misses a host.
func TestHTMLSelfContained(t *testing.T) {
	dir, _ := bundleOf(t)
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	if regexp.MustCompile(`(?i)(src|href)\s*=\s*["']?(https?:)?//`).MatchString(s) || strings.Contains(s, "<link") || strings.Contains(s, "@import") {
		t.Fatal("index.html loads something from outside")
	}
	for _, h := range []string{`"name":"test"`, `"name":"a"`, `"name":"b"`} {
		if !strings.Contains(s, h) {
			t.Fatalf("index.html has no lane %s", h)
		}
	}
	// A host that logged nothing and had no fault still has its lane.
	quiet := htmlpage.Render(&bundle.Bundle{Manifest: bundle.Manifest{Hosts: []string{"test", "quiet"}}})
	if !strings.Contains(string(quiet), `"name":"quiet"`) {
		t.Fatal("a host with no events or timeline entries has no lane")
	}
}

// Verifies: [bundle-format]
// Read refuses a bundle of another format major, with ErrFormat, and
// reads one of a later 1.x with fields it doesn't know. Fails if a
// dst-bundle/2 is read, or a 1.x with a new field isn't.
func TestBundleFormat(t *testing.T) {
	dir, _ := bundleOf(t)
	mpath := filepath.Join(dir, "manifest.json")
	raw, _ := os.ReadFile(mpath)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["format"], m["new_field"] = "dst-bundle/2.7", "x"
	raw, _ = json.Marshal(m)
	os.WriteFile(mpath, raw, 0o644)
	if _, err := bundle.Read(dir); err != nil {
		t.Fatalf("a 2.7 bundle with a new field: %v", err)
	}
	for _, f := range []string{"dst-bundle/1.0", "dst-bundle/3.0"} {
		m["format"] = f
		raw, _ = json.Marshal(m)
		os.WriteFile(mpath, raw, 0o644)
		if _, err := bundle.Read(dir); !errors.Is(err, bundle.ErrFormat) || !strings.Contains(err.Error(), "use the dst of the kit that wrote it") {
			t.Fatalf("a %s bundle: %v", f, err)
		}
	}
}

// Verifies: [bundle-stacks-the-run]
// stacks.txt lists in full only the run's goroutines (its tasks', found
// by sched.(*Task).main's receiver), at most maxStacks of them, and says
// what it left out. Fails if another goroutine's stack is kept, one of
// the run's is dropped under the cap, the cap isn't kept, or a note is
// missing.
func TestBundleStacksTheRun(t *testing.T) {
	var tasks []*sched.Task
	for range maxStacks + 2 {
		tasks = append(tasks, new(sched.Task))
	}
	block := func(id int, recv string) string {
		return fmt.Sprintf("goroutine %d [select]:\nexample.com/x.f()\n\t/x.go:1 +0x1\ngithub.com/prince776/go-dst-kit/internal/sched.(*Task).main(%s, 0x2)\n\t/s.go:9 +0x1\n", id, recv)
	}
	var all []string
	for i, tk := range tasks {
		all = append(all, block(100+i, fmt.Sprintf("%p", tk)))
	}
	all = append(all, block(1, "0xdead0"), "goroutine 2 [chan receive]:\ntesting.tRunner()\n\t/t.go:1 +0x1\n")
	got := runStacks(strings.Join(all, "\n"), tasks)
	if n := len(regexp.MustCompile(`(?m)^goroutine \d+ `).FindAllString(got, -1)); n != maxStacks {
		t.Errorf("%d stacks kept, want %d", n, maxStacks)
	}
	if strings.Contains(got, "goroutine 1 ") || strings.Contains(got, "goroutine 2 ") {
		t.Errorf("another goroutine's stack is kept")
	}
	if !strings.Contains(got, "goroutine 100 ") || !strings.Contains(got, fmt.Sprintf("goroutine %d ", 100+maxStacks-1)) || strings.Contains(got, fmt.Sprintf("goroutine %d ", 100+maxStacks)) {
		t.Errorf("not the first %d of the run's goroutines", maxStacks)
	}
	if !strings.Contains(got, "(2 more of the run's goroutines: only the first 500 are listed)") || !strings.Contains(got, "(2 goroutines not the run's left out") {
		t.Errorf("the notes are missing:\n%s", got[max(0, len(got)-300):])
	}
}
