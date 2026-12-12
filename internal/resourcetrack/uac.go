package resourcetrack

import (
	"fmt"
	"slices"
	"strings"
)

// Use-after-close: reporting only. The wrappers' forwarding methods call
// a hook at the start of each call; a call that starts on a handle
// already closed is recorded here (never failed on): with the closing
// goroutine's and the using goroutine's sites. An operation already
// blocked when Close ran never reaches the hook again, so the shutdown
// idiom (closing a listener to stop its Accept, a reader loop that ends
// when its conn closes) is quiet by construction.

// The use-after-close kinds, in report order.
const (
	UACOther       = "use after close (another goroutine closed it)"
	UACSame        = "use after close (same goroutine)"
	UACDoubleOther = "double close (another goroutine closed it first)"
	UACDoubleSame  = "double close (same goroutine)"
)

var uacKinds = []string{UACOther, UACSame, UACDoubleOther, UACDoubleSame}

// maxUACGroups caps the distinct groups a run keeps; the counts go on.
const maxUACGroups = 256

// UACEvent is one use-after-close, as the wrappers record it.
type UACEvent struct {
	Kind       string
	Op         string // the method called ("Read", "Close", ...)
	HandleKind string // an Entry kind
	Name       string // what the user asked for when the handle was opened
	Host       string
	Inc        int
	ClosePCs   []uintptr
	UsePCs     []uintptr
	CloseTask  string
	UseTask    string
	// SkipOwn: both captures start inside a fake (dst.Opened).
	SkipOwn bool
}

type uacKey struct {
	kind, op, hk string
	close, use   [pcKeyLen]uintptr
}

// pcKeyLen is how many PCs of a capture tell two call paths apart: a
// fake's stack, then the caller's of the Call that ran it.
const pcKeyLen = 32

type uacGroup struct {
	ev    UACEvent
	count int
}

func pcKey(pcs []uintptr) [pcKeyLen]uintptr {
	var k [pcKeyLen]uintptr
	copy(k[:], pcs)
	return k
}

// RecordUAC records one event.
func (r *Registry) RecordUAC(ev UACEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.uacCounts == nil {
		r.uacCounts = map[string]int{}
		r.uacGroups = map[uacKey]*uacGroup{}
	}
	r.uacCounts[ev.Kind]++
	k := uacKey{ev.Kind, ev.Op, ev.HandleKind, pcKey(ev.ClosePCs), pcKey(ev.UsePCs)}
	if g, ok := r.uacGroups[k]; ok {
		g.count++
		return
	}
	if len(r.uacGroups) >= maxUACGroups {
		r.uacDropped++
		return
	}
	r.uacGroups[k] = &uacGroup{ev: ev, count: 1}
}

// UACGroup is one reported group: its first event's text and its count.
type UACGroup struct {
	Kind       string
	Op         string
	HandleKind string
	Name       string
	Host       string
	Inc        int
	CloseSite  string
	UseSite    string
	CloseTask  string
	UseTask    string
	Count      int

	// sort keys, never reported: every frame of both captures, so two
	// call paths that reach the same user line stay apart
	closeFrames, useFrames string
}

// UACReport is a run's use-after-close record: counts per kind (every
// event) and the groups (symbolized, sorted by kind, use site, close
// site, operation, handle kind, name, host, incarnation, then every frame
// of both captures, the text, tasks and count: a total order, never by
// address or order of arrival), Dropped counting events whose group the
// cap refused.
type UACReport struct {
	Counts  map[string]int
	Groups  []UACGroup
	Dropped int
}

// UACRecord is the run's use-after-close record (empty when nothing was
// recorded).
func (r *Registry) UACRecord() UACReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	rep := UACReport{Counts: map[string]int{}, Dropped: r.uacDropped}
	for k, n := range r.uacCounts {
		rep.Counts[k] = n
	}
	for _, g := range r.uacGroups {
		rep.Groups = append(rep.Groups, UACGroup{Kind: g.ev.Kind, Op: g.ev.Op, HandleKind: g.ev.HandleKind, Name: g.ev.Name,
			Host: g.ev.Host, Inc: g.ev.Inc, CloseSite: siteOf(g.ev.ClosePCs, g.ev.SkipOwn), UseSite: siteOf(g.ev.UsePCs, g.ev.SkipOwn),
			CloseTask: g.ev.CloseTask, UseTask: g.ev.UseTask, Count: g.count,
			closeFrames: frames(g.ev.ClosePCs), useFrames: frames(g.ev.UsePCs)})
	}
	slices.SortFunc(rep.Groups, func(a, b UACGroup) int {
		if c := kindRank(a.Kind) - kindRank(b.Kind); c != 0 {
			return c
		}
		for _, c := range []int{strings.Compare(a.UseSite, b.UseSite), strings.Compare(a.CloseSite, b.CloseSite),
			strings.Compare(a.Op, b.Op), strings.Compare(a.HandleKind, b.HandleKind), strings.Compare(a.Name, b.Name),
			strings.Compare(a.Host, b.Host), a.Inc - b.Inc,
			// the total order's tail: map order never reaches the output
			strings.Compare(a.useFrames, b.useFrames), strings.Compare(a.closeFrames, b.closeFrames),
			strings.Compare(a.Line(), b.Line()), strings.Compare(a.CloseTask, b.CloseTask),
			strings.Compare(a.UseTask, b.UseTask), a.Count - b.Count} {
			if c != 0 {
				return c
			}
		}
		return 0
	})
	return rep
}

func kindRank(k string) int {
	return slices.Index(uacKinds, k)
}

// Total is every event recorded.
func (u UACReport) Total() int {
	n := 0
	for _, c := range u.Counts {
		n += c
	}
	return n
}

// Kinds are the use-after-close kinds, in report order.
func Kinds() []string { return slices.Clone(uacKinds) }

// Line is a group's one-line text.
func (g UACGroup) Line() string {
	s := fmt.Sprintf("%s: %s on %s %q (host %s incarnation %d), closed at %s, then at %s", g.Kind, g.Op, g.HandleKind, g.Name, g.Host, g.Inc, orKit(g.CloseSite), orKit(g.UseSite))
	if g.Count > 1 {
		s += fmt.Sprintf(" (x%d)", g.Count)
	}
	return s
}
