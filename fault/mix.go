package fault

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/mixhook"
)

func init() {
	mixhook.Resolve = func(mix any, catalog []any) mixhook.Resolved {
		m, cat := mix.(Mix), make([]Fault, len(catalog))
		for i, f := range catalog {
			cat[i] = f.(Fault)
		}
		res := m.resolve(cat)
		out := mixhook.Resolved{Unmatched: res.Unmatched, Problems: res.Problems}
		for _, f := range res.On {
			out.On = append(out.On, f)
		}
		for _, g := range m.ownGroups() {
			out.Groups = append(out.Groups, g)
		}
		return out
	}
}

// Points, as an Enable pattern, enables every fault point and Buggify
// point (dst.Inject, dst.Call, dst.Buggify). A pattern that matches a
// point's name enables that point too.
const Points = "points"

// Match reports whether pattern names name: name itself; a family ("a.b"
// matches "a.b.x"); "a.*", every name under "a."; "*", every name. Points
// names the fault points alone, not a family: points.latency is a fault
// of its own.
func Match(pattern, name string) bool {
	switch {
	case pattern == "*" || pattern == name:
		return true
	case pattern == Points:
		return false
	case strings.HasSuffix(pattern, ".*"):
		return strings.HasPrefix(name, pattern[:len(pattern)-1])
	default:
		return strings.HasPrefix(name, pattern+".")
	}
}

// A Mix is the faults a test enables, with overrides and limits: what
// Options.Faults holds. Its methods return a changed copy, so a Mix (such
// as dsttest.DefaultFaults()) can be extended without being changed.
type Mix struct {
	patterns []string
	with     []Fault
	limits   []Limit
	sets     []override
	offs     []string
	groups   []FaultGroup
}

type override struct {
	name string
	p    []Param
}

// Group adds swarm rules over sets of faults (fault.Group), applied in
// each run after every fault has drawn its own on/off, as the catalog's
// own (faults.Groups) are.
func (m Mix) Group(g ...FaultGroup) Mix {
	m.groups = append(slices.Clone(m.groups), g...)
	return m
}

// ownGroups are the Mix's own group rules (the runner reads them through
// internal/mixhook).
func (m Mix) ownGroups() []FaultGroup { return slices.Clone(m.groups) }

// A FaultGroup is a swarm rule over a set of faults, which correlates
// their per-run on/off draws: Subset keeps only a few of the members
// that are on in a share of runs, so a run with one or two kinds of gray
// failure, survivable, is common (swarm testing over subsets). Make one
// with Group.
type FaultGroup struct {
	name    string
	members []string
	share   float64
	lo, hi  int
}

// Group is a rule over the named faults (exact names), doing nothing
// until Subset.
func Group(name string, members ...string) FaultGroup {
	return FaultGroup{name: name, members: slices.Clone(members)}
}

// Subset makes the group keep, in share of the runs, only k of its
// members that are on this run (k uniform in [lo, hi], the k picked at
// random), turning the rest off for the run ([group-subset]).
func (g FaultGroup) Subset(share float64, lo, hi int) FaultGroup {
	g.share, g.lo, g.hi = share, lo, hi
	return g
}

// Name is the group's name: its settings stream is "group/NAME".
func (g FaultGroup) Name() string { return g.name }

// Members are the group's faults.
func (g FaultGroup) Members() []string { return slices.Clone(g.members) }

// Off is the members the group turns off this run, given which are on
// (by their own draws), drawing from the group's settings stream: the
// same draws whatever is on, so a seed's other draws stay put.
func (g FaultGroup) Off(settings *rand.Rand, on func(name string) bool) []string {
	if g.share <= 0 || len(g.members) == 0 {
		return nil
	}
	sub := settings.Float64() < g.share
	keep := g.lo + settings.IntN(max(1, g.hi-g.lo+1))
	order := settings.Perm(len(g.members))
	if !sub {
		return nil
	}
	var off []string
	for _, i := range order {
		n := g.members[i]
		if !on(n) {
			continue
		}
		if keep > 0 {
			keep--
			continue
		}
		off = append(off, n)
	}
	return off
}

// Enable is a Mix of the catalog's faults the patterns match (see Match).
func Enable(patterns ...string) Mix { return Mix{}.Enable(patterns...) }

// With is a Mix of the faults f: the catalog's by their functions, which
// the compiler checks where Enable takes names
// (fault.With(faults.HostPowerLoss(), faults.LinkCut())), and a test's own.
func With(f ...Fault) Mix { return Mix{}.With(f...) }

// Enable adds patterns.
func (m Mix) Enable(patterns ...string) Mix {
	m.patterns = append(slices.Clip(m.patterns), patterns...)
	return m
}

// With adds faults of the test's own; one with a catalog fault's name
// replaces it.
func (m Mix) With(f ...Fault) Mix {
	m.with = append(slices.Clip(m.with), f...)
	return m
}

// Limit adds limits (MaxDown, MaxCut, Cap).
func (m Mix) Limit(l ...Limit) Mix {
	m.limits = append(slices.Clip(m.limits), l...)
	return m
}

// Set overrides the settings of the faults name matches (a Settable's).
func (m Mix) Set(name string, p ...Param) Mix {
	m.sets = append(slices.Clip(m.sets), override{name, p})
	return m
}

// Off turns off the faults the names match.
func (m Mix) Off(names ...string) Mix {
	m.offs = append(slices.Clip(m.offs), names...)
	return m
}

// A Limit bounds how bad things may get at once.
type Limit struct {
	kind int // 1 MaxDown, 2 MaxCut, 3 Cap
	n    int
	name string
	max  time.Duration
}

// MaxDown keeps at most n hosts down at once: powered off, killed, lost
// or frozen (service hosts aside in this version). An action that
// would take one more down is refused (returns false), a power loss
// inside a device's call included. The test's own actions aren't
// limited, but count.
func MaxDown(n int) Limit { return Limit{kind: 1, n: n} }

// MaxCut keeps at most n links cut at once (each direction counts): a
// Cut beyond it is refused, so a partition is then partial.
func MaxCut(n int) Limit { return Limit{kind: 2, n: n} }

// Cap bounds the named faults' Size (and a property's) by max.
// It panics unless max > 0 ([params-checked]).
func Cap(name string, max time.Duration) Limit {
	if max <= 0 {
		panic(fmt.Sprintf("fault.Cap(%q, %v): want max > 0", name, max))
	}
	return Limit{kind: 3, name: name, max: max}
}

// MaxDown is the tightest MaxDown limit, if any.
func (m Mix) MaxDown() (int, bool) { return m.tightest(1) }

// MaxCut is the tightest MaxCut limit, if any.
func (m Mix) MaxCut() (int, bool) { return m.tightest(2) }

func (m Mix) tightest(kind int) (int, bool) {
	n, ok := 0, false
	for _, l := range m.limits {
		if l.kind == kind && (!ok || l.n < n) {
			n, ok = l.n, true
		}
	}
	return n, ok
}

// Enables reports whether the Mix enables a fault point (or any name
// outside the catalog) named name: a pattern (or Points) matches it and
// no Off does.
func (m Mix) Enables(name string) bool {
	on := false
	for _, p := range m.patterns {
		if p == Points && !m.isOff(Points) || p != Points && Match(p, name) {
			on = true
		}
	}
	return on && !m.isOff(name)
}

func (m Mix) isOff(name string) bool {
	return slices.ContainsFunc(m.offs, func(p string) bool { return Match(p, name) })
}

// resolved is a Mix resolved against a catalog (the runner reads it
// through internal/mixhook).
type resolved struct {
	// On are the faults enabled, overrides applied: the catalog's in
	// catalog order, then the test's own.
	On []Fault
	// Unmatched are patterns no catalog fault matched (they may still
	// name fault points).
	Unmatched []string
	// Problems are Sets and Caps that named no enabled fault, and Offs
	// that named no fault (nor a fault point the Mix enables).
	Problems []string
}

// resolve resolves m against the catalog ([mix-resolves]).
func (m Mix) resolve(catalog []Fault) resolved {
	var res resolved
	all := slices.Clone(catalog)
	own := map[string]bool{}
	for _, f := range m.with {
		own[f.Name()] = true
		if i := slices.IndexFunc(all, func(c Fault) bool { return c.Name() == f.Name() }); i >= 0 {
			all[i] = f
		} else {
			all = append(all, f)
		}
	}
	matched := map[string]bool{}
	for _, f := range all {
		on := own[f.Name()]
		for _, p := range m.patterns {
			if Match(p, f.Name()) {
				on, matched[p] = true, true
			}
		}
		if on && !m.isOff(f.Name()) {
			res.On = append(res.On, f)
		}
	}
	for _, p := range m.patterns {
		if !matched[p] {
			res.Unmatched = append(res.Unmatched, p)
		}
	}
	for _, o := range m.offs {
		// An Off may name a fault point the Mix enables (by Points, or a
		// pattern no fault matched): not a problem.
		point := o == Points || slices.Contains(m.patterns, Points) || slices.ContainsFunc(res.Unmatched, func(p string) bool { return Match(p, o) })
		if !point && !slices.ContainsFunc(all, func(f Fault) bool { return Match(o, f.Name()) }) {
			res.Problems = append(res.Problems, "Off("+quote(o)+"): no fault by that name")
		}
	}
	apply := func(what, name string, p []Param) {
		hit := false
		for i, f := range res.On {
			if !Match(name, f.Name()) {
				continue
			}
			s, ok := f.(Settable)
			if !ok {
				res.Problems = append(res.Problems, what+"("+quote(name)+"): "+f.Name()+" can't be changed (not Settable)")
				continue
			}
			res.On[i], hit = s.With(p...), true
			if pr, ok := res.On[i].(ParamReporter); ok {
				for _, x := range p {
					if pr.Ignores(x) {
						res.Problems = append(res.Problems, what+"("+quote(name)+"): "+f.Name()+" has no "+ParamKind(x)+" to set")
					}
				}
			}
		}
		if !hit {
			res.Problems = append(res.Problems, what+"("+quote(name)+"): no enabled fault by that name")
		}
	}
	for _, o := range m.sets {
		apply("Set", o.name, o.p)
	}
	for _, l := range m.limits {
		if l.kind == 3 {
			apply("Cap", l.name, []Param{capParam(l.max)})
		}
	}
	return res
}

func quote(s string) string { return `"` + s + `"` }
