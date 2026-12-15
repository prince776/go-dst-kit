package dsttest

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/why"
)

// flagWhy is dst why's request (internal-facing: the CLI writes it).
var flagWhy = flag.String("dst.why", "", "dst why: run the search the request in this file asks for (internal-facing: dst why writes it)")

// whyRun answers -dst.why: it runs the failing path's futures through the
// test's runner (its worker processes) as package why's search asks, then
// what the failure needs, and writes the answer to the request's Out. In
// a worker, the runner serves and exits.
func whyRun(t testing.TB, opts Options, setup func(h *Harness)) Report {
	t.Helper()
	run := newRunner(t, opts, setup) // the seed's and the recording run ask for their call logs (variant.CallLog)
	if run.skip {
		return run.replayed()
	}
	defer run.Close()
	data, err := os.ReadFile(*flagWhy)
	if err != nil {
		t.Fatalf("dsttest: -dst.why: %v", err)
	}
	var q why.Request
	if err := json.Unmarshal(data, &q); err != nil {
		t.Fatalf("dsttest: -dst.why: %v", err)
	}
	a := answerWhy(run, q, func(format string, args ...any) { fmt.Fprintf(os.Stderr, "dst why: "+format+"\n", args...) })
	b, _ := json.MarshalIndent(a, "", "  ")
	if err := os.WriteFile(q.Out, b, 0o644); err != nil {
		t.Fatalf("dsttest: -dst.why: %v", err)
	}
	return Report{}
}

// whyRunner runs paths (one variant for all of them); RunSteps records
// their steps too (Result.stepLog).
type whyRunner interface {
	Run(paths []Path, v variant) []Result
	RunSteps(paths []Path, v variant) []Result
}

// RunSteps runs paths under variant v recording their steps, and returns
// their Results, in order.
func (r *runner) RunSteps(paths []Path, v variant) []Result {
	out := make([]Result, len(paths))
	if r.skip {
		return out
	}
	reqs := make([]request, len(paths))
	for i, p := range paths {
		reqs[i] = request{Path: p.String(), Variant: v, Want: wantSteps}
	}
	r.run(reqs, func(i int, rr resultRecord, _ int) ([]followUp, bool) {
		out[i] = rr.R
		return nil, false
	})
	return out
}

// sameWay reports whether r fails the way o does: the same Kind and, when
// o's failure names a check, the same check; else (or with bySig) the same
// Signature ([why-same-way]).
func sameWay(o, r Result, bySig bool) bool {
	if r.Err == nil || o.Err == nil {
		return false
	}
	fo, fr := failureOf(o.Err), failureOf(r.Err)
	if fo.Kind != fr.Kind {
		return false
	}
	if fo.Check != "" && !bySig {
		return fr.Check == fo.Check
	}
	return Signature(o.Err) == Signature(r.Err)
}

// futurePath is p forked at step n with seed: p's forks applied before n
// are kept (applied at steps), and its swaps up to n; later ones are
// replaced by the fresh randomness from n on.
func futurePath(p Path, applied []uint64, n, seed uint64) Path {
	q := Path{Seed: p.Seed, Drop: p.Drop, DropCalls: p.DropCalls}
	for i, f := range p.Forks {
		if i < len(applied) && applied[i] <= n {
			q.Forks = append(q.Forks, f)
		}
	}
	for _, w := range p.Swaps {
		if w.Step <= n {
			q.Swaps = append(q.Swaps, w)
		}
	}
	q.Forks = append(q.Forks, Fork{Step: n, Seed: seed})
	return q
}

// answerWhy runs the search q asks for on run.
func answerWhy(run whyRunner, q why.Request, progress func(string, ...any)) why.Answer {
	t0 := time.Now()
	a := why.Answer{Path: q.Path}
	p, err := ParsePath(q.Path)
	if err != nil {
		a.Error = err.Error()
		return a
	}
	if q.K <= 0 {
		q.K = 16
	}
	if q.Grid <= 0 {
		q.Grid = 16
	}
	if q.Window == 0 {
		q.Window = 32
	}
	if q.Budget <= 0 {
		q.Budget = 12
	}
	if q.Needs <= 0 {
		q.Needs = 100
	}
	if q.Trials <= 0 {
		q.Trials = why.DefaultTrials
	}
	bySig := q.Same == "sig"
	o := run.Run([]Path{p}, variant{CallLog: true})[0] // what it needs drops its call faults
	a.Runs = 1
	if o.Err == nil {
		a.Error = fmt.Sprintf("path %v passes now: there is no failure to explain (the code changed since the bundle, or it needs the environment it ran in)", p)
		return a
	}
	f := failureOf(o.Err)
	a.Kind, a.Check, a.Signature = f.Kind, f.Check, Signature(o.Err)
	a.Message, _, _ = strings.Cut(o.Err.Error(), "\n")
	a.Key = "signature"
	if f.Check != "" && !bySig {
		a.Key = "check"
	}
	for _, e := range o.FaultLog {
		a.Faults = append(a.Faults, why.Fault{Kind: "event", N: e.N, Class: e.Class, At: int64(e.At)})
	}
	for _, e := range o.CallLog {
		a.Faults = append(a.Faults, why.Fault{Kind: "call", N: e.N, Class: e.Class, At: int64(e.At)})
	}
	c := why.Curve{F: o.Steps}
	measure := func(steps []uint64) {
		var paths []Path
		for _, n := range steps {
			for i := range q.K {
				paths = append(paths, futurePath(p, o.forkSteps, n, why.ForkSeed(n, i)))
			}
		}
		rs := run.Run(paths, variant{})
		a.Runs += len(rs)
		for j, n := range steps {
			pt := why.Point{Step: n, K: q.K}
			others := map[string]int{}
			for _, r := range rs[j*q.K : (j+1)*q.K] {
				switch {
				case r.Err == nil:
					pt.Pass++
				case sameWay(o, r, bySig):
					pt.Same++
				default:
					others[Signature(r.Err)]++
				}
			}
			for s, k := range others {
				pt.Others = append(pt.Others, why.Other{Sig: s, Count: k})
			}
			slices.SortFunc(pt.Others, func(x, y why.Other) int {
				if x.Count != y.Count {
					return y.Count - x.Count
				}
				return strings.Compare(x.Sig, y.Sig)
			})
			c.Add(pt)
		}
	}
	grid := why.Grid(o.Steps, q.Grid)
	tg := time.Now()
	measure(grid)
	progress("the grid: %d steps x %d futures = %d runs in %v", len(grid), q.K, len(grid)*q.K, time.Since(tg).Round(time.Millisecond))
	for batches := 0; ; batches++ {
		n, done := c.Next(q.Window, q.Budget, batches)
		if done {
			break
		}
		tb := time.Now()
		measure([]uint64{n})
		progress("bisection %d: step %d, %d of %d the same way (%v)", batches+1, n, c.Points[slices.IndexFunc(c.Points, func(pt why.Point) bool { return pt.Step == n })].Same, q.K, time.Since(tb).Round(time.Millisecond))
	}
	a.Curve = c
	if !q.WhenOnly {
		tn := time.Now()
		a.Needs = whyNeeds(run, p, o, bySig, q.Needs)
		a.Runs += a.Needs.Runs
		progress("what it needs: %d runs in %v", a.Needs.Runs, time.Since(tn).Round(time.Millisecond))
		if !q.NoChanges {
			a.Changes = whyChanges(run, p, o, c, q, bySig)
			a.Runs += a.Changes.Runs
			progress("what single change avoids it: %d of %d changes tried, %d runs in %v", a.Changes.Tried, a.Changes.InRange, a.Changes.Runs, time.Duration(a.Changes.WallNS).Round(time.Millisecond))
		}
	}
	a.WallNS = int64(time.Since(t0))
	return a
}

// whyNeeds finds the numbered faults the failure needs ([why-needs]):
// every fault event and call fault of the seed's run is a candidate; it
// drops all of them at once, then each class's at once, then each left,
// the last to fire first, keeping a drop when the run still fails the same
// way. A drop moves only what comes after it, so going from the last
// keeps the earlier ones' numbers meaning what they meant. What is left
// is Needed: dropping any one of them as well (as the search last tried)
// doesn't fail the same way. Then each per-call class that fired is
// switched off once (weaker: it moves every later draw).
func whyNeeds(run whyRunner, p Path, o Result, bySig bool, budget int) *why.Needs {
	type item struct {
		f    why.Fault
		gone bool
	}
	var items []*item
	known := map[string]bool{} // "event 3", "call 2": the faults taken as candidates
	add := func(f why.Fault) {
		items = append(items, &item{f: f})
		known[f.Kind+" "+fmt.Sprint(f.N)] = true
	}
	for _, e := range o.FaultLog {
		add(why.Fault{Kind: "event", N: e.N, Class: e.Class, At: int64(e.At)})
	}
	for _, e := range o.CallLog {
		add(why.Fault{Kind: "call", N: e.N, Class: e.Class, At: int64(e.At)})
	}
	n := &why.Needs{}
	n.Points, n.PointNames = pointFirings(o.Coverage)
	with := func(extra []*item) Path {
		q := p.clone() // its forks and swaps kept ([path-clone-keeps-all])
		for _, it := range items {
			if it.gone || slices.Contains(extra, it) {
				if it.f.Kind == "event" {
					q.Drop = append(q.Drop, it.f.N)
				} else {
					q.DropCalls = append(q.DropCalls, it.f.N)
				}
			}
		}
		slices.Sort(q.Drop)
		slices.Sort(q.DropCalls)
		q.Drop, q.DropCalls = slices.Compact(q.Drop), slices.Compact(q.DropCalls)
		if len(q.Drop) == 0 {
			q.Drop = nil
		}
		if len(q.DropCalls) == 0 {
			q.DropCalls = nil
		}
		return q
	}
	try := func(extra []*item) bool {
		if n.Runs >= budget {
			n.Budget = true
			return false
		}
		n.Runs++
		r := run.Run([]Path{with(extra)}, variant{})[0]
		if !sameWay(o, r, bySig) {
			return false
		}
		for _, it := range extra {
			it.gone = true
		}
		return true
	}
	// A drop changes the run after it, so faults the seed's run didn't
	// have can take effect (a power loss that found its host already
	// down): the reduced run's own faults are candidates too, for a few
	// rounds ([why-needs-own-faults]).
	for round := 1; ; round++ {
		n.Rounds = round
		slices.SortStableFunc(items, func(x, y *item) int { return cmp.Compare(y.f.At, x.f.At) }) // the last to fire first
		if len(items) > 0 && !try(items) {
			// By class (in order of each class's last firing), then one at a time.
			var classes []string
			for _, it := range items {
				if !slices.Contains(classes, it.f.Kind+" "+it.f.Class) {
					classes = append(classes, it.f.Kind+" "+it.f.Class)
				}
			}
			for _, cl := range classes {
				var of []*item
				for _, it := range items {
					if !it.gone && it.f.Kind+" "+it.f.Class == cl {
						of = append(of, it)
					}
				}
				if len(of) > 1 && len(of) < len(items) {
					try(of)
				}
			}
			for _, it := range items {
				if !it.gone {
					try([]*item{it})
				}
			}
		}
		if !slices.ContainsFunc(items, func(it *item) bool { return it.gone }) {
			break // nothing dropped: the reduced run is the seed's, whose faults are all candidates
		}
		n.Runs++ // the reduced run's own faults
		r := run.Run([]Path{with(nil)}, variant{CallLog: true})[0]
		if !sameWay(o, r, bySig) {
			n.Unreplayed = true
			break
		}
		var fresh []why.Fault
		for _, e := range r.FaultLog {
			if !known["event "+fmt.Sprint(e.N)] {
				fresh = append(fresh, why.Fault{Kind: "event", N: e.N, Class: e.Class, At: int64(e.At), New: true})
			}
		}
		for _, e := range r.CallLog {
			if !known["call "+fmt.Sprint(e.N)] {
				fresh = append(fresh, why.Fault{Kind: "call", N: e.N, Class: e.Class, At: int64(e.At), New: true})
			}
		}
		if len(fresh) == 0 {
			break
		}
		if round >= why.NeedsRounds || n.Budget {
			n.Unsettled = fresh
			break
		}
		for _, f := range fresh {
			add(f)
		}
	}
	n.Of = len(items)
	for _, it := range items {
		if it.gone {
			n.Dropped++
		} else {
			n.Needed = append(n.Needed, it.f)
		}
	}
	slices.SortFunc(n.Needed, func(x, y why.Fault) int {
		return cmp.Or(cmp.Compare(x.At, y.At), strings.Compare(x.Kind, y.Kind))
	})
	n.Path = with(nil).String()
	// The class probes: each per-call class that fired, switched off.
	var classes []string
	for _, e := range o.CallLog {
		if !slices.Contains(classes, e.Class) {
			classes = append(classes, e.Class)
		}
	}
	for _, cl := range classes {
		n.Runs++
		r := run.Run([]Path{p}, variant{Off: []string{cl}})[0]
		out := "passes"
		switch {
		case sameWay(o, r, bySig):
			out = "fails the same way"
		case r.Err != nil:
			out = "fails another way"
		}
		n.Classes = append(n.Classes, why.ClassOff{Class: cl, Outcome: out})
	}
	return n
}

// pointFirings counts the times fault points (dst.Inject, Buggify, and
// dst.Call's Options.Points) failed or stopped something in a run, from
// its coverage, and names the points that did, sorted. These aren't
// numbered, so dst why can't drop them.
func pointFirings(cov map[string]int) (int, []string) {
	total := 0
	var names []string
	for k, c := range cov {
		name := ""
		switch {
		case strings.HasPrefix(k, "buggify "):
			name = strings.TrimPrefix(k, "buggify ")
		case strings.HasPrefix(k, "point "):
			rest := strings.TrimPrefix(k, "point ")
			for _, suf := range []string{": fail-after", ": fail", ": outage", ": stopped"} {
				if strings.HasSuffix(rest, suf) {
					name = strings.TrimSuffix(rest, suf)
					break
				}
			}
		}
		if name == "" || c == 0 {
			continue
		}
		total += c
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return total, names
}

// whyChanges is part 2, what single change avoids the failure
// ([why-changes-avoid]): in the range part 1's curve gives
// (why.ChangeRange), the seed's run is recorded with each step's
// runnable goroutines; each swap (another of them takes the step) and
// each drop of a numbered fault fired there is a trial path, tried in
// why.Order's order up to q.Trials; and each trial that passes is checked
// against luck (why.Label): q.K futures forked at its step with the
// change, against q.K without it, forked where the change's own choice is
// redrawn or not yet made (why.Baseline; part 1's point at that step if
// it measured it: the same futures).
func whyChanges(run whyRunner, p Path, o Result, c why.Curve, q why.Request, bySig bool) *why.Changes {
	t0 := time.Now()
	cs := &why.Changes{Budget: q.Trials}
	defer func() { cs.WallNS = int64(time.Since(t0)) }()
	from, to, how, ok := why.ChangeRange(c, q.Window, drawSettings(p.Seed, 0).PCTDepth > 0)
	if !ok {
		cs.Verdict = why.NotSearched
		return cs
	}
	cs.From, cs.To, cs.Range = from, to, how
	rec := run.RunSteps([]Path{p}, variant{RunnableFrom: from + 1, RunnableTo: to, CallLog: true})[0] // its call faults in the range are drops to try
	cs.Runs++
	if rec.Fingerprint != o.Fingerprint || uint64(len(rec.stepLog)) < to {
		cs.Error = fmt.Sprintf("the recording run of %v isn't the seed's run (fingerprint %016x, %d steps; the seed's %016x, %d)", p, rec.Fingerprint, len(rec.stepLog), o.Fingerprint, o.Steps)
		cs.Verdict = why.NeedsMore
		return cs
	}
	var all []why.Change
	var paths []Path
	var cands []why.Candidate
	add := func(ch why.Change, pp Path) {
		ch.Path = pp.String()
		cands = append(cands, why.Candidate{Kind: ch.Kind, Step: ch.Step, Index: len(all)})
		all = append(all, ch)
		paths = append(paths, pp)
	}
	drops := func(log []FaultEvent, kind string) {
		for _, e := range log {
			if e.Step < from || e.Step > to {
				continue
			}
			pp := p
			if kind == "event" {
				pp.Drop = append(slices.Clone(p.Drop), e.N)
				slices.Sort(pp.Drop)
			} else {
				pp.DropCalls = append(slices.Clone(p.DropCalls), e.N)
				slices.Sort(pp.DropCalls)
			}
			add(why.Change{Kind: why.Drop, Step: e.Step, Fault: &why.Fault{Kind: kind, N: e.N, Class: e.Class, At: int64(e.At)}}, pp)
		}
	}
	drops(rec.FaultLog, "event")
	drops(rec.CallLog, "call")
	for s := from + 1; s <= to; s++ {
		r := rec.stepLog[s-1]
		if slices.ContainsFunc(p.Swaps, func(w Swap) bool { return w.Step == s }) {
			continue // the path swaps here already
		}
		insteadAt := ""
		for _, g := range r.Runnable {
			if g.Task == r.Task {
				insteadAt = g.At
			}
		}
		for _, g := range r.Runnable {
			if g.Task == r.Task {
				continue
			}
			pp := p
			pp.Swaps = append(slices.Clone(p.Swaps), Swap{Step: s, Goroutine: g.Task})
			slices.SortFunc(pp.Swaps, func(x, y Swap) int { return cmp.Compare(x.Step, y.Step) })
			add(why.Change{Kind: why.Swap, Step: s, Goroutine: g.Task, GoroutineAt: g.At, Instead: r.Task, InsteadAt: insteadAt}, pp)
		}
	}
	cs.InRange = len(cands)
	order := why.Order(cands, c, from, to, q.Trials)
	cs.Tried = len(order)
	tp := make([]Path, len(order))
	for i, x := range order {
		tp[i] = paths[x.Index]
	}
	rs := run.Run(tp, variant{})
	cs.Runs += len(rs)
	for i, r := range rs {
		ch := all[order[i].Index]
		switch {
		case r.Err == nil:
			ch.Outcome = why.Passes
		case r.Kind == "misuse" && strings.Contains(r.Err.Error(), "the path's swap at step"):
			ch.Outcome, ch.Signature = why.Broken, strings.SplitN(r.Err.Error(), "\n", 2)[0]
		case sameWay(o, r, bySig):
			ch.Outcome = why.SameWay
		default:
			ch.Outcome, ch.Signature = why.AnotherWay, Signature(r.Err)
		}
		cs.Changes = append(cs.Changes, ch)
	}
	// The luck check: K futures at each passing change's step with it, and
	// K at its baseline without it (part 1's point there, if it measured
	// it: the same futures); then K more of each for every change those
	// label "avoids it", judged on all 2K (a lucky K is likelier among
	// many changes than one).
	without := map[uint64][2]int{} // baseline step -> same way, of n
	for _, pt := range c.Points {
		if pt.K == q.K {
			without[pt.Step] = [2]int{pt.Same, pt.K}
		}
	}
	round := func(which []int, first int) {
		var fp []Path
		type job struct {
			change int // -1: the seed's own futures at step
			step   uint64
		}
		var jobs []job
		for _, i := range which {
			ch := cs.Changes[i]
			cp, _ := ParsePath(ch.Path)
			b := why.Baseline(ch)
			if w := without[b]; w[1] < first+q.K && !slices.ContainsFunc(jobs, func(j job) bool { return j.change < 0 && j.step == b }) {
				for k := range q.K {
					fp = append(fp, futurePath(p, o.forkSteps, b, why.ForkSeed(b, first+k)))
				}
				jobs = append(jobs, job{-1, b})
			}
			for k := range q.K {
				fp = append(fp, futurePath(cp, o.forkSteps, ch.Step, why.ForkSeed(ch.Step, first+k)))
			}
			jobs = append(jobs, job{i, ch.Step})
		}
		frs := run.Run(fp, variant{})
		cs.Runs += len(frs)
		for j, jb := range jobs {
			same := 0
			for _, r := range frs[j*q.K : (j+1)*q.K] {
				if sameWay(o, r, bySig) {
					same++
				}
			}
			if jb.change < 0 {
				w := without[jb.step]
				without[jb.step] = [2]int{w[0] + same, w[1] + q.K}
				continue
			}
			ch := &cs.Changes[jb.change]
			ch.K, ch.After = ch.K+q.K, ch.After+same
		}
		for _, i := range which {
			ch := &cs.Changes[i]
			w := without[why.Baseline(*ch)]
			ch.Without = w[0] * ch.K / w[1] // of as many futures as After's
			ch.Label = why.Label(ch.After, ch.Without, ch.K)
		}
	}
	var passed, avoided []int
	for i, ch := range cs.Changes {
		if ch.Outcome == why.Passes {
			passed = append(passed, i)
		}
	}
	if len(passed) > 0 {
		round(passed, 0)
	}
	for _, i := range passed {
		if cs.Changes[i].Label == why.AvoidsIt {
			avoided = append(avoided, i)
		}
	}
	if len(avoided) > 0 {
		round(avoided, q.K)
	}
	cs.SetVerdict()
	return cs
}
