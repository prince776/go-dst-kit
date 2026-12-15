package main

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// This file is what explain says in words that need a little work to be
// true: where a failure's step is not where its cause is, what a watch
// that is off shows, long histories and long runs of one watch's changes,
// and a partition's links.

// endReport says whether a failure is reported when the run ends: a check
// that runs after it (Final), or a detector's report at its end (race,
// lock order, leaks). The step it names is the check's or the report's,
// not the cause's.
func endReport(kind string) (what string, ok bool) {
	switch kind {
	case "final":
		return "the check ran after the run", true
	case "race", "lockorder", "leak":
		return "the detector reported when the run ended", true
	}
	return "", false
}

// noteOwner is whose step the failing step is, for an end report.
func noteOwner(kind string) string {
	if kind == "final" {
		return "check"
	}
	return "report"
}

// siteRe is "function (file.go:line)", as the detectors' reports print a
// site (lock orders, leaks); lineRe is the file:line of the line under a
// function's, as a race report prints a stack.
var (
	siteRe = regexp.MustCompile(`(\S+) \((/[^()\s]+\.go):(\d+)\)`)
	lineRe = regexp.MustCompile(`^\s+(/\S+\.go):(\d+)$`)
)

// reportSites are the user's file:line sites a failure message names, in
// the order it names them, each once. The kit's own frames (the runner's
// goroutine function, in a race report's stacks) are not the user's.
func reportSites(msg string) []Source {
	var out []Source
	seen := map[string]bool{}
	add := func(fn, at string) {
		if j := strings.LastIndex(fn, "("); j > 0 && strings.HasSuffix(fn, ")") && !strings.Contains(fn[:j], "(*") {
			fn = fn[:j]
		}
		if !seen[at] && user(frame{fn: fn, at: at}) {
			seen[at] = true
			out = append(out, Source{At: at, Func: fn})
		}
	}
	lines := strings.Split(msg, "\n")
	for i, l := range lines {
		for _, m := range siteRe.FindAllStringSubmatch(l, -1) {
			add(m[1], m[2]+":"+m[3])
		}
		if i+1 < len(lines) && !strings.Contains(strings.TrimSpace(l), " ") {
			if m := lineRe.FindStringSubmatch(lines[i+1]); m != nil {
				add(strings.TrimSpace(l), m[1]+":"+m[2])
			}
		}
	}
	return out
}

// endSources is "look first" for an end report: the check's own place and
// the sites its message names, then (for a check) where the system's
// watches last changed. The failing step and goroutine are not where the
// cause is, so nothing is taken from them.
func endSources(b *bundle.Bundle, kind, site, msg string) ([]Source, int) {
	out := []Source{}
	seen := map[string]bool{}
	var all []Source
	add := func(s Source) {
		if !seen[s.At] {
			seen[s.At] = true
			all = append(all, s)
		}
	}
	if kind == "final" && site != "" {
		add(Source{At: site, Why: "the check that failed"})
	}
	for _, s := range reportSites(msg) {
		s.Why = "named in the " + noteOwner(kind) + "'s message"
		if kind != "final" {
			s.Why = "named in the report"
		}
		add(s)
	}
	if kind == "final" {
		last := map[string]bundle.Event{}
		var names []string
		fi := failureIndex(b.Events)
		for i := fi - 1; i >= 0 && len(names) < 3; i-- {
			e := b.Events[i]
			if n := e.Attrs["name"]; e.Kind == "watch" && n != "" && !strings.HasPrefix(n, "state #") {
				if _, ok := last[n]; !ok {
					last[n] = e
					names = append(names, n)
				}
			}
		}
		for _, n := range names {
			e := last[n]
			add(Source{At: fmt.Sprintf("step %d", e.Step), Why: fmt.Sprintf("the last change of watch %q: %s -> %s, by %s", n, cutText(e.Attrs["old"]), cutText(e.Attrs["new"]), e.Goroutine)})
		}
	}
	for _, s := range all {
		if len(out) < maxSources {
			out = append(out, s)
		}
	}
	return out, len(all) - len(out)
}

func cutText(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

// lastEvents is the last n of a goroutine's events (idx: their indexes in
// all, the run's events in order), with a chain of one watch's changes made
// one event: "NAME: 0 -> 412 over 412 changes, steps A-B". A chain is 3 or
// more changes of the watch that follow each other in the run's own
// sequence of that watch (no change of it by another goroutine between
// them), each one's old value the one before's new, with no other kind of
// event of this goroutine between them (other watches' changes may be).
// Anything else is listed as it is: "1 -> 0 over 2 changes" across a rise
// the goroutine didn't see would be false.
func lastEvents(all []bundle.Event, idx []int, n int) []bundle.Event {
	prev := map[int]int{} // a watch event's index -> its watch's change before it
	lastOf := map[string]int{}
	if len(idx) > 0 {
		for i := 0; i <= idx[len(idx)-1]; i++ {
			e := all[i]
			if name := e.Attrs["name"]; e.Kind == "watch" && name != "" {
				if p, ok := lastOf[name]; ok {
					prev[i] = p
				} else {
					prev[i] = -1
				}
				lastOf[name] = i
			}
		}
	}
	type run struct {
		evs  []bundle.Event
		ix   []int // each event's index in all
		last int   // index in all of the run's last change
	}
	var runs []*run
	open := map[string]*run{}
	for _, i := range idx {
		e := all[i]
		name := e.Attrs["name"]
		if e.Kind != "watch" || name == "" {
			runs = append(runs, &run{evs: []bundle.Event{e}, ix: []int{i}, last: -2})
			clear(open)
			continue
		}
		if r := open[name]; r != nil && prev[i] == r.last && r.evs[len(r.evs)-1].Attrs["new"] == e.Attrs["old"] {
			r.evs = append(r.evs, e)
			r.ix = append(r.ix, i)
			r.last = i
			continue
		}
		r := &run{evs: []bundle.Event{e}, ix: []int{i}, last: i}
		open[name] = r
		runs = append(runs, r)
	}
	// Each item is placed where its event happened (a chain, where its
	// first change did): a short chain's events stay at their own
	// positions, between the events of other watches that came in turn.
	type item struct {
		at int
		ev bundle.Event
	}
	var items []item
	for _, r := range runs {
		if len(r.evs) < 3 {
			for j, e := range r.evs {
				items = append(items, item{r.ix[j], e})
			}
			continue
		}
		first, end := r.evs[0], r.evs[len(r.evs)-1]
		name := first.Attrs["name"]
		attrs := map[string]string{}
		for k, v := range first.Attrs {
			attrs[k] = v
		}
		attrs["new"] = end.Attrs["new"]
		m := first
		m.Attrs = attrs
		m.Msg = fmt.Sprintf("watch: %s: %s -> %s over %d changes, steps %d-%d", name, cut(attrs["old"]), cut(attrs["new"]), len(r.evs), first.Step, end.Step)
		items = append(items, item{r.ix[0], m})
	}
	slices.SortStableFunc(items, func(a, b item) int { return cmp.Compare(a.at, b.at) })
	var out []bundle.Event
	for _, it := range items {
		out = append(out, it.ev)
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// cut is a watch value as an event line shows it.
func cut(s string) string {
	if len(s) > 60 {
		return s[:60] + "..."
	}
	return s
}

var offAfterRe = regexp.MustCompile(`\(after step (\d+)\)`)

// watchesAt is the watches' values at a moment, with each watch that was
// turned off by then (its value differed when read twice at one step, or
// it panicked) saying so in place of a value: what it would show is
// whatever it returns now, not a value the run had.
func watchesAt(b *bundle.Bundle, vals map[string]string, step uint64) map[string]string {
	if len(vals) == 0 {
		return vals
	}
	out := make(map[string]string, len(vals))
	for k, v := range vals {
		out[k] = v
	}
	for _, e := range b.Events {
		name := e.Attrs["name"]
		if e.Kind != "user" || !strings.HasPrefix(e.Msg, "dsttest: warning: Watch(") || name == "" {
			continue
		}
		if _, ok := out[name]; !ok {
			continue
		}
		since := e.Step
		if m := offAfterRe.FindStringSubmatch(e.Msg); m != nil {
			since, _ = strconv.ParseUint(m[1], 10, 64)
		}
		if since >= step { // still on at this moment
			continue
		}
		why := "its value differed when read twice"
		if strings.Contains(e.Msg, " panicked: ") {
			why = "it panicked"
		}
		out[name] = fmt.Sprintf("(off since step %d: %s)", since, why)
	}
	return out
}

// firstLine is a message's first line, and whether it has more.
func firstLine(msg string) (string, bool) {
	l, rest, more := strings.Cut(strings.TrimRight(msg, "\n"), "\n")
	return l, more && strings.TrimSpace(rest) != ""
}

// dirOf is the bundle's directory as a command takes it.
func dirOf(x Explanation) string {
	if x.dir == "" {
		return "DIR"
	}
	return x.dir
}

// opLineRe is one operation of a linearizability report: "client N
// [call, return]  what", with or without the "*" of a placed one.
var opLineRe = regexp.MustCompile(`^\s*(?:\*\s+)?client (\d+)\s+\[([^,\]]+), ([^\]]+)\]\s+(.*)$`)

// cutHistory shortens a linearizability report to the operations around
// the one no order can place: the header, the violating operation, and
// `around` operations either side of it in the report's order (by call
// time). It returns the text and, when the violating operation carries
// times, the moments of its call and its return ("t=733µs"). A message
// that is no such report comes back as it was, with ok false.
func cutHistory(msg string, around int) (text string, moments []string, ok bool) {
	lines := strings.Split(strings.TrimRight(msg, "\n"), "\n")
	head := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "Operations (by call time") })
	if head < 0 {
		return msg, nil, false
	}
	// The violating operation is the line after "No valid order can place
	// this one before it returned:".
	stuck := slices.IndexFunc(lines[:head], func(l string) bool { return strings.HasPrefix(l, "No valid order can place this one") })
	if stuck < 0 || stuck+1 >= head {
		return msg, nil, false
	}
	sm := opLineRe.FindStringSubmatch(lines[stuck+1])
	if sm == nil {
		return msg, nil, false
	}
	end := head + 1
	for end < len(lines) && opLineRe.MatchString(lines[end]) {
		end++
	}
	ops := lines[head+1 : end]
	at := -1
	for i, l := range ops {
		if m := opLineRe.FindStringSubmatch(l); m != nil && m[1] == sm[1] && m[2] == sm[2] && m[3] == sm[3] && m[4] == sm[4] {
			at = i
			break
		}
	}
	if at < 0 {
		return msg, nil, false
	}
	lo, hi := max(0, at-around), min(len(ops), at+around+1)
	var b strings.Builder
	for _, l := range lines[:head+1] {
		b.WriteString(l + "\n")
	}
	if lo > 0 {
		fmt.Fprintf(&b, "  ... %d earlier operations\n", lo)
	}
	for i := lo; i < hi; i++ {
		mark := ""
		if i == at {
			mark = "   <- no order places this one"
		}
		b.WriteString(ops[i] + mark + "\n")
	}
	if hi < len(ops) {
		fmt.Fprintf(&b, "  ... %d later operations\n", len(ops)-hi)
	}
	for _, l := range lines[end:] {
		b.WriteString(l + "\n")
	}
	for _, t := range sm[2:4] {
		if _, err := time.ParseDuration(strings.TrimSpace(t)); err == nil {
			moments = append(moments, "t="+strings.TrimSpace(t))
		}
	}
	return strings.TrimRight(b.String(), "\n"), moments, true
}

// groupedFault is faults that are one fault event's, printed once.
type groupedFault struct {
	ActiveFault
	Targets string // the targets as one phrase
}

// groupFaults merges the active faults of one event (the same fault,
// number, start and end: a partition's directed links, a lossy spell on
// every link) into one line, in the order the first of each appeared.
func groupFaults(fs []ActiveFault) []groupedFault {
	type key struct {
		fault, what, from, to string
		n, call               int
	}
	var order []key
	byKey := map[key][]ActiveFault{}
	for _, f := range fs {
		k := key{f.Fault, f.What, f.From, f.To, f.N, f.Call}
		if f.N == 0 && f.Call == 0 { // no number to tell events apart: never merged
			k.what += "\x00" + f.Target
		}
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], f)
	}
	var out []groupedFault
	for _, k := range order {
		g := byKey[k]
		out = append(out, groupedFault{g[0], targetsText(g)})
	}
	return out
}

// targetsText words the targets of one fault event's entries. Links
// ("A>B") that make a complete cut between two sides read "A | B, C
// (both ways)" ("one way: A -> B, C" if only one direction is cut); any
// other set is listed.
func targetsText(g []ActiveFault) string {
	if len(g) == 1 {
		return g[0].Target
	}
	type edge struct{ a, b string }
	edges := map[edge]bool{}
	var nodes []string
	for _, f := range g {
		a, b, ok := strings.Cut(f.Target, ">")
		if !ok || a == "" || b == "" || strings.Contains(b, ">") {
			return listTargets(g)
		}
		edges[edge{a, b}] = true
		for _, n := range []string{a, b} {
			if !slices.Contains(nodes, n) {
				nodes = append(nodes, n)
			}
		}
	}
	// Both ways between two sides: the first node's neighbours are one
	// side, and the nodes cutting from all of them the other.
	u := nodes[0]
	var r, l []string
	for _, n := range nodes {
		if edges[edge{u, n}] {
			r = append(r, n)
		}
	}
	for _, n := range nodes {
		all := len(r) > 0
		for _, b := range r {
			all = all && edges[edge{n, b}]
		}
		if all {
			l = append(l, n)
		}
	}
	both := len(l) > 0 && len(r) > 0 && disjoint(l, r) && len(edges) == 2*len(l)*len(r)
	for _, a := range l {
		for _, b := range r {
			both = both && edges[edge{a, b}] && edges[edge{b, a}]
		}
	}
	if both {
		slices.Sort(l)
		slices.Sort(r)
		if len(l) > len(r) || len(l) == len(r) && strings.Join(l, ",") > strings.Join(r, ",") {
			l, r = r, l
		}
		return strings.Join(l, ", ") + " | " + strings.Join(r, ", ") + " (both ways)"
	}
	// One way: every source to every target.
	var from, to []string
	for e := range edges {
		if !slices.Contains(from, e.a) {
			from = append(from, e.a)
		}
		if !slices.Contains(to, e.b) {
			to = append(to, e.b)
		}
	}
	slices.Sort(from)
	slices.Sort(to)
	if len(from)*len(to) == len(edges) && disjoint(from, to) {
		return strings.Join(from, ", ") + " -> " + strings.Join(to, ", ") + " (one way)"
	}
	return listTargets(g)
}

func disjoint(a, b []string) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// listTargets is the targets, each once, with a long list cut.
func listTargets(g []ActiveFault) string {
	var ts []string
	for _, f := range g {
		if !slices.Contains(ts, f.Target) {
			ts = append(ts, f.Target)
		}
	}
	if len(ts) > 6 {
		return strings.Join(ts[:6], ", ") + fmt.Sprintf(" and %d more", len(ts)-6)
	}
	return strings.Join(ts, ", ")
}
