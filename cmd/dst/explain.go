package main

import (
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
	Test    string        `json:"test"`
	Path    string        `json:"path"`
	Replay  string        `json:"replay"`
	Kind    string        `json:"kind"`
	Check   string        `json:"check,omitempty"`
	Message string        `json:"message"`
	Step    uint64        `json:"step"`
	Time    string        `json:"time"`
	Site    string        `json:"check_site,omitempty"`
	Faults  []ActiveFault `json:"faults_active"`
	Workers []Goroutine   `json:"goroutines"`
	Sources []Source      `json:"look_first"`
	// MoreSources counts the waits of involved goroutines past the
	// first maxSources places.
	MoreSources int `json:"more_look_first,omitempty"`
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
	MomentAfter bool              `json:"moment_after,omitempty"`
	MomentEvent uint64            `json:"moment_event_step,omitempty"`
	Next        string            `json:"next,omitempty"`
	Components  []string          `json:"components,omitempty"`
	Watches     map[string]string `json:"watches,omitempty"`
}

// ActiveFault is a fault active in the window before the failure.
type ActiveFault struct {
	N      int    `json:"n,omitempty"`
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
	x := Explanation{Test: m.Test, Path: m.Path, Replay: m.Replay, Kind: f.Kind, Check: f.Check, Message: f.Message,
		Step: f.Step, Time: time.Duration(f.Time).String(), Site: f.Site, Faults: []ActiveFault{}, Workers: []Goroutine{}, Sources: []Source{}}
	ft := f.Time
	for _, e := range b.Timeline {
		to := e.To
		if to < 0 {
			to = 1<<63 - 1
		}
		if e.From <= ft && to >= ft-int64(window) {
			a := ActiveFault{N: e.N, Fault: e.Fault, What: e.What, Target: e.Target, From: time.Duration(e.From).String(), To: "still"}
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
	for _, s := range f.Stuck {
		note(taskEvent(s.Task), "stuck: "+s.On)
	}
	if f.Task != "" {
		note(taskEvent(f.Task), "took the failing step")
	}
	for i := fi - 1; i >= 0 && i >= fi-50; i-- {
		e := b.Events[i]
		if e.Step == f.Step && e.Kind != "check" {
			note(e, "took the failing step")
		}
	}
	for i := fi - 1; i >= 0 && i >= fi-20; i-- {
		note(b.Events[i], "logged just before the failure")
	}
	for _, k := range order {
		var recent []bundle.Event
		for i := fi - 1; i >= 0 && len(recent) < last; i-- {
			if e := b.Events[i]; e.Goroutine == k.name && where(e) == k.where {
				recent = append(recent, e)
			}
		}
		slices.Reverse(recent)
		x.Workers = append(x.Workers, Goroutine{Name: k.name, Where: k.where, Why: why[k], Recent: recent})
	}
	var involved []string // the goroutines involved, by name, most first
	for _, g := range x.Workers {
		involved = append(involved, g.Name)
	}
	x.Sources, x.MoreSources = sources(b.Stacks, f.Site, f.Resumed, f.ResumedAt, involved)
	for i := range x.Workers {
		g := &x.Workers[i]
		if task, step := lastTask(b, g.Name, g.Where, f.Step); task != "" {
			g.Task = task
			g.Waker = wakerFromSteps(b.Steps, task, step)
		}
	}
	return x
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
	w := &bundle.AtWake{Step: s, How: "step", By: steps[s-1].Goroutine}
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
	fmt.Fprintf(out, "%s %s failed: %s\n  %s\n  at step %d, %s simulated\n", x.Test, x.Path, check, x.Message, x.Step, x.Time)
	if x.Site != "" {
		fmt.Fprintf(out, "  the check: %s\n", x.Site)
	}
	fmt.Fprintf(out, "  replay: %s\n", x.Replay)
	fmt.Fprintf(out, "\nfaults active around it:\n")
	if len(x.Faults) == 0 {
		fmt.Fprintln(out, "  none")
	}
	for _, f := range x.Faults {
		by := ""
		if f.Fault != "" {
			by = fmt.Sprintf(" (%s, event %d)", f.Fault, f.N)
		}
		fmt.Fprintf(out, "  %s %s from %s to %s%s\n", f.What, f.Target, f.From, f.To, by)
	}
	fmt.Fprintf(out, "\ngoroutines involved:\n")
	for _, g := range x.Workers {
		fmt.Fprintf(out, "  %s on %s: %s\n", g.Name, g.Where, g.Why)
		if g.Waker != nil {
			fmt.Fprintf(out, "    %s\n", wakerText(*g.Waker))
		}
		for _, e := range g.Recent {
			fmt.Fprintf(out, "    %s\n", line(e))
		}
	}
	fmt.Fprintf(out, "\nlook first:\n")
	if len(x.Sources) == 0 {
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

// wakerText says how a goroutine last became runnable.
func wakerText(w bundle.AtWake) string {
	via := ""
	if w.Via != "" {
		via = " on " + w.Via
	}
	switch w.How {
	case "":
		return "(its waker isn't recorded)"
	case "step":
		return fmt.Sprintf("last woken by the step %d of %s%s (or a timer or callback right after it)", w.Step, w.By, via)
	case "task":
		return fmt.Sprintf("last woken at step %d by %s%s", w.Step, w.By, via)
	case "spawn":
		if w.By == "" {
			return fmt.Sprintf("started at step %d", w.Step)
		}
		return fmt.Sprintf("started at step %d by %s", w.Step, w.By)
	case "timer":
		return fmt.Sprintf("last woken by its own Sleep timer, armed at step %d, after step %d", w.ArmedAt, w.Step)
	case "spinner":
		return fmt.Sprintf("last woken after step %d: it was spinning, waiting for another goroutine to make progress", w.Step)
	}
	// A callback: a timer or a device's delivery or completion (the
	// World layer can't tell which), set by the owner's incarnation.
	by := "a callback"
	if w.Owner != "" {
		by = "a callback of " + w.Owner
	}
	from := ""
	if w.Via != "" {
		from = " from its wait on " + w.Via
	}
	return fmt.Sprintf("last woken%s by %s (a timer or a device's delivery or completion) after step %d", from, by, w.Step)
}

// explainAt is explain for the moment m: the cluster at the start of its
// step, replayed on the test binary kept in the bundle's directory.
func explainAt(b *bundle.Bundle, bundleDir, modDir, m string, last int, note io.Writer) (Explanation, error) {
	r, err := moment.Resolve(b, m, 0)
	if err != nil {
		return Explanation{}, err
	}
	at, err := capture(b, bundleDir, modDir, r.Step, note)
	if err != nil {
		return Explanation{}, err
	}
	f := b.Manifest.Failure
	x := Explanation{Test: b.Manifest.Test, Path: b.Manifest.Path, Replay: b.Manifest.Replay, Kind: f.Kind, Check: f.Check, Message: f.Message,
		Step: at.Step, Time: time.Duration(at.Time).String(), Site: f.Site, Faults: []ActiveFault{}, Workers: []Goroutine{}, Sources: []Source{},
		Moment: m, MomentIs: r.How, MomentAfter: r.After, MomentEvent: r.Event, Next: at.Next, Components: at.Components, Watches: at.Watches}
	for _, e := range at.Faults {
		x.Faults = append(x.Faults, ActiveFault{N: e.N, Fault: e.Fault, What: e.What, Target: e.Target, From: time.Duration(e.From).String(), To: "still"})
	}
	for _, g := range at.Goroutines {
		w := g.Waker
		where := g.Host
		if g.Process != "" {
			where = g.Process
		}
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
	return x, nil
}

// shortSites is a stack's frames as sites a person reads: the package's
// last path element, the function and the file's base name and line
// ("ch2.(*Client).try (kv.go:130)").
func shortSites(frames []string) []string {
	var out []string
	for _, f := range frames {
		fn, loc, ok := strings.Cut(f, " (")
		if !ok {
			out = append(out, f)
			continue
		}
		loc = strings.TrimSuffix(loc, ")")
		out = append(out, shortFunc(fn)+" ("+filepath.Base(loc)+")")
	}
	return out
}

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
	if x.MomentAfter {
		fmt.Fprintf(out, "  step %d, which starts here, is taken by %s\n", x.Step, x.Next)
	}
	fmt.Fprintf(out, "  the run's failure: %s\n", x.Message)
	fmt.Fprintf(out, "\nfaults active:\n")
	if len(x.Faults) == 0 {
		fmt.Fprintln(out, "  none")
	}
	for _, f := range x.Faults {
		by := ""
		if f.Fault != "" {
			by = fmt.Sprintf(" (%s, event %d)", f.Fault, f.N)
		}
		fmt.Fprintf(out, "  %s %s since %s%s\n", f.What, f.Target, f.From, by)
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
		fmt.Fprintf(out, "  %s [%s] %s\n", strings.Join(names, ", "), g.State, stateText(g, sameOn))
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

func allSame(s []string) bool {
	for _, v := range s {
		if v != s[0] {
			return false
		}
	}
	return true
}
