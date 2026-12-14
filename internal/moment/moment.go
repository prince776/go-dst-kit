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
//	fault 4              the step fault event 4 fired in
//	log "applied"        the first log line containing it (#2: the second)
//	mark "elected"       the first time the marker was reached (not resolvable yet)
//	watch total          the first change of a watch (not resolvable yet)
//	prev G, next G       the step before (after) the current one that G took
//	waker                the step before the current one's goroutine was made runnable
//	-1, +3               steps before and after the current one
//
// and any of them may be followed by an offset after a space ("fault 4
// +1", "fail -2"). "Current" is the step passed as here: the failing step
// when a moment stands alone. Steps are the scheduler's, counted from 1,
// as the events' and the step list's are; a moment that names an event
// names the step the event was logged in, and `dst explain` shows the
// cluster at the start of it, before that step ran.
//
// Verified:
//   - [moment-names-its-step] Each kind of moment resolves to the step
//     the bundle's own record of it gives (the event's step, the step
//     list's time, goroutine, or wake-up), and relative moments compose
//     with the step they start from.
//   - [moment-never-guesses] An unknown moment, an ambiguous one (a
//     goroutine name several goroutines have), one the bundle can't
//     resolve (a marker: bundles hold none), or one outside the run is an
//     *Error that lists what was close, never a nearby step.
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
		s += "; close:\n  " + strings.Join(e.Candidates, "\n  ")
	}
	return s
}

// Resolved is a moment's step, and how it was found.
type Resolved struct {
	Step uint64
	How  string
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
		r.How += fmt.Sprintf(" %+d", off)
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
		return Resolved{b.Manifest.Failure.Step, "the failing step"}, nil
	case m[0] == '+' || m[0] == '-':
		n, err := strconv.ParseInt(m, 10, 64)
		if err != nil {
			return fail("not a step offset")
		}
		return Resolved{uint64(int64(here) + n), fmt.Sprintf("%d steps from step %d", n, here)}, nil
	case m[0] >= '0' && m[0] <= '9':
		n, err := strconv.ParseUint(m, 10, 64)
		if err != nil {
			return fail("not a step number")
		}
		return Resolved{n, "step " + m}, nil
	case strings.HasPrefix(m, "t="):
		d, err := time.ParseDuration(m[2:])
		if err != nil {
			return fail("not a duration: " + err.Error())
		}
		if len(b.Steps) == 0 {
			return fail("the bundle has no step list (written before dst-bundle/2.1): rewrite it with this kit")
		}
		for i, s := range b.Steps {
			if time.Duration(s.Time) >= d {
				return Resolved{uint64(i + 1), fmt.Sprintf("the first step at or after %v (its time is %v)", d, time.Duration(s.Time))}, nil
			}
		}
		last := b.Steps[len(b.Steps)-1]
		return fail(fmt.Sprintf("the run's last step is at %v", time.Duration(last.Time)))
	case verb == "fault":
		return faultMoment(b, arg, fail)
	case verb == "log":
		return logMoment(b, arg, fail)
	case verb == "mark":
		return fail("bundles don't record marker events yet (a marker only counts in the manifest's coverage), so a marker's step can't be found offline")
	case verb == "watch":
		return fail("bundles don't record watch events yet, so a watch's change can't be found offline")
	case verb == "prev" || verb == "next":
		return goroutineMoment(b, verb, arg, here, fail)
	case m == "waker":
		return wakerMoment(b, here, fail)
	}
	return fail("unknown moment; the kinds are fail, a step number, t=DURATION, fault N, log \"TEXT\", prev G, next G, waker, and +N or -N")
}

var faultRe = regexp.MustCompile(`^inject: fault event (\d+) at `)

func faultMoment(b *bundle.Bundle, arg string, fail failFn) (Resolved, error) {
	n, err := strconv.Atoi(arg)
	if err != nil {
		return fail("want a fault event number (fault 4)")
	}
	var have []string
	for _, e := range b.Events {
		if e.Kind != "fault" {
			continue
		}
		if g := faultRe.FindStringSubmatch(e.Msg); g != nil {
			if k, _ := strconv.Atoi(g[1]); k == n {
				return Resolved{atLeast1(e.Step), fmt.Sprintf("fault event %d fired in step %d", n, e.Step)}, nil
			}
			if len(have) < 8 {
				have = append(have, strings.TrimPrefix(e.Msg, "inject: "))
			}
		}
	}
	return fail(fmt.Sprintf("no fault event %d in this run (its fault events are numbered 1 to %d)", n, countFaults(b)), have...)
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

// atLeast1: an event logged before the first step (the main goroutine's
// spawn) belongs to the start of step 1.
func atLeast1(s uint64) uint64 { return max(s, 1) }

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
		if e.Kind != "user" {
			continue
		}
		if strings.Contains(e.Msg, text) {
			if k++; k == nth {
				return Resolved{atLeast1(e.Step), fmt.Sprintf("log line %d containing %q, in step %d", nth, text, e.Step)}, nil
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
	return fail(fmt.Sprintf("no log line contains %q; the first ones are", text), user...)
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
				return Resolved{k, fmt.Sprintf("the step before %d that %s took", here, b.Steps[k-1].Goroutine)}, nil
			}
		}
		return fail(fmt.Sprintf("%s took no step before step %d", cands[0], here))
	}
	for k := here + 1; k <= n; k++ {
		if set[b.Steps[k-1].Goroutine] {
			return Resolved{k, fmt.Sprintf("the step after %d that %s took", here, b.Steps[k-1].Goroutine)}, nil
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
// (a started one is listed with a "+" before it).
func WokenIn(woke, task string) bool {
	for _, w := range strings.Fields(woke) {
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

func wakerMoment(b *bundle.Bundle, here uint64, fail failFn) (Resolved, error) {
	if len(b.Steps) == 0 {
		return fail("the bundle has no step list (written before dst-bundle/2.1): rewrite it with this kit")
	}
	if here < 1 || here > uint64(len(b.Steps)) {
		return fail(fmt.Sprintf("step %d is outside the run", here))
	}
	task := b.Steps[here-1].Goroutine
	step, why, ok := Waker(b.Steps, task, here)
	if !ok {
		return fail(fmt.Sprintf("%s, which takes step %d: %s", task, here, why))
	}
	return Resolved{step, fmt.Sprintf("the step before %s took step %d: its goroutine woke it (or a timer or callback right after it)", task, here)}, nil
}
