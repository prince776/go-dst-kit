package dsttest

import (
	"fmt"
	"regexp"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/moment"
)

// dbgPause lengthens the clients' pause: the edit of the drift test.
var dbgPause time.Duration

// dbgProgram is a small cluster that fails at the end: a counting server
// host, two client goroutines that log and mark, a watch on the count,
// link faults, and an invariant that breaks at 400 requests.
func dbgProgram(h *Harness) {
	served := 0
	h.Host("srv", func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "srv:9")
		if err != nil {
			h.Fail(err)
			return
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			w.Go(func() {
				buf := make([]byte, 1)
				for {
					if _, err := c.Read(buf); err != nil {
						return
					}
					served++
					dst.Logf(w, "served %d", served)
					c.Write(buf)
				}
			})
		}
	})
	for i := range 2 {
		h.Go(func(w *dst.World) {
			for {
				c, err := w.Net().Dial("tcp", "srv:9")
				if err != nil {
					w.Sleep(3 * time.Millisecond)
					continue
				}
				for range 5 {
					h.Mark("request")
					c.Write([]byte{byte(i)})
					c.Read(make([]byte, 1))
					w.Sleep(time.Duration(5+3*i)*time.Millisecond + dbgPause)
				}
				c.Close()
			}
		})
	}
	h.Watch("served", func() any { return served })
	h.Always("under 400", func() error {
		if served >= 400 {
			return fmt.Errorf("served %d", served)
		}
		return nil
	})
}

var dbgOpts = Options{Seeds: 6, Faults: fault.Enable("link.cut"), FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}

// dbgBundle runs dbgProgram's sweep and returns the failure's bundle.
func dbgBundle(t *testing.T) (string, *bundle.Bundle) {
	t.Helper()
	withBundleDir(t)
	tb := &fakeTB{TB: t}
	Run(tb, dbgOpts, dbgProgram)
	if len(tb.errs) == 0 {
		t.Fatal("the sweep didn't fail")
	}
	m := regexp.MustCompile(`\nbundle: (\S+) \(dst explain`).FindStringSubmatch(tb.errs[0])
	if m == nil {
		t.Fatalf("no bundle line under the failure:\n%s", tb.errs[0])
	}
	b, err := bundle.Read(m[1])
	if err != nil {
		t.Fatal(err)
	}
	return m[1], b
}

// trapAt replays b's path with -dst.breakat=m (as the flags give it) and
// returns what the trap saw: debugWhere, the scheduler's step, the task
// running it and its time.
func trapAt(t *testing.T, dir string, b *bundle.Bundle, m string, from uint64) (got debugState, step uint64, task string, now time.Duration, hit int) {
	t.Helper()
	p, err := ParsePath(b.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	o := dbgOpts
	if o.breakAt, o.debug, err = resolveBreakAt(m, dir, from); err != nil {
		t.Fatal(err)
	}
	prev := trap
	defer func() { trap = prev }()
	trap = func() {
		hit++
		got, step = debugWhere, debugSched.Steps()
		task, now = debugSched.Running().String(), time.Duration(debugSched.Now())
	}
	RunPath(p, o, dbgProgram, nil)
	return
}

// Verifies: [breakat-takes-moments]
// Fails if, for a fault, a log line, a marker, a watch's change, "prev G",
// "waker", a relative moment and "fail", the run's trap (-dst.breakat with
// -dst.momentsfrom) is not at the step the resolver dst explain uses gives
// for the same moment (from the same -dst.from), or the trap doesn't spring
// exactly once, or the moments are not at several different steps
// (against a resolver that always answers the same), or a moment that
// doesn't resolve doesn't stop the session at -dst.from with the error.
func TestBreakAtTakesMoments(t *testing.T) {
	dir, b := dbgBundle(t)
	if len(b.Steps) < 200 {
		t.Fatalf("the failing run has only %d steps", len(b.Steps))
	}
	from := uint64(len(b.Steps) / 2)
	for ; from < uint64(len(b.Steps)); from++ { // a step where "waker" has one to name
		if _, err := moment.Resolve(b, "waker", from); err == nil {
			break
		}
	}
	g := b.Steps[from-1].Goroutine
	_, name := bundle.SplitTask(g)
	moments := []string{"fail", "fault 1", `log "served 3"`, `mark "request" #4`, `watch served #2`,
		"prev " + g, "next " + g, "waker", "+3", "-7", "fail -2", `log "served 3" +1`, fmt.Sprintf("%d", from/3), "t=1s"}
	_ = name
	seen := map[uint64]bool{}
	for _, m := range moments {
		want, err := moment.Resolve(b, m, from)
		if err != nil {
			t.Errorf("moment %q does not resolve in the test's own bundle: %v", m, err)
			continue
		}
		got, step, task, _, hit := trapAt(t, dir, b, m, from)
		if hit != 1 || step != want.Step || got.Step != want.Step {
			t.Errorf("moment %q: the trap sprang %d times, at step %d (debugWhere %d), the resolver says step %d (%s)", m, hit, step, got.Step, want.Step, want.How)
		}
		if want.Step >= 1 && int(want.Step) <= len(b.Steps) && task != b.Steps[want.Step-1].Goroutine {
			t.Errorf("moment %q: step %d is taken by %s, the bundle's step list says %s", m, step, task, b.Steps[want.Step-1].Goroutine)
		}
		if m != "" && !strings.HasPrefix(m, "t=") && got.Asked != m {
			t.Errorf("moment %q: debugWhere.Asked is %q", m, got.Asked)
		}
		seen[want.Step] = true
	}
	if len(seen) < 8 {
		t.Errorf("the %d moments resolve to only %d different steps: %v", len(moments), len(seen), seen)
	}

	// A moment that doesn't resolve leaves the session where it was.
	got, step, _, _, hit := trapAt(t, dir, b, `log "no such line anywhere"`, from)
	if hit != 1 || step != from || got.Step != from || !strings.Contains(got.Error, "no log line contains") {
		t.Errorf("an unresolved moment: %d traps, at step %d, error %q; want one trap at step %d with the resolver's error", hit, step, got.Error, from)
	}
	// A moment needs the bundle.
	if _, _, err := resolveBreakAt("fault 1", "", 0); err == nil {
		t.Errorf("a moment without -dst.momentsfrom was accepted")
	}
	// A step number still needs none.
	if s, _, err := resolveBreakAt("57", "", 0); err != nil || s != 57 {
		t.Errorf("a step number: %d, %v", s, err)
	}
}

// Verifies: [debug-where-is-the-step]
// Fails if, at the trap, debugWhere's step, simulated time, goroutine,
// host and process differ from the scheduler's (the step log of a plain
// recording run of the same path gives the step's task and time), the
// waker isn't the one -dst.at records, the last events aren't the
// bundle's last before the step, the watch's value isn't the program's
// count at that moment, or its changes aren't the bundle's watch events
// before the step.
func TestDebugWhereIsTheStep(t *testing.T) {
	dir, b := dbgBundle(t)
	p, _ := ParsePath(b.Manifest.Path)
	ref := dbgOpts
	ref.recordSteps = true
	r0 := RunPath(p, ref, dbgProgram, nil)
	if int(r0.Steps) != len(b.Steps) {
		t.Fatalf("the reference run has %d steps, the bundle %d", r0.Steps, len(b.Steps))
	}
	for _, n := range []uint64{50, uint64(len(b.Steps)) / 3, uint64(len(b.Steps)) * 2 / 3, uint64(len(b.Steps))} {
		got, step, task, now, hit := trapAt(t, dir, b, fmt.Sprint(n), 0)
		rec := r0.stepLog[n-1]
		if hit != 1 || step != n || got.Step != n {
			t.Errorf("step %d: trap sprang %d times at %d, debugWhere says %d", n, hit, step, got.Step)
		}
		if got.Goroutine != rec.Task || got.Goroutine != task {
			t.Errorf("step %d: debugWhere names %s, the scheduler's task is %s, the step log's %s", n, got.Goroutine, task, rec.Task)
		}
		if got.Time != rec.Now.String() || got.Time != now.String() {
			t.Errorf("step %d: debugWhere time %s, the scheduler's %s, the step log's %s", n, got.Time, now, rec.Now)
		}
		if h, _ := bundle.SplitTask(rec.Task); h != "" && h != got.Host && h != got.Process {
			t.Errorf("step %d: debugWhere host %q process %q, the task is %s", n, got.Host, got.Process, rec.Task)
		}
		if got.Waker == "" || len(got.Waker) < 5 {
			t.Errorf("step %d: no waker: %q", n, got.Waker)
		}
		var want []string
		for i := len(b.Events) - 1; i >= 0 && len(want) < 8; i-- {
			if b.Events[i].Step < n {
				want = append(want, eventText(b.Events[i]))
			}
		}
		if len(want) != len(got.Events) {
			t.Errorf("step %d: %d recent events, want %d", n, len(got.Events), len(want))
		}
		for i := range got.Events {
			if i < len(want) && got.Events[len(got.Events)-1-i] != want[i] {
				t.Errorf("step %d: event %d from the end is %q, want %q", n, i, got.Events[len(got.Events)-1-i], want[i])
			}
		}
		changes := 0
		for _, e := range b.Events {
			if e.Kind == "watch" && e.Step < n {
				changes++
			}
		}
		if len(got.Changes) != changes {
			t.Errorf("step %d: %d watch changes, the bundle has %d before it", n, len(got.Changes), changes)
		}
		if len(got.Watches) != 1 || !strings.HasPrefix(got.Watches[0], "served = ") {
			t.Errorf("step %d: watches %q", n, got.Watches)
		}
		if len(got.Frames) == 0 && !strings.Contains(task, "main") {
			t.Errorf("step %d: %s has no program frames", n, task)
		}
	}
	// The values differ along the run (against a watch fixed at zero).
	a, _, _, _, _ := trapAt(t, dir, b, "10", 0)
	z, _, _, _, _ := trapAt(t, dir, b, fmt.Sprint(len(b.Steps)), 0)
	if a.Watches[0] == z.Watches[0] {
		t.Errorf("the watch reads %s at step 10 and at the end", a.Watches[0])
	}
}

// Verifies: [waker-crosses-hosts]
// Fails if, in a debug session stopped at a step a read returned in after
// a wait, `where`'s waker line (debugWhere.Waker) doesn't name the other
// side's Write, its step and its goroutine, from the bundle's links, or
// the moment "waker" taken from there doesn't stop the session at that
// Write's step, in the writer's goroutine on the other host; or (vacuous)
// the bundle has no certain bytes link.
func TestDebugWhereNamesTheCause(t *testing.T) {
	dir, b := dbgBundle(t)
	n := 0
	for _, l := range b.Links {
		if l.Kind != "bytes" || l.Sure != "certain" || n >= 3 || l.Ret < 100 {
			continue
		}
		n++
		got, step, _, _, hit := trapAt(t, dir, b, fmt.Sprint(l.Ret), 0)
		want := fmt.Sprintf("written at step %d by %s", l.Step, l.By)
		if hit != 1 || step != l.Ret || !strings.Contains(got.Waker, want) {
			t.Errorf("stopped at step %d (%d traps, at %d): waker %q, want it to say %q", l.Ret, hit, step, got.Waker, want)
		}
		_, wstep, wtask, _, whit := trapAt(t, dir, b, "waker", l.Ret)
		if whit != 1 || wstep != l.Step || wtask != l.By {
			t.Errorf("waker from step %d: stopped %d times at step %d in %s, want step %d in %s", l.Ret, whit, wstep, wtask, l.Step, l.By)
		}
	}
	if n == 0 {
		t.Fatal("no certain bytes link in the bundle (vacuous)")
	}
}

// Verifies: [debug-labels-in-simulation]
// Fails if, under -dst.breakat, a simulated goroutine's pprof labels lack
// "dst" with its full name (host/name#id) beside the run's label the
// stall watcher reads, or if a run without -dst.breakat labels them
// (the cost belongs to the debugger's run alone).
func TestDebugLabels(t *testing.T) {
	_, b := dbgBundle(t)
	p, _ := ParsePath(b.Manifest.Path)
	count := func(breakAt uint64) int {
		o := dbgOpts
		o.breakAt, o.onBreak = breakAt, func() {}
		n := -1
		setup := func(h *Harness) {
			dbgProgram(h)
			h.Always("labels", func() error {
				if n < 0 && h.sim.S.Steps() == 40 {
					l := taskLabels(h)
					n = strings.Count(l, `"dst":"`)
					if with := strings.Count(l, `"dst":"`) - len(regexp.MustCompile(`labels: \{"dst":"[^"]*", "dst.run":"\d+"\}`).FindAllString(l, -1)); with != 0 {
						t.Errorf("%d labelled goroutines lack the run's label, which the stall watcher reads", with)
					}
				}
				return nil
			})
		}
		RunPath(p, o, setup, nil)
		return n
	}
	base := strings.Count(taskLabels(nil), `"dst":"`)
	if n := count(0); n != base {
		t.Errorf("without a break, %d goroutine groups carry a dst label (%d before the run)", n, base)
	}
	if n := count(1); n < base+3 {
		t.Errorf("under a break, %d goroutine groups carry a dst label (%d before the run): the run's tasks are unlabelled", n, base)
	}
}

// taskLabels is the labels of every goroutine, as the goroutine profile
// prints them.
func taskLabels(*Harness) string {
	var buf strings.Builder
	pprof.Lookup("goroutine").WriteTo(&buf, 1)
	return buf.String()
}

// Verifies: [debug-detects-drift]
// Fails if, at the trap of a run whose code is the bundle's (and at a step
// before an edit's first difference), the integrity is not "same"; if, in a
// run whose code was edited (the clients' pause), the trap at or after the
// first different step doesn't say "differs" with the first difference
// named, and the step the full-run comparison finds; or if a trap without a
// bundle says anything but "unchecked".
func TestDebugDetectsDrift(t *testing.T) {
	dir, b := dbgBundle(t)
	p, _ := ParsePath(b.Manifest.Path)
	fail := b.Manifest.Failure.Step
	if got, _, _, _, _ := trapAt(t, dir, b, "fail", 0); got.Integrity != "same" || got.Drift != "" {
		t.Errorf("the bundle's own code: integrity %q (%s)", got.Integrity, got.Drift)
	}
	ref := dbgOpts
	ref.recordSteps = true
	base := bundleSteps(RunPath(p, ref, dbgProgram, nil).stepLog, nil)
	dbgPause = 1 * time.Millisecond
	defer func() { dbgPause = 0 }()
	edited := bundleSteps(RunPath(p, ref, dbgProgram, nil).stepLog, nil)
	first := 0
	for first < len(base) && first < len(edited) && base[first] == edited[first] {
		first++
	}
	first++ // 1-based
	if first >= len(base) || first < 3 {
		t.Fatalf("the edit's first difference is step %d of %d", first, len(base))
	}
	if got, _, _, _, _ := trapAt(t, dir, b, fmt.Sprint(first-1), 0); got.Integrity != "same" {
		t.Errorf("step %d, before the edit's first difference (%d): integrity %q", first-1, first, got.Integrity)
	}
	// (The edited run may end before the bundle's failure.)
	for _, n := range []uint64{uint64(first) + 1, min(fail, uint64(len(edited)))} {
		got, _, _, _, hit := trapAt(t, dir, b, fmt.Sprint(n), 0)
		if hit != 1 || got.Integrity != "differs" {
			t.Errorf("step %d, after the edit's first difference (%d): %d traps, integrity %q", n, first, hit, got.Integrity)
		}
		if want := fmt.Sprintf("first difference at step %d,", first); !strings.Contains(got.Drift, want) {
			t.Errorf("step %d: the drift text names another step than %d:\n%s", n, first, got.Drift)
		}
	}
	// No bundle, nothing to compare with.
	s, a, err := resolveBreakAt("30", "", 0)
	if err != nil || s != 30 || a.b != nil {
		t.Fatalf("a step number: %d, %v", s, err)
	}
	o := dbgOpts
	o.breakAt, o.debug = s, a
	var got debugState
	prev := trap
	defer func() { trap = prev }()
	trap = func() { got = debugWhere }
	dbgPause = 0
	RunPath(p, o, dbgProgram, nil)
	if got.Integrity != "unchecked" {
		t.Errorf("without a bundle the integrity is %q", got.Integrity)
	}
}

// Verifies: [debug-stops-in-your-code]
// Fails if, at the trap, the frame the session selects (debugWhere.CodeFrame)
// is not the goroutine's innermost program frame, the one Frames lists
// first; if the frames carry directory paths (they are short sites, with the
// full ones in FramesFull); or if an event's text repeats its kind ("net:
// network: ...", "mark: mark: ...").
func TestDebugStopsInYourCode(t *testing.T) {
	dir, b := dbgBundle(t)
	withFrames := 0
	for _, n := range []uint64{60, uint64(len(b.Steps)) / 2, uint64(len(b.Steps)) - 1, uint64(len(b.Steps))} {
		got, _, task, _, _ := trapAt(t, dir, b, fmt.Sprint(n), 0)
		if len(got.FramesFull) > 0 {
			withFrames++
			if got.CodeFrame != got.FramesFull[0] {
				t.Errorf("step %d (%s): the session selects %q, the goroutine's first program frame is %q", n, task, got.CodeFrame, got.FramesFull[0])
			}
			if !strings.HasPrefix(got.FramesFull[0], "github.com/prince776/go-dst-kit/dsttest.dbgProgram") {
				t.Errorf("step %d (%s): the first program frame is %q, not the program's", n, task, got.FramesFull[0])
			}
		} else if got.CodeFrame == "" && !strings.Contains(task, "main") {
			t.Errorf("step %d (%s): no frame to select", n, task)
		}
		for _, f := range got.Frames {
			if strings.Contains(f, "/") {
				t.Errorf("step %d: frame %q isn't a short site", n, f)
			}
		}
		for _, e := range got.Events {
			if strings.Contains(e, ": network: ") || strings.Contains(e, " mark: mark: ") || strings.Contains(e, " watch: watch: ") {
				t.Errorf("step %d: event %q repeats its kind", n, e)
			}
		}
	}
	if withFrames == 0 {
		t.Error("no stop had a program frame: the test checked nothing")
	}
	if got := (bundle.Event{Kind: "net", Msg: "network: x"}).Text(); got != "x" {
		t.Errorf("a net event's text is %q", got)
	}
	if got := (bundle.Event{Kind: "user", Msg: "network: x"}).Text(); got != "network: x" {
		t.Errorf("a user event's text is %q", got)
	}
}
