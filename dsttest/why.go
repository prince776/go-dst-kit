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
	opts.callLog = true // what it needs drops the call faults: each run's list
	run := newRunner(t, opts, setup)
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

// whyRunner runs paths (one variant for all of them).
type whyRunner interface {
	Run(paths []Path, v variant) []Result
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
// are kept (applied at steps), later ones replaced by the fresh
// randomness from n on.
func futurePath(p Path, applied []uint64, n, seed uint64) Path {
	q := Path{Seed: p.Seed, Drop: p.Drop, DropCalls: p.DropCalls}
	for i, f := range p.Forks {
		if i < len(applied) && applied[i] <= n {
			q.Forks = append(q.Forks, f)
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
	bySig := q.Same == "sig"
	o := run.Run([]Path{p}, variant{})[0]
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
	for _, e := range o.FaultLog {
		items = append(items, &item{f: why.Fault{Kind: "event", N: e.N, Class: e.Class, At: int64(e.At)}})
	}
	for _, e := range o.CallLog {
		items = append(items, &item{f: why.Fault{Kind: "call", N: e.N, Class: e.Class, At: int64(e.At)}})
	}
	slices.SortStableFunc(items, func(x, y *item) int { return cmp.Compare(y.f.At, x.f.At) }) // the last to fire first
	n := &why.Needs{Of: len(items)}
	with := func(extra []*item) Path {
		q := Path{Seed: p.Seed, Forks: p.Forks, Drop: slices.Clone(p.Drop), DropCalls: slices.Clone(p.DropCalls)}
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
