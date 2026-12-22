package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/moment"
)

// Explanation is what explain says of a bundle: for a person, or (-json)
// an agent.
type Explanation struct {
	Test   string `json:"test"`
	Path   string `json:"path"`
	Replay string `json:"replay"`
	// Withheld are the flags Replay leaves out (bundle.Manifest.Withheld).
	Withheld []string `json:"withheld,omitempty"`
	// EnvByHand names the variables Replay can't carry (bundle.SetByHand).
	EnvByHand string        `json:"env_by_hand,omitempty"`
	Kind      string        `json:"kind"`
	Check     string        `json:"check,omitempty"`
	Message   string        `json:"message"`
	Step      uint64        `json:"step"`
	Time      string        `json:"time"`
	Site      string        `json:"check_site,omitempty"`
	Faults    []ActiveFault `json:"faults_active"`
	Workers   []Goroutine   `json:"goroutines"`
	Sources   []Source      `json:"look_first"`
	// MoreSources counts the waits of involved goroutines past the
	// first maxSources places.
	MoreSources int `json:"more_look_first,omitempty"`
	// NoLinks is true when the bundle has no I/O links (links.tsv.gz: it
	// was written before them, or its rerun with them didn't reproduce):
	// a wake by the network or disk is then "a callback of X".
	NoLinks bool `json:"no_links,omitempty"`
	// With a moment (dst explain DIR MOMENT): the moment asked for, what
	// it resolved to, the goroutine taking the step, and what the
	// devices and components say. Step and Time are the moment's, Faults
	// and Workers (every live goroutine) the cluster's at the start of
	// it; Kind, Check and Message stay the bundle's failure.
	Moment   string `json:"moment,omitempty"`
	MomentIs string `json:"moment_is,omitempty"`
	// MomentAfter is true for an event moment (a fault, a log line, a
	// marker, a watch): the state is just after the event, at the start
	// of the step after its (MomentEvent). False: just before Step runs.
	MomentAfter bool   `json:"moment_after,omitempty"`
	MomentEvent uint64 `json:"moment_event_step,omitempty"`
	// EnvNote is set for a moment before the failing step when the run
	// read environment variables: the replay can't confirm their values.
	EnvNote    string            `json:"env_note,omitempty"`
	Next       string            `json:"next,omitempty"`
	Components []string          `json:"components,omitempty"`
	Watches    map[string]string `json:"watches,omitempty"`
	// With a moment: the step and time the run fails at, which the moment's
	// Step and Time are not (the moment is usually earlier).
	FailStep uint64 `json:"failure_step,omitempty"`
	FailTime string `json:"failure_time,omitempty"`
	// Note says what the failure's step is, when it is not where the
	// failure came from: a check that ran after the run, or a detector's
	// report at its end (the failing step is the check's, not the cause's).
	Note string `json:"note,omitempty"`
	// EndReport is true for those failures: look_first then comes from the
	// check's or the report's own sites.
	EndReport bool `json:"end_report,omitempty"`
	// dir is the bundle's directory, as the command was given it (for the
	// text's pointers: "dst explain DIR").
	dir string
}

// ActiveFault is a fault active in the window before the failure.
type ActiveFault struct {
	N      int    `json:"n,omitempty"`    // the fault event's number (fault N)
	Call   int    `json:"call,omitempty"` // or the call fault's (fault cN)
	Fault  string `json:"fault,omitempty"`
	What   string `json:"what"`
	Target string `json:"target"`
	From   string `json:"from"`
	To     string `json:"to"` // "still" when it lasted past the failure
}

// Goroutine is one involved goroutine and its last events.
type Goroutine struct {
	Name   string         `json:"name"`
	Where  string         `json:"where"`
	Why    string         `json:"why"`
	Recent []bundle.Event `json:"recent"`
	// Its task ("host/name#id"), whether it takes the step, is runnable or
	// waits, what it waits on, who woke it last (read from the step list
	// for the failure, recorded by the replay for a moment), and its stack
	// cut to the program's frames: with a moment, or the waker alone for
	// the failure's goroutines.
	Task  string         `json:"task,omitempty"`
	State string         `json:"state,omitempty"`
	Waits string         `json:"waits,omitempty"`
	On    string         `json:"on,omitempty"`
	Waker *bundle.AtWake `json:"waker,omitempty"`
	// Stack is the short sites ("ch2.(*Client).try (kv.go:130)"),
	// StackFull the same with the full function and file path.
	Stack     []string `json:"stack,omitempty"`
	StackFull []string `json:"stack_full,omitempty"`
}

// Source is a place in the user's code to look at, nearest the failure
// first.
type Source struct {
	At   string `json:"at"` // file:line
	Func string `json:"func"`
	Why  string `json:"why"`
}

func explainCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON, for an agent")
	window := fs.Duration("window", time.Second, "faults active this long before the failure count")
	last := fs.Int("last", 5, "events shown per goroutine")
	dir := fs.String("dir", ".", "for a moment: build and run the test from here (in the module that has the test)")
	pos, err := parseN(fs, args, 1, 2)
	if err != nil {
		return err
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	x := explain(b, *window, *last)
	x.dir = filepath.Clean(pos[0])
	if len(pos) == 2 && strings.TrimSpace(pos[1]) != "" && strings.TrimSpace(pos[1]) != "fail" {
		if x, err = explainAt(b, pos[0], *dir, pos[1], *last, os.Stderr); err != nil {
			return err
		}
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(x)
	}
	writeExplanation(out, x)
	return nil
}

// explain summarizes b's failure.
func explain(b *bundle.Bundle, window time.Duration, last int) Explanation {
	m := b.Manifest
	f := m.Failure
	x := Explanation{Test: m.Test, Path: m.Path, Withheld: m.Withheld, EnvByHand: bundle.SetByHand(m.Env), Replay: bundle.ReplayWithEnv(m.Env, m.Replay), Kind: f.Kind, Check: f.Check, Message: f.Message,
		Step: f.Step, Time: time.Duration(f.Time).String(), Site: f.Site, Faults: []ActiveFault{}, Workers: []Goroutine{}, Sources: []Source{}}
	x.EndReport, x.Note = endNote(f)
	ft := f.Time
	for _, e := range b.Timeline {
		to := e.To
		if to < 0 {
			to = 1<<63 - 1
		}
		if e.From <= ft && to >= ft-int64(window) {
			a := ActiveFault{N: e.N, Fault: e.Fault, What: e.What, Target: e.Target, From: time.Duration(e.From).String(), To: "still"}
			a.Call = e.Call
			if e.To >= 0 && e.To <= ft {
				a.To = time.Duration(e.To).String()
			}
			x.Faults = append(x.Faults, a)
		}
	}
	// The goroutines involved: the ones a stuck failure names, the one
	// that took the failing step, then the others that logged in the last
	// events before it.
	fi := failureIndex(b.Events)
	type gkey struct{ name, where string }
	var order []gkey
	why := map[gkey]string{}
	note := func(e bundle.Event, w string) {
		if e.Goroutine == "" {
			return
		}
		k := gkey{e.Goroutine, where(e)}
		if _, ok := why[k]; !ok {
			order = append(order, k)
			why[k] = w
		}
	}
	// A task ("host/name#id") as an event: its last one, for its process,
	// if it logged.
	taskEvent := func(task string) bundle.Event {
		host, name := bundle.SplitTask(task)
		for i := fi - 1; i >= 0; i-- {
			if ev := b.Events[i]; ev.Goroutine == name && (host == "" || ev.Host == host) {
				return ev
			}
		}
		return bundle.Event{Goroutine: name, Host: host}
	}
	tookStep := "took the failing step"
	if x.EndReport {
		tookStep = "took the last step, where the " + noteOwner(f.Kind) + " ran"
	}
	for _, s := range f.Stuck {
		note(taskEvent(s.Task), "stuck: "+s.On)
	}
	if f.Task != "" {
		note(taskEvent(f.Task), tookStep)
	}
	for i := fi - 1; i >= 0 && i >= fi-50; i-- {
		e := b.Events[i]
		if e.Step == f.Step && e.Kind != "check" {
			note(e, tookStep)
		}
	}
	for i := fi - 1; i >= 0 && i >= fi-20; i-- {
		note(b.Events[i], "logged just before the failure")
	}
	for _, k := range order {
		var mine []int
		for i := 0; i < fi; i++ {
			if e := b.Events[i]; e.Goroutine == k.name && where(e) == k.where {
				mine = append(mine, i)
			}
		}
		recent := lastEvents(b.Events, mine, last)
		x.Workers = append(x.Workers, Goroutine{Name: k.name, Where: k.where, Why: why[k], Recent: recent})
	}
	var involved []string // the goroutines involved, by name, most first
	for _, g := range x.Workers {
		involved = append(involved, g.Name)
	}
	x.NoLinks = b.Links == nil
	x.Sources, x.MoreSources = sources(b.Stacks, f.Site, f.Resumed, f.ResumedAt, involved)
	if x.EndReport {
		x.Sources, x.MoreSources = endSources(b, f.Kind, f.Site, f.Message)
	}
	for i := range x.Workers {
		g := &x.Workers[i]
		if task, step := lastTask(b, g.Name, g.Where, f.Step); task != "" {
			g.Task = task
			g.Waker = wakerFromSteps(b.Steps, task, step)
			if g.Waker != nil {
				g.Waker.Cause = bundle.CauseFor(b.Links, task, g.Waker.Step, step)
			}
		}
	}
	return x
}

// endNote is whether the failure is reported when the run ends, and the
// sentence that says so.
func endNote(f bundle.Failure) (bool, string) {
	what, ok := endReport(f.Kind)
	if !ok {
		return false, ""
	}
	return true, fmt.Sprintf("%s (at step %d); the failing step is the %s's, not the cause's", what, f.Step, noteOwner(f.Kind))
}

// lastTask is the task ("host/name#id") of the latest step at or before
// step that a goroutine of that name took on that host or process, and
// the step ("" if the bundle has no step list or no such step).
func lastTask(b *bundle.Bundle, name, where string, step uint64) (string, uint64) {
	for k := min(step, uint64(len(b.Steps))); k >= 1; k-- {
		task := b.Steps[k-1].Goroutine
		host, n := bundle.SplitTask(task)
		if n == name && (host == "" || host == where || strings.HasPrefix(where, host)) {
			return task, k
		}
	}
	return "", 0
}

// wakerFromSteps is who woke task for the step here, read from the step
// list: the goroutine of the step before the record that lists it as
// woken (or a timer or callback after that step), and the object that
// goroutine handed off at. nil when the list can't say.
func wakerFromSteps(steps []bundle.Step, task string, here uint64) *bundle.AtWake {
	s, ok := moment.LastWake(steps, task, here)
	if !ok {
		return nil
	}
	// WakeFromSteps words it as the replay does when the record has WokeHow
	// (task, spawn, timer, spinner, callback); an earlier bundle hedges.
	a := bundle.WakeFromSteps(steps, int(s), task)
	w := &a
	if s < uint64(len(steps)) {
		w.Via = steps[s].On
	}
	return w
}

func where(e bundle.Event) string {
	if e.Process != "" {
		return e.Process
	}
	return e.Host
}

// frame is one frame of a Go stack.
type frame struct{ fn, at string }

// frames parses a Go stack's frames ("pkg.Func(...)" then "\tfile:line
// +0x..").
func frames(stack string) []frame {
	var out []frame
	lines := strings.Split(stack, "\n")
	for i := 0; i+1 < len(lines); i++ {
		next := lines[i+1]
		if !strings.HasPrefix(next, "\t") || strings.HasPrefix(lines[i], "\t") || lines[i] == "" || strings.HasPrefix(lines[i], "created by ") {
			continue
		}
		fn := lines[i]
		if j := strings.LastIndex(fn, "("); j > 0 {
			fn = fn[:j]
		}
		at := strings.TrimSpace(next)
		if j := strings.LastIndex(at, " +0x"); j > 0 {
			at = at[:j]
		}
		out = append(out, frame{fn, at})
		i++
	}
	return out
}

// kitPackages are go-dst-kit's own packages: not the user's code.
var kitPackages = []string{"dst", "dsttest", "sim", "device", "fault", "internal", "realworld", "integration", "dstlint", "cmd"}

// user reports whether a frame is the user's code: a test file, or a
// package that is neither the standard library nor the kit's.
func user(fr frame) bool {
	file := fr.at
	if i := strings.LastIndex(file, ":"); i > 0 {
		file = file[:i]
	}
	if strings.HasSuffix(file, "_test.go") {
		return true
	}
	fn := fr.fn
	slash := strings.LastIndex(fn, "/")
	pkg := fn
	if dot := strings.Index(fn[slash+1:], "."); dot >= 0 {
		pkg = fn[:slash+1+dot]
	}
	first, _, _ := strings.Cut(pkg, "/")
	if !strings.Contains(first, ".") { // the standard library, the runtime
		return false
	}
	if rest, ok := strings.CutPrefix(pkg, "github.com/prince776/go-dst-kit/"); ok {
		top, _, _ := strings.Cut(rest, "/")
		return !slices.Contains(kitPackages, top)
	}
	return pkg != "github.com/prince776/go-dst-kit"
}

// maxSources is how many places to look at explain lists.
const maxSources = 5

// sources ranks the places to look at: the failing goroutine's own user
// frames, innermost first (a panic's, a Fail's); the code the failing
// step ran (from where its goroutine resumed, to its next World call);
// the failed check's definition; then where each goroutine involved in
// the failure waits (its innermost user frame), most involved first
// (involved: their names, as the events give them: their start
// functions). It keeps the first maxSources, and says how many waits it
// dropped.
func sources(stacks, site, resumed, resumedAt string, involved []string) ([]Source, int) {
	out := []Source{}
	seen := map[string]bool{}
	add := func(s Source) {
		if !seen[s.At] {
			seen[s.At] = true
			out = append(out, s)
		}
	}
	failing, rest := section(stacks, "== the failing goroutine"), section(stacks, "== every goroutine")
	// The failing goroutine's frames up to the runner's: what called the
	// runner (the test function) isn't where the bug is.
	for _, fr := range frames(failing) {
		if runnerFrame(fr.fn) {
			break
		}
		if user(fr) {
			add(Source{At: fr.at, Func: fr.fn, Why: "on the failing goroutine's stack"})
		}
	}
	if fn, line, ok := cutLine(resumed); ok {
		at := resumed
		if file := fileOf(stacks, fn); file != "" { // its file, from a frame of the same function
			at = file + ":" + line
		}
		if resumedAt != "" { // the bundle's own record of it
			at = resumedAt
		}
		if user(frame{fn: fn, at: at}) {
			add(Source{At: at, Func: fn, Why: "the failing step ran from here (to its goroutine's next World call)"})
		}
	}
	if site != "" {
		add(Source{At: site, Why: "the check that failed"})
	}
	// Each goroutine's wait (its innermost user frame), by its name: its
	// task's, which its header gives ("goroutine 7 [select]: task
	// kv/kv.main#3"), else its start function (its outermost user frame).
	waits := map[string][]Source{}
	for _, g := range strings.Split(rest, "\n\ngoroutine ") {
		head, _, _ := strings.Cut(g, "\n")
		_, task, labeled := strings.Cut(head, "]: task ")
		var inner, start *frame
		for _, fr := range frames(g) {
			if outerFrame(fr.fn) {
				inner = nil
				break // the runner's own goroutine (or the test's): not one of the system's
			}
			if user(fr) {
				if inner == nil {
					inner = &fr
				}
				start = &fr
			}
		}
		if inner != nil {
			name := shortFunc(start.fn)
			if labeled {
				_, name = bundle.SplitTask(task)
			}
			waits[name] = append(waits[name], Source{At: inner.at, Func: inner.fn, Why: "where " + name + " waits"})
		}
	}
	var dropped int
	for _, name := range involved {
		for _, s := range waits[name] {
			if len(out) >= maxSources {
				if !seen[s.At] {
					seen[s.At] = true
					dropped++
				}
				continue
			}
			add(s)
		}
	}
	if len(out) > maxSources { // the failing goroutine's own frames alone
		out = out[:maxSources]
	}
	return out, dropped
}

// shortFunc is a function's name as a goroutine's is: its package's last
// path element and the name ("lease.(*Store).Serve.func1").
func shortFunc(fn string) string {
	if i := strings.LastIndex(fn, "/"); i >= 0 {
		return fn[i+1:]
	}
	return fn
}

// cutLine splits "pkg.func:line".
func cutLine(site string) (fn, line string, ok bool) {
	i := strings.LastIndex(site, ":")
	if i < 0 {
		return "", "", false
	}
	return site[:i], site[i+1:], true
}

// fileOf is the file of a frame of function fn in stacks ("" if none).
func fileOf(stacks, fn string) string {
	for _, fr := range frames(stacks) {
		if fr.fn == fn {
			file, _, _ := cutLine(fr.at)
			return file
		}
	}
	return ""
}

// outerFrame reports whether fn runs simulations (the sweep, the test
// harness): a goroutine that reaches it before any user frame isn't one
// of the simulated system's.
func outerFrame(fn string) bool {
	return strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/dsttest.runPath") ||
		strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/dsttest.Run(") ||
		strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/internal/simworld.(*Sim).Run") ||
		strings.HasPrefix(fn, "testing.")
}

// runnerFrame reports whether fn is the runner's machinery (the
// scheduler, the simulation, the sweep): the bottom of a simulated
// goroutine's stack, or the runner's own goroutine.
func runnerFrame(fn string) bool {
	for _, p := range []string{"internal/sched.", "internal/simworld.", "dsttest.runPath", "dsttest.Run("} {
		if strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/"+p) {
			return true
		}
	}
	return false
}

// section is the part of stacks.txt from the line starting with head to
// the next section ("" if none).
func section(stacks, head string) string {
	i := strings.Index(stacks, head)
	if i < 0 {
		return ""
	}
	s := stacks[i:]
	s = s[strings.Index(s, "\n")+1:]
	if j := strings.Index(s, "\n== "); j >= 0 {
		s = s[:j]
	}
	return s
}

func writeExplanation(out io.Writer, x Explanation) {
	if x.Moment != "" {
		writeCluster(out, x)
		return
	}
	check := x.Kind
	if x.Check != "" {
		check += " " + fmt.Sprintf("%q", x.Check)
	}
	msg, moments, cutDown := cutHistory(x.Message, 4)
	fmt.Fprintf(out, "%s %s failed: %s\n  %s\n  at step %d, %s simulated\n", x.Test, x.Path, check, strings.ReplaceAll(msg, "\n", "\n  "), x.Step, x.Time)
	if cutDown {
		fmt.Fprintf(out, "  (the history is cut to the operations around the violation; the whole report: dst explain -json %s, its \"message\")\n", dirOf(x))
		if len(moments) > 0 {
			fmt.Fprintf(out, "  the violating operation's times as moments: %s (dst explain %s %s)\n", strings.Join(moments, ", "), dirOf(x), moments[0])
		}
	}
	if x.Note != "" {
		fmt.Fprintf(out, "  %s\n", x.Note)
	}
	if x.Site != "" {
		fmt.Fprintf(out, "  the check: %s\n", x.Site)
	}
	fmt.Fprintf(out, "  replay: %s\n", x.Replay)
	for _, s := range []string{bundle.GiveAgain(x.Withheld), x.EnvByHand} {
		if s != "" {
			fmt.Fprintf(out, "    %s\n", s)
		}
	}
	fmt.Fprintf(out, "\nfaults active around it:\n")
	if len(x.Faults) == 0 {
		fmt.Fprintln(out, "  none")
	}
	for _, f := range groupFaults(x.Faults) {
		fmt.Fprintf(out, "  %s %s from %s to %s%s\n", f.What, f.Targets, f.From, f.To, faultBy(f.ActiveFault))
	}
	fmt.Fprintf(out, "\ngoroutines involved:\n")
	for _, g := range x.Workers {
		fmt.Fprintf(out, "  %s on %s: %s\n", g.Name, g.Where, g.Why)
		if g.Waker != nil {
			fmt.Fprintf(out, "    %s\n", wakerText(*g.Waker))
		}
		for _, e := range g.Recent {
			fmt.Fprintf(out, "    %s\n", recentLine(e))
		}
	}
	if readFromSteps(x.Workers) {
		fmt.Fprintf(out, "\n(this bundle's step list was written before it recorded how each goroutine was woken, so a wake above may be a timer's or a callback's right after the step: rewrite the bundle with this kit, or `dst explain DIR STEP` replays the run to a step and says which)\n")
	}
	fmt.Fprintf(out, "\nlook first:\n")
	if len(x.Sources) == 0 && x.EndReport {
		fmt.Fprintln(out, "  (the failure's own message names no place in your code)")
	} else if len(x.Sources) == 0 {
		fmt.Fprintln(out, "  (no user frames in the bundle's stacks)")
	}
	for i, s := range x.Sources {
		fn := ""
		if s.Func != "" {
			fn = "  " + shortFunc(s.Func)
		}
		fmt.Fprintf(out, "  %d. %s%s  (%s)\n", i+1, s.At, fn, s.Why)
	}
	if x.MoreSources > 0 {
		fmt.Fprintf(out, "  (and where %d more involved goroutines wait: stacks.txt)\n", x.MoreSources)
	}
}

// wokenByCallback says a goroutine was last woken by a callback or a
// timer (what the I/O links would have named).
func wokenByCallback(gs []Goroutine) bool {
	for _, g := range gs {
		if g.Waker != nil && (g.Waker.How == "callback" || g.Waker.How == "timer") {
			return true
		}
	}
	return false
}

// readFromSteps says some goroutine's waker was read from the step list
// alone (how "step": its goroutine, or a timer or callback right after
// it), which the replay words more exactly.
func readFromSteps(gs []Goroutine) bool {
	for _, g := range gs {
		if g.Waker != nil && g.Waker.How == "step" && g.Waker.Cause == nil {
			return true
		}
	}
	return false
}

// wakerText says how a goroutine last became runnable.
func wakerText(w bundle.AtWake) string { return w.Text() }

// explainAt is explain for the moment m: the cluster at the start of its
// step, replayed on the test binary kept in the bundle's directory.
func explainAt(b *bundle.Bundle, bundleDir, modDir, m string, last int, note io.Writer) (Explanation, error) {
	return explainAtCtx(context.Background(), b, bundleDir, modDir, m, last, note)
}

// explainAtCtx is explainAt that stops when ctx is done.
func explainAtCtx(ctx context.Context, b *bundle.Bundle, bundleDir, modDir, m string, last int, note io.Writer) (Explanation, error) {
	r, err := moment.Resolve(b, m, 0)
	if err != nil {
		return Explanation{}, err
	}
	if err := checkEnv(b.Manifest, "dst explain "+filepath.Clean(bundleDir)+" "+quoteIf(m)); err != nil {
		return Explanation{}, err
	}
	at, err := capture(ctx, b, bundleDir, modDir, r.Step, note)
	if err != nil {
		return Explanation{}, err
	}
	f := b.Manifest.Failure
	x := Explanation{Test: b.Manifest.Test, Path: b.Manifest.Path, Withheld: b.Manifest.Withheld, EnvByHand: bundle.SetByHand(b.Manifest.Env), Replay: bundle.ReplayWithEnv(b.Manifest.Env, b.Manifest.Replay), Kind: f.Kind, Check: f.Check, Message: f.Message,
		Step: at.Step, Time: time.Duration(at.Time).String(), Site: f.Site, Faults: []ActiveFault{}, Workers: []Goroutine{}, Sources: []Source{},
		EnvNote: momentEnvNote(b.Manifest, r.Step), Moment: m, MomentIs: r.How, MomentAfter: r.After, MomentEvent: r.Event, Next: at.Next, Components: at.Components, Watches: at.Watches,
		FailStep: f.Step, FailTime: time.Duration(f.Time).String(), dir: bundleDir}
	x.Watches = watchesAt(b, at.Watches, at.Step)
	x.EndReport, x.Note = endNote(f)
	for _, e := range at.Faults {
		a := ActiveFault{N: e.N, Fault: e.Fault, What: e.What, Target: e.Target, From: time.Duration(e.From).String(), To: "still"}
		a.Call = e.Call
		x.Faults = append(x.Faults, a)
	}
	for _, g := range at.Goroutines {
		w := g.Waker
		where := g.Host
		if g.Process != "" {
			where = g.Process
		}
		w.Cause = bundle.CauseFor(b.Links, g.Task, w.Step, at.Step)
		host, name := bundle.SplitTask(g.Task)
		var recent []bundle.Event
		for i := len(b.Events) - 1; i >= 0 && len(recent) < last; i-- {
			if e := b.Events[i]; e.Step < at.Step && e.Goroutine == name && (host == "" || e.Host == host || e.Process == host) {
				recent = append(recent, e)
			}
		}
		slices.Reverse(recent)
		x.Workers = append(x.Workers, Goroutine{Name: name, Where: where, Why: g.State, Recent: recent, Task: g.Task, State: g.State, Waits: g.Waits, On: g.On, Waker: &w, Stack: shortSites(g.Stack), StackFull: g.Stack})
	}
	x.NoLinks = b.Links == nil
	return x, nil
}

// shortSites is a stack's frames as sites a person reads (see
// bundle.ShortSites).
func shortSites(frames []string) []string { return bundle.ShortSites(frames) }

// shortTask drops a task's host when it is the one the group's first has.
func shortTask(task, first string) string {
	h, _, _ := strings.Cut(task, "/")
	h0, _, _ := strings.Cut(first, "/")
	if strings.Contains(task, "/") && h == h0 {
		return task[len(h)+1:]
	}
	return task
}

// stateText is what a goroutine in the cluster is doing, as one phrase
// (with the object it waits on, if withOn).
func stateText(g Goroutine, withOn bool) string {
	switch {
	case g.State == "next":
		return "runs this step"
	case g.State == "runnable":
		return "woken, waits for its turn"
	}
	wait := g.Waits
	if wait == "" {
		wait = g.State
	}
	if g.On != "" && withOn {
		wait += " on " + g.On
	}
	return wait
}

// group is goroutines of one host or process in the same state with the
// same wait and stack, printed once, as Go's panic dump does.
type group struct{ members []Goroutine }

func groupGoroutines(gs []Goroutine) []group {
	var out []group
	idx := map[string]int{}
	for _, g := range gs {
		k := g.Where + "\x00" + g.State + "\x00" + stateText(g, false) + "\x00" + strings.Join(g.StackFull, "\x01") + "\x00"
		if i, ok := idx[k]; ok {
			out[i].members = append(out[i].members, g)
			continue
		}
		idx[k] = len(out)
		out = append(out, group{[]Goroutine{g}})
	}
	return out
}

// moment's header: what the state shown is relative to.
func momentHeader(x Explanation) string {
	if x.MomentAfter {
		return fmt.Sprintf("just after %s", x.MomentIs)
	}
	return fmt.Sprintf("just before %s runs (%s)", x.Next, x.MomentIs)
}

// writeCluster prints the cluster at a moment.
func writeCluster(out io.Writer, x Explanation) {
	fmt.Fprintf(out, "%s %s at step %d, %s simulated\n", x.Test, x.Path, x.Step, x.Time)
	fmt.Fprintf(out, "  %s   [moment: %s]\n", momentHeader(x), x.Moment)
	if x.EnvNote != "" {
		fmt.Fprintf(out, "  %s\n", x.EnvNote)
	}
	if x.MomentAfter {
		fmt.Fprintf(out, "  step %d, which starts here, is taken by %s\n", x.Step, x.Next)
	}
	writeFailureLine(out, x)
	fmt.Fprintf(out, "\nfaults active:\n")
	if len(x.Faults) == 0 {
		fmt.Fprintln(out, "  none")
	}
	for _, f := range groupFaults(x.Faults) {
		fmt.Fprintf(out, "  %s %s since %s%s\n", f.What, f.Targets, f.From, faultBy(f.ActiveFault))
	}
	cur := ""
	for _, grp := range groupGoroutines(x.Workers) {
		g := grp.members[0]
		if g.Where != cur {
			cur = g.Where
			fmt.Fprintf(out, "\n%s:\n", cur)
		}
		names := []string{g.Task}
		for _, m := range grp.members[1:] {
			names = append(names, shortTask(m.Task, g.Task))
		}
		// The object they wait on is one phrase if it is the same one;
		// else it goes with each one's own lines below.
		sameOn := true
		for _, m := range grp.members {
			sameOn = sameOn && m.On == g.On
		}
		state := " [" + g.State + "]"
		if g.State == "next" {
			state = "" // "runs this step" says it
		}
		fmt.Fprintf(out, "  %s%s %s\n", strings.Join(names, ", "), state, stateText(g, sameOn))
		// Wakers are each goroutine's: one line if they read alike.
		var wakes []string
		for _, m := range grp.members {
			if m.Waker != nil {
				wakes = append(wakes, wakerText(*m.Waker))
			}
		}
		switch {
		case len(wakes) > 0 && len(wakes) == len(grp.members) && allSame(wakes):
			fmt.Fprintf(out, "      %s\n", wakes[0])
		default:
			for _, m := range grp.members {
				if m.Waker == nil {
					continue
				}
				if len(grp.members) > 1 {
					on := ""
					if !sameOn && m.On != "" {
						on = " (waits on " + m.On + ")"
					}
					fmt.Fprintf(out, "      %s%s: %s\n", shortTask(m.Task, g.Task), on, wakerText(*m.Waker))
				} else {
					fmt.Fprintf(out, "      %s\n", wakerText(*m.Waker))
				}
			}
		}
		for i, fr := range g.Stack {
			if i >= 3 {
				fmt.Fprintf(out, "      ... %d more frames (-json)\n", len(g.Stack)-i)
				break
			}
			fmt.Fprintf(out, "      %s\n", fr)
		}
	}
	if x.NoLinks && wokenByCallback(x.Workers) {
		fmt.Fprintf(out, "\n(this bundle has no I/O links, so a wake by the network or a disk is only \"a callback of X\": `dst replay` writes a new bundle that has them)\n")
	}
	if len(x.Components) > 0 {
		fmt.Fprintf(out, "\ncomponents:\n")
		for _, c := range x.Components {
			fmt.Fprintf(out, "  %s\n", c)
		}
	}
	if len(x.Watches) > 0 {
		fmt.Fprintf(out, "\nwatches:\n")
		keys := make([]string, 0, len(x.Watches))
		for k := range x.Watches {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(out, "  %s = %s\n", k, x.Watches[k])
		}
	}
}

// writeFailureLine says what the run's failure is at a moment: its first
// line only (adopters' checks print a whole state, which at a moment long
// before the failure is not this moment's), where it happens, and where
// the rest is.
func writeFailureLine(out io.Writer, x Explanation) {
	first, more := firstLine(x.Message)
	label := "the run's failure"
	if x.FailStep > x.Step {
		label = fmt.Sprintf("the run fails later, at step %d (%s)", x.FailStep, x.FailTime)
	}
	fmt.Fprintf(out, "  %s: %s\n", label, first)
	if more {
		fmt.Fprintf(out, "    (the whole message: dst explain -json %s, its \"message\")\n", dirOf(x))
	}
	if x.Note != "" && x.FailStep > x.Step {
		fmt.Fprintf(out, "    (%s)\n", x.Note)
	}
}

func allSame(s []string) bool {
	for _, v := range s {
		if v != s[0] {
			return false
		}
	}
	return true
}

// faultBy is how an active fault's text names what caused it.
func faultBy(f ActiveFault) string {
	switch {
	case f.Fault == "":
		return ""
	case f.Call > 0:
		return fmt.Sprintf(" (%s, call fault %d)", f.Fault, f.Call)
	case f.N > 0:
		return fmt.Sprintf(" (%s, event %d)", f.Fault, f.N)
	}
	return fmt.Sprintf(" (%s)", f.Fault)
}
