package fault

import (
	"slices"
	"strings"
	"time"
)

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
// as dsttest.AllFaults) can be extended without being changed.
type Mix struct {
	patterns []string
	with     []Fault
	limits   []Limit
	sets     []override
	offs     []string
}

type override struct {
	name string
	p    []Param
}

// Enable is a Mix of the catalog's faults the patterns match (see Match).
func Enable(patterns ...string) Mix { return Mix{}.Enable(patterns...) }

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
// or frozen (machines; services aside in this version). An action that
// would take one more down is refused (returns false), a power loss
// inside a device's call included. The test's own actions aren't
// limited, but count.
func MaxDown(n int) Limit { return Limit{kind: 1, n: n} }

// MaxCut keeps at most n links cut at once (each direction counts): a
// Cut beyond it is refused, so a partition is then partial.
func MaxCut(n int) Limit { return Limit{kind: 2, n: n} }

// Cap bounds the named faults' Size (and a property's) by max.
func Cap(name string, max time.Duration) Limit { return Limit{kind: 3, name: name, max: max} }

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

// Resolved is a Mix resolved against a catalog.
type Resolved struct {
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

// Resolve resolves m against the catalog ([mix-resolves]).
func (m Mix) Resolve(catalog []Fault) Resolved {
	var res Resolved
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
