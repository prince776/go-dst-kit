package dsttest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/bundle/htmlpage"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// A failure bundle is written for a sweep's first failing seed: Run
// reruns its path once with a recorder and writes what the rerun logged,
// its timeline and its goroutines (internal/bundle). Nothing is recorded
// while seeds pass ([bundle-zero-cost]); the rerun must reproduce the
// sweep's fingerprint, or no bundle is written and the test says why
// ([bundle-replays]).

// recorder collects a run's events (its logf) and what was running when
// it failed.
type recorder struct {
	h        *Harness
	events   []bundle.Event
	stacks   string
	failStep uint64
	failTime time.Duration
	failed   bool
	site     string // the failed check's file:line
	timeline Timeline
	start    time.Time // the run's start, in the World's time
	hosts    []string
	calls    int // logf calls (a passing sweep makes none: [bundle-zero-cost])
}

// recorders counts the recorders made in this process, for
// [bundle-zero-cost]'s test.
var recorders atomic.Int64

func newRecorder() *recorder {
	recorders.Add(1)
	return &recorder{}
}

// logf is the run's logf: each line an Event, with the step, the time and
// the goroutine (its host and process) that logged it.
func (r *recorder) logf(format string, args ...any) {
	r.calls++
	var msg string
	if format == "%12v %s" && len(args) == 2 { // sched.Logf's: the time, then the message
		msg, _ = args[1].(string)
	} else {
		msg = fmt.Sprintf(format, args...)
	}
	h := r.h
	e := bundle.Event{Kind: bundle.Kind(msg), Msg: msg}
	if h != nil && h.sim != nil {
		s := h.sim.S
		e.Step, e.Time = s.Steps(), int64(s.Now())
		if x := h.extra; x != nil { // a mark or watch event: its attributes, and the task that ran its step
			e.Attrs = x.attrs
			if x.task != "" {
				e.Host, e.Goroutine = bundle.SplitTask(x.task)
			}
		}
		// The task logging, if any (none in a timer callback). Running is
		// passive: Current would count a World operation and check the
		// caller, which a log line isn't.
		if t := s.Running(); t != nil {
			e.Goroutine = t.Name
			e.Host, e.Process = h.whereIs(t.Machine)
		}
	}
	r.events = append(r.events, e)
}

// whereIs names the host and process a sched.Machine is.
func (h *Harness) whereIs(sm *sched.Machine) (host, process string) {
	if sm == nil {
		return "", ""
	}
	if h.test != nil && sm == h.test.M {
		return "test", ""
	}
	for _, m := range h.hosts {
		for _, p := range m.procs {
			if p.p.M == sm {
				return m.Name(), p.Name()
			}
		}
	}
	return sm.Name, ""
}

// The sections of stacks.txt (dst explain reads them).
const (
	stacksFailing = "== the failing goroutine (Go stack) =="
	stacksHosts   = "== goroutines by host and process, with what each waits on =="
	stacksAll     = "== every goroutine (Go stacks) =="
)

// failing records the moment of the run's first failure (h.Fail, a
// broken Always): the step, the time, the check's site (file:line of an
// Always or Final function; "" else), the failing goroutine's own stack,
// every live goroutine by host and process with what it waits on, and
// every goroutine's Go stack (a simulated goroutine's is where it waits).
func (r *recorder) failing(h *Harness, site string) {
	if r.failed {
		return
	}
	r.failed = true
	r.failStep, r.failTime, r.site = h.sim.S.Steps(), h.sim.S.Now(), site
	var b strings.Builder
	fmt.Fprintf(&b, "failed at step %d, %v\n\n%s\n%s\n%s\n", r.failStep, r.failTime, stacksFailing, debug.Stack(), stacksHosts)
	if ws := h.test.M.Waiting(); len(ws) > 0 { // the workload's
		fmt.Fprintf(&b, "\n%s (the test's own host: the workload):\n", h.test.M.Name)
		for _, g := range ws {
			fmt.Fprintf(&b, "  %s\n", g)
		}
	}
	for _, m := range h.hosts {
		for _, p := range m.procs {
			state := "running"
			switch {
			case p.Dead():
				state = "dead"
			case p.Paused():
				state = "paused"
			}
			fmt.Fprintf(&b, "\n%s (%s):\n", p.Name(), state)
			for _, g := range p.p.M.Waiting() { // "name: what it waits on", or "name"
				fmt.Fprintf(&b, "  %s\n", g)
			}
		}
	}
	all := make([]byte, 4<<20)
	all = all[:runtime.Stack(all, true)]
	fmt.Fprintf(&b, "\n%s\n%s\n", stacksAll, runStacks(string(all), h.sim.S.Tasks()))
	r.stacks = b.String()
}

// funcSite is fn's file:line.
func funcSite(fn any) string {
	f := runtime.FuncForPC(reflect.ValueOf(fn).Pointer())
	if f == nil {
		return ""
	}
	file, line := f.FileLine(f.Entry())
	return fmt.Sprintf("%s:%d", file, line)
}

// done collects what the run left: its timeline and hosts.
func (r *recorder) done(h *Harness) {
	r.timeline = h.Timeline()
	r.start = h.World().Now().Add(-h.sim.S.Now())
	r.hosts = []string{"test"}
	for _, m := range h.hosts {
		r.hosts = append(r.hosts, m.Name())
	}
}

// failureOf classifies a run's error.
func failureOf(err error) bundle.Failure {
	f := bundle.Failure{Message: err.Error(), Kind: "other"}
	var inv *InvariantError
	var fin *FinalError
	var stuck *StuckError
	var dl *DeadlockError
	var esc *EscapeError
	var stall *StallError
	var end *EndedError
	var mis *MisuseError
	var lim *LimitError
	var pe *PanicError
	var race *RaceError
	parts, own := peelFindings(err)
	switch {
	case errors.As(err, &race) && !race.filtered: // race detection's joins as findings do: below
		f.Kind = "race"
	case errors.As(err, &inv):
		f.Kind, f.Check = "always", inv.Name
	case errors.As(err, &fin):
		f.Kind, f.Check = "final", fin.Name
	case errors.As(err, &stuck):
		f.Kind, f.Stuck = "stuck", stuck.tasks
		if len(stuck.Stuck) == 0 {
			f.Kind = "unfinished"
		}
	case errors.As(err, &dl):
		f.Kind = "deadlock"
	case errors.As(err, &esc), errors.As(err, &stall):
		f.Kind = "escape"
	case errors.As(err, &pe):
		f.Kind = "panic"
	case errors.As(err, &end):
		f.Kind = "ended"
	case errors.As(err, &mis):
		f.Kind = "misuse"
	case errors.As(err, &lim):
		f.Kind = "limit"
	case len(parts) > 0: // last: a joined error's real failure (an earlier case) decides the Kind
		if own != nil {
			// A real failure with no case of its own (h.Fail's plain
			// error, say): it still decides, not the wrappers.
			inner := failureOf(own)
			f.Kind, f.Check = inner.Kind, inner.Check
		} else {
			f.Kind = findingsKind(parts)
		}
	default:
		f.Kind = "fail"
	}
	return f
}

// bundleDir is where a failing seed's bundle goes: -dst.bundle's
// directory, else under Bazel's TEST_UNDECLARED_OUTPUTS_DIR (kept in outputs.zip),
// else the temp dir's dst-bundles/PKG/TEST/PATH ("" for off).
func bundleDir(test string, call int, p Path) string {
	base := *flagBundle
	if base == "off" {
		return ""
	}
	pkg := "pkg"
	if bi, ok := debug.ReadBuildInfo(); ok {
		pkg = strings.TrimSuffix(bi.Path, ".test")
	}
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	rel := filepath.Join(safe.ReplaceAllString(pkg, "_"), safe.ReplaceAllString(test, "_")+callSuffix(call), safe.ReplaceAllString(p.String(), "_"))
	if base == "" {
		if out := outputsDir(); out != "" { // Bazel keeps only this directory's files
			return filepath.Join(out, "dst-bundles", rel)
		}
		return filepath.Join(os.TempDir(), "dst-bundles", rel)
	}
	return filepath.Join(base, rel)
}

// writeBundle reruns r's path with a recorder, here, and writes its
// bundle: its directory, or why there is none. (Run writes bundles with
// its runner, where its runs run: runner.bundle.)
func writeBundle(test string, opts Options, setup func(h *Harness), r Result) (string, error) {
	dir := bundleDir(test, opts.call, r.Path)
	if dir == "" {
		return "", nil
	}
	if _, err := bundleAt(test, opts, setup, r.Path, r.Fingerprint, dir, nil); err != nil {
		return "", err
	}
	return dir, nil
}

// bundleAt reruns path with a recorder and, if the rerun reproduces the
// run whose fingerprint was fp (any run, with fp 0: a nondeterministic
// seed's), writes its bundle in dir. It returns the rerun's Result, and
// why there is no bundle.
func bundleAt(test string, opts Options, setup func(h *Harness), path Path, fp uint64, dir string, raceErr error) (Result, error) {
	rec := newRecorder()
	opts.recordSteps = true // which task took each step, and where it resumed: changes no decision
	opts.links = !opts.noLinks
	rr := runPathRec(path, opts, setup, nil, rec)
	linksNote := ""
	if fp != 0 && rr.Fingerprint != fp && opts.links {
		// The link layer's wrappers ask each connection for its addresses
		// once, a device call the program never made: a device whose
		// getter schedules would move the run. Keep the bundle, without
		// links, and say so.
		linksNote = fmt.Sprintf("off: the rerun with links didn't reproduce the sweep's fingerprint (%016x, the sweep's %016x): a device's address getter may take a step, or a wrapper moved the run; rerun without them", rr.Fingerprint, fp)
		opts.links = false
		rec = newRecorder()
		rr = runPathRec(path, opts, setup, nil, rec)
	}
	if fp != 0 && rr.Fingerprint != fp {
		return rr, fmt.Errorf("the rerun of %v didn't reproduce it (fingerprint %016x, the sweep's %016x): no bundle", path, rr.Fingerprint, fp)
	}
	if rr.Err == nil && raceErr != nil {
		rr.Err = raceErr // the sweep's race detection failed it, at the run's end ([race-bundle-failure])
	}
	b := buildBundle(test, opts.call, rr, rec)
	if linksNote != "" {
		if b.Manifest.Extra == nil {
			b.Manifest.Extra = map[string]string{}
		}
		b.Manifest.Extra["links"] = linksNote
	}
	if len(rr.watchProblems) > 0 { // the watches turned off ([watch-never-fails-the-run])
		if b.Manifest.Extra == nil {
			b.Manifest.Extra = map[string]string{}
		}
		b.Manifest.Extra["watches"] = strings.Join(rr.watchProblems, "\n")
	}
	if err := os.RemoveAll(dir); err != nil {
		return rr, err
	}
	if err := bundle.Write(dir, b, htmlpage.Render(b)); err != nil {
		return rr, err
	}
	return rr, nil
}

// bundleWarnings is the bundle's warnings for the seed's report: the
// watches its rerun turned off (one line each, from its manifest: the
// rerun may have run in a worker).
func bundleWarnings(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return ""
	}
	var m bundle.Manifest
	if json.Unmarshal(data, &m) != nil || m.Extra["watches"] == "" {
		return ""
	}
	return "\n" + m.Extra["watches"]
}

// callFaultRe finds a call fault's log line: "inject: call fault N at T: NAME on COMPONENT".
var callFaultRe = regexp.MustCompile(`^inject: call fault (\d+) at [^:]*: (.*)$`)

// annotateLinks adds what the run's event log knows to the links: the
// call fault that fired inside the call a link names (a reset's failing
// Write, a disk call's own end), and, for a reset whose peer has no failing
// call (a keep-alive probe after a reboot, a heal), the network's own log
// line for it, as "probably".
func annotateLinks(links []bundle.Link, events []bundle.Event) {
	faultIn := func(task string, from, to uint64) string {
		host, name := bundle.SplitTask(task)
		for _, e := range events {
			if e.Step < from || e.Step > to || e.Kind != "fault" || e.Goroutine != name || (host != "" && e.Host != host && e.Process != host) {
				continue
			}
			if g := callFaultRe.FindStringSubmatch(e.Msg); g != nil && !strings.HasSuffix(g[2], ", dropped") {
				return fmt.Sprintf("call fault c%s (%s) fired in it", g[1], g[2])
			}
		}
		return ""
	}
	for i := range links {
		l := &links[i]
		switch {
		case l.Kind == "io":
			if f := faultIn(l.Task, l.Step, l.Ret); f != "" {
				l.Why = f
			}
		case l.Kind == "reset" && l.Sure == "certain" && l.By != "":
			if f := faultIn(l.By, l.Step, l.Step); f != "" {
				l.Why = f
			}
		case l.Kind == "reset" && l.Sure == "unknown":
			bare := strings.TrimPrefix(l.What, "a reset of ") // an unknown's What is its phrase; a known one's, the ends
			ends := strings.Split(bare, " -> ")
			for _, e := range events {
				if e.Step < l.Wake || e.Step > l.Ret || e.Kind != "net" || !strings.Contains(e.Msg, "reset") {
					continue
				}
				if len(ends) == 2 && strings.Contains(e.Msg, ends[0]) && strings.Contains(e.Msg, ends[1]) {
					l.Step, l.Sure, l.What = e.Step, "probably", bare
					l.Why = "the network logged at step " + fmt.Sprint(e.Step) + ": " + e.Text()
					break
				}
			}
		}
	}
}

// buildBundle is a recorded run's bundle.
func buildBundle(test string, call int, r Result, rec *recorder) *bundle.Bundle {
	m := bundle.Manifest{
		Kit: "(devel)", Go: runtime.Version(), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		Test: test, Run: call, Path: r.Path.String(), Seed: r.Seed, Fingerprint: fmt.Sprintf("%016x", r.Fingerprint),
		Steps: r.Steps, SimTime: int64(r.SimTime),
		Settings: fmt.Sprint(r.Settings), Features: r.Features, Devices: r.Devices, Coverage: r.Coverage,
		Hosts: rec.hosts,
	}
	m.Replay, m.Withheld = bundleReplayCommand(test, call, r.Path, r.detection)
	if bi, ok := debug.ReadBuildInfo(); ok {
		m.Package = strings.TrimSuffix(bi.Path, ".test")
		for _, s := range bi.Settings {
			if s.Key == "-tags" {
				m.Tags = s.Value
			}
		}
		for _, d := range bi.Deps {
			if d.Path == "github.com/prince776/go-dst-kit" {
				m.Kit = d.Version
			}
		}
	}
	for _, f := range r.Faults {
		m.Faults = append(m.Faults, bundle.Fault{Name: f.Name, On: f.On, Settings: f.Summary})
	}
	if r.Err != nil {
		m.Failure = failureOf(r.Err)
		m.Failure.Step, m.Failure.Time = r.Steps, int64(r.SimTime)
		if rec.failed {
			m.Failure.Step, m.Failure.Time, m.Failure.Site = rec.failStep, int64(rec.failTime), rec.site
		}
		if k := m.Failure.Step; k >= 1 && k <= uint64(len(r.stepLog)) {
			s := r.stepLog[k-1]
			m.Failure.Task, m.Failure.Resumed, m.Failure.ResumedAt = s.Task, sched.SiteName(s.Resume), sched.SiteFile(s.Resume)
		}
	}
	events := slices.Clone(rec.events)
	if r.Err != nil {
		host, name := bundle.SplitTask(m.Failure.Task) // the goroutine that took the failing step
		events = append(events, bundle.Event{Step: m.Failure.Step, Time: m.Failure.Time, Host: host, Goroutine: name, Kind: "check", Msg: "failed: " + r.Err.Error(),
			Attrs: map[string]string{"kind": m.Failure.Kind, "check": m.Failure.Check}})
	}
	var tl []bundle.Entry
	for _, e := range rec.timeline {
		x := bundle.Entry{N: e.N, Call: e.call, Fault: e.Fault, What: e.What, Target: e.Target, From: int64(e.From.Sub(rec.start)), To: -1}
		if !e.To.IsZero() {
			x.To = int64(e.To.Sub(rec.start))
		}
		tl = append(tl, x)
	}
	stacks := rec.stacks
	var pe *PanicError
	switch {
	case stacks != "":
	case errors.As(r.Err, &pe):
		stacks = fmt.Sprintf("%s\npanic: %v\n\n%s\n", stacksFailing, pe.Value, pe.Stack)
	default:
		stacks = "the run failed outside a check (the runner's own report):\n" + errString(r.Err) + "\n"
	}
	annotateLinks(r.links, events)
	return &bundle.Bundle{Manifest: m, Events: events, Timeline: tl, Stacks: stacks, Steps: bundleSteps(r.stepLog, nil), Links: r.links}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// maxStacks bounds the goroutines stacks.txt lists in full.
const maxStacks = 500

// runStacks is the stacks of the run's goroutines among all (a Go stack
// dump: "goroutine N [state]:" blocks; a task's goroutine is the one whose
// stack has its sched.(*Task).main, with the task as receiver), the first
// maxStacks of them, each header naming its task ("goroutine 7 [select]:
// task kv/kv.main#3"): a process that ran other seeds holds their halted
// goroutines too, and a large system's run holds thousands. A note says
// what was left out.
func runStacks(all string, tasks []*sched.Task) string {
	ours := map[string]string{} // the run's tasks, by address: their names
	for _, t := range tasks {
		ours[fmt.Sprintf("%p", t)] = t.String()
	}
	var kept []string
	other, over := 0, 0
	for i, g := range strings.Split(all, "\n\ngoroutine ") {
		if i > 0 {
			g = "goroutine " + g
		}
		m := taskMain.FindStringSubmatch(g)
		switch {
		case m == nil || ours[m[1]] == "":
			other++
		case len(kept) >= maxStacks:
			over++
		default: // its header names the task: "goroutine 7 [select]: task kv/kv.main#3"
			head, rest, _ := strings.Cut(strings.TrimRight(g, "\n"), "\n")
			kept = append(kept, head+" task "+ours[m[1]]+"\n"+rest)
		}
	}
	out := strings.Join(kept, "\n\n")
	if over > 0 {
		out += fmt.Sprintf("\n\n(%d more of the run's goroutines: only the first %d are listed)", over, maxStacks)
	}
	if other > 0 {
		out += fmt.Sprintf("\n\n(%d goroutines not the run's left out: the runner's, the test's, other seeds' halted ones)", other)
	}
	return out
}

// taskMain finds a task's goroutine's bottom frame, and the task.
var taskMain = regexp.MustCompile(`internal/sched\.\(\*Task\)\.main\((0x[0-9a-f]+)`)
