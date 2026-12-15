package dsttest

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/internal/injector"
)

// What a timeline Entry says went wrong. The runner records Down, Paused
// and Cut itself, and Injected for an injection that left nothing else on
// the timeline; the rest are what the devices report (device.Period):
// simdisk's Stalled, Full and Slow, simnet's Slow, Lossy and UDPBlocked,
// or a test's own device's words.
const (
	Down       = "down"        // a host powered off, killed or lost; a service in an outage
	Paused     = "paused"      // a host frozen (a pause, a slow host's stall)
	Cut        = "cut"         // a link cut, one way
	Injected   = "injected"    // an injection with no lasting effect the runner sees (a corruption): an instant
	Stalled    = "stalled"     // a disk not answering
	Full       = "full"        // a disk taking no more bytes
	Slow       = "slow"        // a slow disk or link, all run; Target "": every link
	Lossy      = "lossy"       // a link losing segments and datagrams
	UDPBlocked = "udp-blocked" // a link dropping every datagram
)

// An Entry is a stretch of the run when one thing in it misbehaved: What
// went wrong, on what (Target), because of which fault, and when.
//
// Target is a host ("db1"), one of its disks ("db1/disk",
// "db1/disk@/wal"), a link one way ("db1>db2"; the test's host is
// "test"), a service, or "" for every link (a network-wide latency
// spike). Fault is the fault that began it, and N its fault event (as
// Result.FaultLog and Path.Drop number them); Fault "" is the test's own
// action (Host.PowerOff, Partition) or the code's (a panic's restart),
// and N 0 is no numbered event (a property, all run; a per-call fault,
// such as a power loss inside an I/O call). To is zero while it lasts; an
// Injected entry is an instant (To equals From).
type Entry struct {
	N        int
	Fault    string
	What     string
	Target   string
	From, To time.Time
	// call is a per-call fault's number among the call faults
	// (Result.CallLog, Path.DropCalls), for the bundle's timeline (its
	// "call"); 0 for anything else ([timeline-names-call-fault]).
	call int
}

// Timeline is the run's entries so far, in order of From (then Target,
// then What).
type Timeline []Entry

// For is the entries on the named targets; a host's name also takes
// its disks' entries ("db1" takes "db1/disk").
func (t Timeline) For(targets ...string) Timeline {
	return t.filter(func(e Entry) bool {
		for _, n := range targets {
			if e.Target == n || strings.HasPrefix(e.Target, n+"/") {
				return true
			}
		}
		return false
	})
}

// Of is the entries that are one of the kinds what lists (Down, Paused,
// ...).
func (t Timeline) Of(what ...string) Timeline {
	return t.filter(func(e Entry) bool { return slices.Contains(what, e.What) })
}

// Without is the entries that are none of the kinds what lists: for a
// Quiet that allows for some (a check whose bound covers a slow link).
func (t Timeline) Without(what ...string) Timeline {
	return t.filter(func(e Entry) bool { return !slices.Contains(what, e.What) })
}

// By is the entries the named faults began.
func (t Timeline) By(faults ...string) Timeline {
	return t.filter(func(e Entry) bool { return slices.Contains(faults, e.Fault) })
}

// Intervals is the entries' times, in order.
func (t Timeline) Intervals() Intervals {
	out := make(Intervals, len(t))
	for i, e := range t {
		out[i] = Interval{e.From, e.To}
	}
	return out
}

func (t Timeline) filter(keep func(Entry) bool) Timeline {
	var out Timeline
	for _, e := range t {
		if keep(e) {
			out = append(out, e)
		}
	}
	return out
}

// Quiet is when, between from and until, nothing on the timeline touched
// the named hosts: no entry on one of them or one of their disks, nor on
// a link between two of them (nor on every link, with two or more). Each
// window is closed (one still quiet at until ends there); an instant
// entry splits a window in two. Per-call faults (an injected disk error)
// are not on the timeline: a check that needs every call to succeed asks
// Harness.On.
func (t Timeline) Quiet(from, until time.Time, hosts ...string) Intervals {
	touches := func(e Entry) bool {
		if e.Target == "" {
			return len(hosts) >= 2
		}
		if a, b, ok := strings.Cut(e.Target, ">"); ok {
			return slices.Contains(hosts, a) && slices.Contains(hosts, b)
		}
		for _, h := range hosts {
			if e.Target == h || strings.HasPrefix(e.Target, h+"/") {
				return true
			}
		}
		return false
	}
	var bad []Interval
	for _, e := range t {
		if touches(e) {
			iv := Interval{e.From, e.To}
			if iv.To.IsZero() || iv.To.After(until) {
				iv.To = until
			}
			bad = append(bad, iv)
		}
	}
	slices.SortStableFunc(bad, func(a, b Interval) int { return a.From.Compare(b.From) })
	var out []Interval
	cur := from
	for _, b := range bad {
		if b.From.After(cur) {
			out = append(out, Interval{cur, b.From})
		}
		if b.To.After(cur) {
			cur = b.To
		}
	}
	if until.After(cur) {
		out = append(out, Interval{cur, until})
	}
	return out
}

// Timeline is the run's timeline so far: every power loss, kill, pause
// and cut (the faults', and the test's own), each service outage, each
// period a device reports (a stall, a full disk, a slow or lossy link),
// and each injection that left none of these (an instant). Called in a
// Final check it is the whole run's.
func (h *Harness) Timeline() Timeline {
	var out Timeline
	add := func(n int, fault, what, target string, sp sim.Span) {
		e := Entry{N: n, Fault: fault, What: what, Target: target}
		iv := h.intervals([]sim.Span{sp})[0]
		e.From, e.To = iv.From, iv.To
		out = append(out, e)
	}
	tagged := func(what, target string, sp sim.Span) {
		c := h.tags[tagKey{target, sp.From}]
		add(c.N, c.Fault, what, target, sp)
		out[len(out)-1].call = c.Call
	}
	for _, m := range h.hosts {
		for _, sp := range m.m.M.Downtime() {
			tagged(Down, m.Name(), sim.Span(sp))
		}
		for _, sp := range m.m.M.Pauses() {
			tagged(Paused, m.Name(), sim.Span(sp))
		}
		// The other processes, on targets of their own ("b/side"): a
		// sidecar's kill or pause is on the timeline, and Quiet(b) sees it
		// ([timeline-is-faithful]).
		for _, p := range m.procs[1:] {
			for _, sp := range p.p.M.Downtime() {
				tagged(Down, p.Name(), sim.Span(sp))
			}
			for _, sp := range p.p.M.Pauses() {
				tagged(Paused, p.Name(), sim.Span(sp))
			}
		}
		for i, d := range m.m.Disks {
			sr, ok := dst.As[device.TimelineReporter](d)
			if !ok {
				continue
			}
			name := devT{m, i}.Name()
			var tl []device.Period
			if sched.RaceSim() {
				tl = devmark.Ret0(h.sim.S, sr.Timeline) // race detection: device code
			} else {
				tl = sr.Timeline()
			}
			for _, sp := range tl {
				target := name
				if sp.Target != "" {
					target += "/" + sp.Target
				}
				if sp.Fault != "" {
					add(0, sp.Fault, sp.What, target, sp.Span)
				} else {
					tagged(sp.What, target, sp.Span)
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(h.svcSpans)) {
		for _, sp := range h.svcSpans[name] {
			add(sp.c.N, sp.c.Fault, Down, name, sp.Span)
		}
	}
	for _, k := range slices.SortedFunc(maps.Keys(h.cuts), func(a, b [2]string) int { return cmp.Compare(a[0]+">"+a[1], b[0]+">"+b[1]) }) {
		for _, sp := range h.cuts[k] {
			tagged(Cut, k[0]+">"+k[1], sp)
		}
	}
	if sr, ok := dst.As[device.TimelineReporter](h.sim.Net); ok {
		var tl []device.Period
		if sched.RaceSim() {
			tl = devmark.Ret0(h.sim.S, sr.Timeline) // race detection: device code
		} else {
			tl = sr.Timeline()
		}
		for _, sp := range tl {
			if sp.Fault != "" {
				add(0, sp.Fault, sp.What, sp.Target, sp.Span)
			} else {
				tagged(sp.What, sp.Target, sp.Span)
			}
		}
	}
	// An injection that left nothing above (a corruption, a step of a
	// clock) is an instant on each of its targets.
	seen := map[int]bool{}
	for _, e := range out {
		seen[e.N] = true
	}
	for _, in := range h.injections {
		if seen[in.n] {
			continue
		}
		for _, t := range in.targets {
			add(in.n, in.fault, Injected, t, sim.Span{From: in.at, To: in.at})
		}
	}
	slices.SortStableFunc(out, func(a, b Entry) int {
		return cmp.Or(a.From.Compare(b.From), cmp.Compare(a.Target, b.Target), cmp.Compare(a.What, b.What))
	})
	return out
}

// Timeline is the run's timeline on the host and its disks
// (Harness.Timeline().For(m.Name())): m.Timeline().Of(dsttest.Down) is
// when it was down.
func (m *Host) Timeline() Timeline { return m.h.Timeline().For(m.Name()) }

// Quiet is when nothing on the timeline touched the hosts (Timeline's
// Quiet, from the run's start until now): none of them down, paused, stalled, full or slow,
// no link between two of them cut, slow or lossy. A bounded check (a
// leader within a second of the cluster being quiet) runs over these
// windows; a check that allows for some of it filters the Timeline first
// (h.Timeline().Without(dsttest.Slow).Quiet(start, now, "db1", "db2")),
// and one that counts the test's host's links passes "test" there.
func (h *Harness) Quiet(ms ...*Host) Intervals {
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.Name()
	}
	return h.Timeline().Quiet(h.start(), h.Now(), names...)
}

// The runner's records behind the timeline.
type (
	// tagKey is a target and the true time something on it began.
	tagKey struct {
		target string
		at     time.Duration
	}
	// injection is one injection that did something: its event, its
	// fault, when, and its targets' names.
	injection struct {
		n       int
		fault   string
		at      time.Duration
		targets []string
	}
	svcSpan struct {
		sim.Span
		c injector.Cause
	}
)

// tagHost tags m and each of its other processes: a host-wide action
// (power off, freeze, lose) begins a span on every one of them.
func (h *Harness) tagHost(m *Host) {
	h.tag(m.Name())
	for _, p := range m.procs[1:] {
		h.tag(p.Name())
	}
}

// tag records that what begins on target now is the current cause's (a
// fault's action; nothing while the test acts).
func (h *Harness) tag(target string) {
	c, ok := h.inject.Cause()
	if !ok {
		return
	}
	if h.tags == nil {
		h.tags = map[tagKey]injector.Cause{}
	}
	h.tags[tagKey{target, h.sim.S.Now()}] = c
}
