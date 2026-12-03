package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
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
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	x := explain(b, *window, *last)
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
	return x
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
var kitPackages = []string{"dst", "dsttest", "sim", "device", "fault", "faults", "internal", "realworld", "check", "dsthttp", "dstgrpc", "contrib", "dstlint", "experimental", "cmd"}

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
