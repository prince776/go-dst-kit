// Package moment resolves a moment, a way to name a point in a run (see
// site/guides/time-travel.md), to the step of the run it names. It reads
// only what a failure bundle holds, its events and its step list, so
// nothing replays to resolve one.
//
// A moment is
//
//	fail                 the failing step (the default)
//	4812                 step 4812
//	t=12.4ms             the first step at or after that simulated time
//	fault 4              just after fault event 4 fired
//	fault c2             just after call fault 2 (a per-call fault's 2nd firing) fired
//	log "applied"        just after the first log line containing it (#2: the second)
//	mark "elected"       just after the first time the marker was reached (#2...)
//	watch total          just after the first change of a watch (#2...)
//	prev G, next G       just before the step before (after) the current one that G took
//	waker                just before the call that woke the current one's goroutine: the
//	                     other side's Write, Close, send or Dial when the bundle's links
//	                     name it (on another host), else the step that woke it
//	wake-step            just before the step after which the current one's goroutine
//	                     became runnable: the scheduler's answer, whatever the links
//	                     say. That step's goroutine, or a timer or callback that ran
//	                     right after it, made it runnable (woken is the same moment)
//	-1, +3               steps before and after the current one
//
// and any of them may be followed by an offset after a space ("fault 4
// +1", "fail -2"). "Current" is the step passed as here: the failing
// step when a moment stands alone. Steps are the scheduler's, counted
// from 1, as the events' and the step list's are.
//
// A moment is either just after an event (a fault, a log line, a marker,
// a watch's change) or just before a step runs. An event moment resolves
// to the start of the step after the one the event happened in
// (Resolved.After): the cluster with the fault in effect, the line
// written, the value changed. The others resolve to the start of a step,
// which a goroutine named runs, so the debugger can watch it do it.
//
// Verified:
//
//   - [moment-names-its-step] Each kind of moment resolves to the step
//     the bundle's own record of it gives: the step after the event's, for
//     an event (just after it); the step list's time, goroutine, or
//     wake-up, for the rest (just before it). Relative moments compose
//     with the step they start from.
//
//   - [moment-quoted-goroutine] prev and next take a goroutine's name
//     in quotes as they take it without (a name with a space, such as a
//     service's "serve get", needs them in no other moment's form).
//
//   - [moment-never-guesses] An unknown moment, an ambiguous one (a
//     goroutine name several goroutines have), one the bundle can't
//     resolve (an event it doesn't hold), or one outside the run is an
//     *Error that lists what was close, never a nearby step.
//
//   - [moment-last-step] An event in the run's last step has no step after
//     it: its moment resolves to the start of that step, says so in How,
//     and every command that takes a moment takes it; a step beyond the
//     run is still an error.
//
//   - [waker-crosses-hosts] "waker" at the step a goroutine's network call
//     returned in, when the bundle's links name the other side's call
//     (certain or probably), is the step that call began in: a step of
//     another goroutine, usually on another host. "wake-step" is the
//     scheduler's own answer, and a link the kit isn't sure of is never
//     followed.
//
// Depends on: internal/bundle
package moment

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// Error is a moment that doesn't resolve, with what was close to it.
type Error struct {
	Moment     string
	Msg        string
	Candidates []string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("moment %q: %s", e.Moment, e.Msg)
	if len(e.Candidates) > 0 {
		if strings.HasSuffix(e.Msg, ":") { // the message introduces the list itself
			s += "\n  " + strings.Join(e.Candidates, "\n  ")
		} else {
			s += "; close:\n  " + strings.Join(e.Candidates, "\n  ")
		}
	}
	return s
}

// Resolved is a moment's step, and how it was found.
type Resolved struct {
	// Step is the step whose start the moment is.
	Step uint64
	// How says what the moment named and how it was found. For an
	// event, it reads after "just after": "fault event 4 (link.reset
	// kv-test) fired in step 8940".
	How string
	// After is true for an event moment: Step is the one after the step
	// the event happened in (Event), so the state shown has the event in
	// effect. False: the state is just before Step runs.
	After bool
	// Event is the step the event happened in (0: not an event moment).
	Event uint64
}

var offsetRe = regexp.MustCompile(`^(.*\S)\s+([+-]\d+)$|^(fail)([+-]\d+)$`)

// Resolve resolves the moment m in b, relative to the step here (0: the
// failing step).
func Resolve(b *bundle.Bundle, m string, here uint64) (Resolved, error) {
	orig := m
	m = strings.TrimSpace(m)
	if here == 0 {
		here = b.Manifest.Failure.Step
	}
	total := total(b)
	fail := func(msg string, cands ...string) (Resolved, error) {
		return Resolved{}, &Error{Moment: orig, Msg: msg, Candidates: cands}
	}
	off := int64(0)
	if g := offsetRe.FindStringSubmatch(m); g != nil {
		base, o := g[1], g[2]
		if g[3] != "" {
			base, o = g[3], g[4]
		}
		n, _ := strconv.ParseInt(o, 10, 64)
		m, off = base, n
	}
	r, err := resolveBase(b, m, here, fail)
	if err != nil {
		return r, err
	}
	if off != 0 {
		r.Step = uint64(int64(r.Step) + off)
		r.How += fmt.Sprintf(", %+d steps", off)
		r.After, r.Event = false, 0 // moved off the event: just before a step
	}
	if r.Event != 0 && r.Step == total+1 {
		// The event is in the run's last step: no step follows it, so the
		// nearest state is the start of that step (the event not yet in
		// effect), and the answer says so ([moment-last-step]).
		r.Step, r.After = total, false
		r.How += fmt.Sprintf("; the run ends in this step, so this is its start (step %d), before the event", total)
	}
	if r.Step < 1 || r.Step > total {
		return fail(fmt.Sprintf("step %d is outside the run (steps 1 to %d)", int64(r.Step), total))
	}
	return r, nil
}

func total(b *bundle.Bundle) uint64 {
	if n := uint64(len(b.Steps)); n > 0 {
		return n
	}
	return b.Manifest.Steps
}

type failFn func(msg string, cands ...string) (Resolved, error)

func resolveBase(b *bundle.Bundle, m string, here uint64, fail failFn) (Resolved, error) {
	verb, arg, _ := strings.Cut(m, " ")
	arg = strings.TrimSpace(arg)
	switch {
	case m == "" || m == "fail":
		return before(b.Manifest.Failure.Step, "the failing step"), nil
	case m[0] == '+' || m[0] == '-':
		n, err := strconv.ParseInt(m, 10, 64)
		if err != nil {
			return fail("not a step offset")
		}
		unit := "steps"
		if n == 1 || n == -1 {
			unit = "step"
		}
		return before(uint64(int64(here)+n), fmt.Sprintf("%+d %s from step %d", n, unit, here)), nil
	case m[0] >= '0' && m[0] <= '9':
		n, err := strconv.ParseUint(m, 10, 64)
		if err != nil {
			return fail("not a step number")
		}
		return before(n, "step "+m), nil
	case strings.HasPrefix(m, "t="):
		d, err := time.ParseDuration(m[2:])
		if err != nil {
			return fail("not a duration: " + err.Error())
		}
		if d < 0 {
			return fail("a simulated time can't be negative (the run starts at t=0)")
		}
		if len(b.Steps) == 0 {
			return fail("the bundle has no step list (written before dst-bundle/2.1): rewrite it with this kit")
		}
		for i, s := range b.Steps {
			if time.Duration(s.Time) >= d {
				return before(uint64(i+1), fmt.Sprintf("the first step at or after %v (its time is %v)", d, time.Duration(s.Time))), nil
			}
		}
		last := b.Steps[len(b.Steps)-1]
		return fail(fmt.Sprintf("the run's last step is at %v", time.Duration(last.Time)))
	case verb == "fault":
		return faultMoment(b, arg, fail)
	case verb == "log":
		return logMoment(b, arg, fail)
	case verb == "mark":
		return namedMoment(b, "mark", "marker", arg, fail)
	case verb == "watch":
		return namedMoment(b, "watch", "watch", arg, fail)
	case verb == "prev" || verb == "next":
		return goroutineMoment(b, verb, arg, here, fail)
	case m == "waker":
		return wakerMoment(b, here, fail, true)
	case m == "wake-step", m == "woken":
		return wakerMoment(b, here, fail, false)
	}
	return fail("unknown moment; the kinds are fail, a step number, t=DURATION, fault N, fault cN, log \"TEXT\", mark \"NAME\", watch \"NAME\", prev G, next G, waker, wake-step, and +N or -N")
}

var (
	faultRe = regexp.MustCompile(`^inject: fault event (\d+) at `)
	callRe  = regexp.MustCompile(`^inject: call fault (\d+) at [^:]*: (.*)$`)
)

func faultMoment(b *bundle.Bundle, arg string, fail failFn) (Resolved, error) {
	if c, ok := strings.CutPrefix(arg, "c"); ok {
		return callMoment(b, c, fail)
	}
	n, err := strconv.Atoi(arg)
	if err != nil {
		return fail("want a fault event number (fault 4) or a call fault's (fault c2)")
	}
	var have []string
	for _, e := range b.Events {
		if e.Kind != "fault" {
			continue
		}
		if g := faultRe.FindStringSubmatch(e.Msg); g != nil {
			if k, _ := strconv.Atoi(g[1]); k == n {
				return eventAt(e.Step, fmt.Sprintf("fault event %d%s fired in step %d", n, faultName(b, n), e.Step)), nil
			}
			if len(have) < 8 {
				have = append(have, strings.TrimPrefix(e.Msg, "inject: "))
			}
		}
	}
	return fail(fmt.Sprintf("no fault event %d in this run (its fault events are numbered 1 to %d)", n, countFaults(b)), have...)
}

// callMoment is "fault cN": just after call fault N fired (its log line
// "inject: call fault N at T: NAME on COMPONENT"; a dropped one fired
// nothing and names no moment).
func callMoment(b *bundle.Bundle, arg string, fail failFn) (Resolved, error) {
	n, err := strconv.Atoi(arg)
	if err != nil || n < 1 {
		return fail("want a call fault's number (fault c2)")
	}
	var have []string
	count := 0
	for _, e := range b.Events {
		if e.Kind != "fault" {
			continue
		}
		g := callRe.FindStringSubmatch(e.Msg)
		if g == nil || strings.HasSuffix(g[2], ", dropped") {
			continue
		}
		k, _ := strconv.Atoi(g[1])
		count = max(count, k)
		if k == n {
			return eventAt(e.Step, fmt.Sprintf("call fault %d (%s) fired in step %d", n, g[2], e.Step)), nil
		}
		if len(have) < 8 {
			have = append(have, strings.TrimPrefix(e.Msg, "inject: "))
		}
	}
	return fail(fmt.Sprintf("no call fault %d in this run (its call faults are numbered 1 to %d)", n, count), have...)
}

func countFaults(b *bundle.Bundle) int {
	n := 0
	for _, e := range b.Events {
		if g := faultRe.FindStringSubmatch(e.Msg); g != nil {
			if k, _ := strconv.Atoi(g[1]); k > n {
				n = k
			}
		}
	}
	return n
}

// before is the moment just before step runs.
func before(step uint64, how string) Resolved { return Resolved{Step: step, How: how} }

// eventAt is the moment just after an event that happened in step step:
// the start of the next one (an event logged before the first step, the
// main goroutine's spawn, is in step 0).
func eventAt(step uint64, how string) Resolved {
	return Resolved{Step: step + 1, How: how, After: true, Event: step}
}

// faultName is " (link.reset kv-test)": the class and target of fault
// event n, from the bundle's timeline ("" if it holds none).
func faultName(b *bundle.Bundle, n int) string {
	for _, e := range b.Timeline {
		if e.N == n {
			return " (" + FaultLabel(e) + ")"
		}
	}
	return ""
}

// FaultLabel names a fault timeline entry as a person does: its class and
// its target ("link.reset kv-test").
func FaultLabel(e bundle.Entry) string {
	name := e.Fault
	if name == "" {
		name = e.What
	}
	if e.Target == "" {
		return name
	}
	return name + " " + e.Target
}

var nthRe = regexp.MustCompile(`^(.*\S)\s*#(\d+)$`)

// textArg splits `"text" #2`, `text`, or `"text"` into text and its
// occurrence.
func textArg(arg string) (string, int) {
	nth := 1
	if g := nthRe.FindStringSubmatch(arg); g != nil {
		arg = g[1]
		nth, _ = strconv.Atoi(g[2])
	}
	if u, err := strconv.Unquote(arg); err == nil {
		arg = u
	}
	return arg, nth
}

func logMoment(b *bundle.Bundle, arg string, fail failFn) (Resolved, error) {
	text, nth := textArg(arg)
	if text == "" || nth < 1 {
		return fail("want a log line's text (log \"applied\", log \"applied\" #2)")
	}
	k := 0
	var user []string
	for _, e := range b.Events {
		// The program's lines (dst.Logf, h.Logf: kind "user") and the kit's
		// own (kind "fault": "inject: restart kv", the faults' lines), the
		// ones trace prints. Other kinds (scheduler, net, disk) are not log
		// lines.
		if e.Kind != "user" && e.Kind != "fault" {
			continue
		}
		if strings.Contains(e.Msg, text) {
			if k++; k == nth {
				return eventAt(e.Step, fmt.Sprintf("log line %d containing %q written in step %d", nth, text, e.Step)), nil
			}
		}
		if len(user) < 5 {
			user = append(user, fmt.Sprintf("step %d: %s", e.Step, e.Msg))
		}
	}
	if k > 0 {
		return fail(fmt.Sprintf("only %d log lines contain %q", k, text))
	}
	if len(user) == 0 {
		return fail("the run logged no lines (dst.Logf, h.Logf)")
	}
	return fail(fmt.Sprintf("no log line contains %q; the first ones are:", text), user...)
}

// namedMoment is the moment just after the nth event of kind kind (the
// runner's "mark" and "watch" events) whose Attrs["name"] is the one
// given.
func namedMoment(b *bundle.Bundle, kind, what, arg string, fail failFn) (Resolved, error) {
	name, nth := textArg(arg)
	if name != "" && nth < 1 {
		return fail(fmt.Sprintf("%s %q: occurrences count from #1, not #%d", kind, name, nth))
	}
	if name == "" {
		return fail(fmt.Sprintf("want a %s's name (%s \"name\", %s \"name\" #2)", what, kind, kind))
	}
	k := 0
	var names []string
	seen := map[string]bool{}
	for _, e := range b.Events {
		if e.Kind != kind {
			continue
		}
		n := e.Attrs["name"]
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
		if n != name {
			continue
		}
		if k++; k == nth {
			how := fmt.Sprintf("%s %q #%d reached in step %d", what, name, nth, e.Step)
			if kind == "watch" {
				how = fmt.Sprintf("watch %q changed (#%d) in step %d: %s", name, nth, e.Step, strings.TrimPrefix(e.Msg, "watch: "+name+": "))
			}
			return eventAt(e.Step, how), nil
		}
	}
	if k > 0 {
		return fail(fmt.Sprintf("%s %q happened only %d times in this run", what, name, k))
	}
	if len(names) == 0 {
		return fail(fmt.Sprintf("the bundle holds no %s events (a bundle written before this kit recorded them: rewrite it)", what))
	}
	return fail(fmt.Sprintf("no %s is named %q; this run's are:", what, name), firstN(names, 8)...)
}

// matches reports whether a task ("host/name#id") is what g names: all of
// it, or its name without the id, with or without the host.
func matches(task, g string) bool {
	if task == g {
		return true
	}
	name, _, _ := strings.Cut(task, "#")
	if name == g {
		return true
	}
	if _, n, ok := strings.Cut(name, "/"); ok && n == g {
		return true
	}
	if _, n, ok := strings.Cut(task, "/"); ok && n == g {
		return true
	}
	return false
}

func goroutineMoment(b *bundle.Bundle, verb, g string, here uint64, fail failFn) (Resolved, error) {
	// A name with a space may be quoted, as log, mark and watch take theirs.
	if u, err := strconv.Unquote(g); err == nil {
		g = u
	}
	if g == "" {
		return fail("want a goroutine (" + verb + " kv/apply#4)")
	}
	if len(b.Steps) == 0 {
		return fail("the bundle has no step list (written before dst-bundle/2.1): rewrite it with this kit")
	}
	// The tasks g names: an exact match alone, else every task g is the
	// name of.
	set := map[string]bool{}
	exact := false
	for _, s := range b.Steps {
		if s.Goroutine == g {
			exact = true
		}
	}
	var cands []string
	for _, s := range b.Steps {
		if (exact && s.Goroutine == g || !exact && matches(s.Goroutine, g)) && !set[s.Goroutine] {
			set[s.Goroutine] = true
			cands = append(cands, s.Goroutine)
		}
	}
	switch len(set) {
	case 0:
		return fail(fmt.Sprintf("no goroutine of this run is named %q", g), sample(b)...)
	case 1:
	default:
		return fail(fmt.Sprintf("%q names %d goroutines: name one with its #id", g, len(set)), firstN(cands, 8)...)
	}
	n := uint64(len(b.Steps))
	if verb == "prev" {
		for k := min(here, n+1) - 1; k >= 1; k-- {
			if set[b.Steps[k-1].Goroutine] {
				return before(k, fmt.Sprintf("the step before %d that %s took", here, b.Steps[k-1].Goroutine)), nil
			}
		}
		return fail(fmt.Sprintf("%s took no step before step %d", cands[0], here))
	}
	for k := here + 1; k <= n; k++ {
		if set[b.Steps[k-1].Goroutine] {
			return before(k, fmt.Sprintf("the step after %d that %s took", here, b.Steps[k-1].Goroutine)), nil
		}
	}
	return fail(fmt.Sprintf("%s took no step after step %d", cands[0], here))
}

func sample(b *bundle.Bundle) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range b.Steps {
		if !seen[s.Goroutine] {
			seen[s.Goroutine] = true
			if out = append(out, s.Goroutine); len(out) == 8 {
				break
			}
		}
	}
	return out
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// WokenIn reports whether the Woke field of a step record lists task
// (a started one is listed with a "+" before it; bundle.WokeNames reads
// both the field's forms).
func WokenIn(woke, task string) bool {
	for _, w := range bundle.WokeNames(woke) {
		if strings.TrimPrefix(w, "+") == task {
			return true
		}
	}
	return false
}

// Waker is the step whose goroutine (or a timer or callback right after
// it) made task runnable for the step here: the nearest step at or before
// here whose record lists the task as woken, minus one. ok is false, and
// why says so, for a task that yielded (it ran since it was woken) or was
// started by the run's start.
func Waker(steps []bundle.Step, task string, here uint64) (step uint64, why string, ok bool) {
	for k := min(here, uint64(len(steps))); k >= 1; k-- {
		if k < here && steps[k-1].Goroutine == task {
			return 0, fmt.Sprintf("it ran at step %d since it was last woken: it yielded", k), false
		}
		if WokenIn(steps[k-1].Woke, task) {
			if k == 1 {
				return 0, "it was started or woken before the run's first step", false
			}
			return k - 1, "", true
		}
	}
	return 0, "the step list never lists it as woken", false
}

// LastWake is the step whose goroutine (or a timer or callback right
// after it) last made task runnable, at or before step here, even if the
// task has run since (after a yield): the step before the nearest record
// that lists it as woken.
func LastWake(steps []bundle.Step, task string, here uint64) (step uint64, ok bool) {
	for k := min(here, uint64(len(steps))); k >= 2; k-- {
		if WokenIn(steps[k-1].Woke, task) {
			return k - 1, true
		}
	}
	return 0, false
}

// causeVerb is what the cause's call did to the goroutine it woke.
func causeVerb(c bundle.Cause) string {
	switch c.Kind {
	case "bytes":
		return "wrote the bytes that woke"
	case "eof":
		return "closed the connection, which woke"
	case "reset":
		return "failed with the reset that woke"
	case "datagram":
		return "sent the datagram that woke"
	}
	return "dialed the connection that woke" // accept
}

// crossesHosts are the kinds of cause whose step is another goroutine's
// call on the other side: `waker` goes there. A dial's cause is the
// listener answering, opened long before: no step to go to.
func crossesHosts(c bundle.Cause) bool {
	switch c.Kind {
	case "bytes", "eof", "reset", "datagram", "accept":
		return c.Step > 0 && c.By != "" && c.Sure != "unknown"
	}
	return false
}

// wakerMoment is "waker" (the cause the World layer named, when the bundle
// has one: just before the other side's call runs, on another host) or,
// with cause false ("woken") and for a wake with no named cause, the step
// after which the callback or the goroutine woke this one.
func wakerMoment(b *bundle.Bundle, here uint64, fail failFn, cause bool) (Resolved, error) {
	if len(b.Steps) == 0 {
		return fail("the bundle has no step list (written before dst-bundle/2.1): rewrite it with this kit")
	}
	if here < 1 || here > uint64(len(b.Steps)) {
		return fail(fmt.Sprintf("step %d is outside the run", here))
	}
	task := b.Steps[here-1].Goroutine
	if l := bundle.LinkReturning(b.Links, task, here); cause && l != nil && crossesHosts(l.Cause) {
		host, _ := bundle.SplitTask(l.By)
		if host != "" {
			host = " (on " + host + ")"
		}
		how := fmt.Sprintf("just before %s runs step %d%s: its call %s the goroutine %s, which takes step %d", l.By, l.Step, host, causeVerb(l.Cause), task, here)
		if l.Sure == "probably" {
			how += " (probably: " + l.Why + ")"
		}
		return before(l.Step, how), nil
	}
	step, why, ok := Waker(b.Steps, task, here)
	if !ok {
		return fail(fmt.Sprintf("%s, which takes step %d: %s", task, here, why))
	}
	// The record that lists the task (index step) says who woke it when the
	// bundle has WokeHow; an earlier bundle can't tell.
	var who string
	switch k := b.Steps[step].WokeKind(task); k {
	case "task":
		who = fmt.Sprintf("the goroutine that took step %d woke it", step)
	case "spawn":
		who = fmt.Sprintf("the goroutine that took step %d started it", step)
	case "timer":
		who = fmt.Sprintf("its own Sleep timer did, right after step %d; the goroutine of step %d didn't wake it", step, step)
	case "spinner":
		who = fmt.Sprintf("it was spinning, and was run again after step %d; the goroutine of step %d didn't wake it", step, step)
	case "callback":
		who = fmt.Sprintf("a timer or callback did, right after step %d; the goroutine of step %d didn't wake it", step, step)
	default:
		who = fmt.Sprintf("the goroutine that took step %d, or a timer or callback that ran right after it, did; this bundle's step list doesn't say which", step)
	}
	return before(step, fmt.Sprintf("the scheduler made %s runnable after step %d (it takes step %d): %s (`waker` names a network cause when the bundle has one)", task, step, here, who)), nil
}
