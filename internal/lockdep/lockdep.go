// Package lockdep watches the locks simulated goroutines take and
// collects lock-order inversions: the same two locks taken in opposite
// orders in two places of a run, a deadlock a schedule between them
// could reach even though this run didn't take it. It is the detector
// behind dsttest's Lockdep option (-dst.lockdep): the findings it
// collects fail the seed at its end (Kind "lockorder"), the run itself
// going on unchanged until then.
//
// What it records (the design's rules):
//   - an acquisition by a simulated goroutine adds an edge "held ->
//     acquired" for every lock the goroutine holds. A TryLock that
//     succeeds adds no edge into the lock (it could not have blocked),
//     but it joins the held set, so later acquisitions get edges from
//     it, as Linux lockdep does.
//   - a cycle in a process incarnation's graph is a finding, with every
//     edge's first acquisition site: the search an acquisition runs
//     reports the cycle it finds, once (a cycle is never reported twice,
//     but a search returns one path -- it does not enumerate every cycle
//     through the new edge). Locks are per instance: two different mutexes
//     of the same type never share an edge (a class-level ordering across
//     instances is missed; Linux's classes catch it, this doesn't).
//   - the observer knows a lock by its number in the run (sched.LockID
//     on the lock), never by the lock object: the detector's
//     bookkeeping holds no lock, so a lock a request is done with can be
//     freed while the run goes on.
//   - an excuse (Options.LockdepExcuse: function names joined by
//     " <-> ") quiets a cycle it fully covers: every recorded site of
//     every edge of the cycle matches one of the entry's names, and
//     every name matches a site of the cycle. A cycle with any site
//     outside the entry is reported as usual, so an excuse never hides
//     a different path that takes the same order; an excused cycle is
//     counted ("excused"), not a finding, and doesn't fail the seed. An
//     entry that excused nothing in the sweep is stale (a note, not a
//     failure). An edge keeps every distinct site up to a cap; past it
//     the edge is never excusable.
//   - an RLock counts as a lock: read-read cycles can deadlock once a
//     writer queues, so they are reported (conservatively: an RWMutex
//     that never sees a writer can't).
//   - a goroutine read-locking an RWMutex it already read-locks is its
//     own finding: a writer arriving between the two deadlocks it. A
//     successful TryRLock is not one (it could not have blocked).
//   - the graph is per process incarnation: no edge crosses hosts or
//     incarnations, so a restart begins fresh, and a package-level lock
//     shared by several processes records each acquiring task's own
//     order, never a false cycle mixing two processes'.
//   - a machine's crash or kill drops that machine's graph and its
//     tasks' held sets: killed goroutines run no defers, so their
//     unlocks never come.
//   - an RWMutex read-locked by several goroutines at once tracks each
//     holder's hold separately; an unlock from a goroutine that holds no
//     part of the lock (Go allows it) removes the holder's hold -- all
//     holders' when several distinct goroutines hold it, whose hold the
//     release freed being untellable; a goroutine that ends while holding
//     locks leaves the bookkeeping with it.
//
// Capture is cheap and symbolization is late: a new edge records only
// runtime.Callers' PCs (a small fixed slice, no debug.Stack text), and
// the frames become "fn (file.go:line)" text only when a finding is
// reported -- so the finding carries no raw addresses or argument
// values, and reads the same in every process that runs the seed.
//
// Caps: findings are reported up to a cap (the rest counted, "and N
// more"), and the graph's edges up to another, past which no edges are
// recorded and the report says so rather than run on; a seed that hit
// the edge cap says so in its record (Stats.Capped) whether it had
// findings or not, for the sweep's note.
package lockdep

import (
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/prince776/go-dst-kit/internal/sched"
)

const (
	maxFindings = 100 // findings kept and reported per run

	// maxSites bounds how many distinct sites (functions that took the
	// second lock) one edge keeps. Past it the edge is marked "more
	// sites" and is never excusable ([lockdep-excuse-every-site]): an
	// excuse names the sites it covers, and an unbounded set can't be
	// checked against it.
	maxSites = 8

	// pcDepth is how many frames a new edge's capture holds. The kit's
	// lock path and the runtime's above the taking site are a handful of
	// frames; the first frame that is neither is the site.
	pcDepth = 32
)

// defaultEdges is the run's cap on distinct "held -> acquired" edges
// when the sweep doesn't set one (dsttest's Options.LockdepMaxOrders,
// -dst.lockdepmax): a long run of per-key locks can grow the graph
// without bound. 32768 leaves the two forks measured at 100 seeds
// (pebble 6014, rosedb 5864 distinct orders) at ~18% of it. At the cap
// the bookkeeping is tens of MB: an edge costs its map entries, the
// taking task's name, up to pcDepth program counters (256 B) and up to
// maxSites site names, roughly a kilobyte.
const defaultEdges = 32768

// Stats is a run's lockdep numbers, for the seed's record: the sweep's
// one-line summary (max locks, max orders, findings, excused) and the
// edge cap's note are built from every seed's.
type Stats struct {
	On       bool // detection ran for the seed
	Locks    int  // distinct locks taken in the run (the report's L numbers, which may be past the cap)
	Orders   int  // distinct "held -> acquired" orders recorded in the run's live graphs (a crashed incarnation's went with its graph)
	Findings int  // findings, past the findings' cap counted too
	Excused  int  // cycles an excuse (Options.LockdepExcuse) excused
	Capped   bool // the edge cap was reached: later orders unrecorded
	Cap      int  // the run's edge cap
}

// Stats is the run's numbers so far.
func (d *Detector) Stats() Stats {
	d.settle()
	return Stats{On: true, Locks: d.locks, Orders: d.edges, Findings: d.nAll, Excused: d.excused, Capped: d.capped, Cap: d.edgeCap}
}

// Detector collects one run's lock orders. simworld makes one per run
// and sets it on the scheduler (SetLockObserver) while the option is
// on; without one, dst's lock primitives observe nothing.
//
// Locks are known by their number in the run (sched.LockID), never by
// the lock object: no map here keys on a lock, so nothing the detector
// keeps holds a lock alive (a per-request object's mutex would
// otherwise be retained for the whole run).
type Detector struct {
	holders  map[int][]*sched.Task // the lock's number -> its holders now, run-wide, in acquisition order: a write lock has one holder at a time; an RWMutex read-locked by several has each
	graphs   map[sched.Inc]*graph
	locks    int             // distinct locks seen, high-water (the scheduler numbers them from 0 in first-seen order)
	reported map[string]bool // the cycles found, by their nodes rotated to the smallest
	findings []string        // rendered findings, in the order found, up to maxFindings
	nAll     int             // all findings, the uncapped ones counted too
	edges    int             // distinct edges recorded, across graphs
	capped   bool            // the edge cap is reached: later orders are not recorded
	// edgeCap is the run's cap on distinct edges (dsttest's
	// Options.LockdepMaxOrders, -dst.lockdepmax): defaultEdges when the
	// sweep set none.
	edgeCap int
	excuses []excuse // the run's excuse list (Options.LockdepExcuse), nil: none
	excused int      // cycles an excuse excused (counted, not findings)
	// pending are the cycles an excuse covered when they formed, kept to
	// re-judge at the report: a site taken afterwards (another path to
	// the same order) shows the excuse didn't cover the whole cycle, and
	// it is a finding after all ([lockdep-excuse-every-site]).
	pending []pendingCycle
	// searches counts the cycle searches the run has run: one per
	// acquisition that added a new edge, none for a repeat of a known
	// order ([lockdep-searches-new-edges]).
	searches int
	// findCycle's scratch, reused across searches (the detector serves
	// one goroutine at a time, so no two searches overlap): the target
	// set, the path and the on-path marks, cleared per search. The path
	// a search returns is the buffer's until the next search; the only
	// caller copies it out at once.
	cycleTargets map[int]bool
	cyclePath    []int
	cycleOnPath  map[int]bool
}

// excuse is one parsed LockdepExcuse entry: the function names it
// covers. A cycle is excused by it when every recorded site of every
// edge of the cycle matches one of these names, and every name matches
// at least one site of the cycle ([lockdep-excuse-every-site]); an
// entry that excused nothing in the run is stale ([lockdep-excuse-stale]).
type excuse struct {
	names []string
	used  bool // the entry excused at least one cycle this run
}

// pendingCycle is a cycle an excuse covered when it formed: its nodes
// (rotated to the smallest), the graph it lives in, the excuse that
// covered it and its rendered text, for the report's re-judging.
type pendingCycle struct {
	cycle  []int
	g      *graph
	excuse int    // index in d.excuses
	text   string // the finding's text, if it has to be reported after all
}

// graph is one process incarnation's view. Locks can't be shared across
// hosts and a restart begins afresh, so no edge ever crosses incarnations.
type graph struct {
	adj  map[int][]int      // node -> the nodes it was taken under, in the order the edges were added
	at   map[[2]int]*edgeAt // the edge's acquisitions: the first site, and every distinct one up to the cap
	held map[*sched.Task][]heldLock
	rec  map[int]bool // the locks already reported as recursively read-locked here
}

// edgeAt is an edge's sightings: the task and PCs of the first
// acquisition, then every distinct site (the function that took the
// second lock) up to maxSites. An excuse must name every recorded site
// of every edge of a cycle, so a site the cap dropped would make an
// excuse hide a path it doesn't know: past the cap the edge is "more
// sites" and never excusable ([lockdep-excuse-every-site]). The PCs
// become "fn (file.go:line)" frames only when a finding is reported
// (site), so a new edge's capture costs a runtime.Callers into a small
// fixed slice, and the report never carries a raw address.
type edgeAt struct {
	by    string
	pcs   []uintptr
	sites []string // the distinct taking sites' function names, first first
	more  bool     // a site past maxSites was seen (and dropped): the edge is never excusable
}

type heldLock struct {
	node int
	kind sched.LockKind
}

// New makes a run's detector on the default edge cap
// (defaultEdges).
func New() *Detector {
	return &Detector{
		holders:      map[int][]*sched.Task{},
		graphs:       map[sched.Inc]*graph{},
		reported:     map[string]bool{},
		cycleTargets: map[int]bool{},
		cycleOnPath:  map[int]bool{},
		edgeCap:      defaultEdges,
	}
}

// NewWithExcuses makes a run's detector with an excuse list (dsttest's
// Options.LockdepExcuse), parsed once for the sweep, and an edge cap
// (Options.LockdepMaxOrders, -dst.lockdepmax): 0 or less than the
// default takes it, a negative one is an error. A malformed entry is an
// error here, before any seed runs
// ([lockdep-excuse-malformed]).
func NewWithExcuses(entries []string, maxOrders int) (*Detector, error) {
	excuses, err := parseExcuses(entries)
	if err != nil {
		return nil, err
	}
	if maxOrders < 0 {
		return nil, fmt.Errorf("lockdep: the edge cap is 0 (the default, %d) or more; LockdepMaxOrders is %d", defaultEdges, maxOrders)
	}
	d := New()
	d.excuses = excuses
	if maxOrders > 0 {
		d.edgeCap = maxOrders
	}
	return d, nil
}

// parseExcuses parses the sweep's excuse list, rejecting a malformed
// entry (fewer than two names, or an empty one) so the sweep fails to
// start rather than run with an excuse that silently matches nothing.
func parseExcuses(entries []string) ([]excuse, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	out := make([]excuse, 0, len(entries))
	for _, e := range entries {
		names := strings.Split(e, " <-> ")
		if len(names) < 2 {
			return nil, fmt.Errorf("lockdep: a LockdepExcuse entry is two or more function names joined by \" <-> \"; %q has %d", e, len(names))
		}
		if slices.Contains(names, "") {
			return nil, fmt.Errorf("lockdep: a LockdepExcuse entry's function name is empty: %q", e)
		}
		out = append(out, excuse{names: names})
	}
	return out, nil
}

// Acquire records a lock the simulated goroutine t has just taken, by
// its number in the run (a sched.LockID's): kind says which, tried
// whether it was a TryLock that succeeded (no edge into the lock: it
// could not have blocked). Callbacks between steps never get here: dst
// observes goroutines only.
func (d *Detector) Acquire(t *sched.Task, id uint64, kind sched.LockKind, tried bool) {
	if t == nil {
		return
	}
	g := d.graphOf(t)
	if g == nil {
		return // a dead incarnation's task: its crash dropped its bookkeeping
	}
	node := nodeOf(id)
	if node >= d.locks {
		d.locks = node + 1
	}
	held := g.held[t]
	for _, h := range held {
		if h.node == node {
			// A goroutine takes a lock it already holds. A write lock of
			// a write-held one never gets here (the run deadlocks and
			// reports that first); what arrives is a read lock of a
			// read-locked RWMutex: its own finding, a writer queueing
			// between the two would deadlock it. No edge into the lock.
			// A successful TryRLock is not one: it could not have
			// blocked, so no writer arriving in between deadlocks it.
			if kind == sched.LockRead && !tried {
				d.recursiveRead(g, node, t)
			}
			g.held[t] = append(held, heldLock{node, kind})
			d.holders[node] = append(d.holders[node], t)
			return
		}
	}
	if !tried {
		var targets []int
		for _, h := range held {
			if d.addEdge(g, h.node, node, t) {
				targets = append(targets, h.node)
			}
		}
		if len(targets) > 0 {
			// A path from the lock back to one it was taken under closes
			// a cycle: a deadlock another schedule reaches. Only a new
			// edge can complete one -- a known edge's cycles were
			// searched when it was added ([lockdep-searches-new-edges]).
			if path := d.findCycle(g, node, targets); path != nil {
				d.reportCycle(g, path)
			}
		}
	}
	g.held[t] = append(held, heldLock{node, kind})
	d.holders[node] = append(d.holders[node], t)
}

// Release records an Unlock/RUnlock of lock by t, who may be no task (a
// callback between steps releasing what a goroutine took) and not the
// holder's goroutine (Go lets another goroutine unlock, and the
// bookkeeping must not corrupt). The lock leaves t's own held set when t
// holds it; otherwise it leaves the earliest holder's -- and when several
// distinct goroutines hold the lock, whose hold the release freed can't be
// told, so it leaves all of them: the wrong holder's held set would invent
// orders the run never proved, while a missing one only misses edges. The
// edges stay: an order once taken is an order the run proved possible.
func (d *Detector) Release(t *sched.Task, id uint64) {
	node := nodeOf(id)
	if t != nil {
		if g := d.graphs[incOf(t)]; g != nil {
			held := g.held[t]
			for i := len(held) - 1; i >= 0; i-- {
				if held[i].node == node {
					g.held[t] = slices.Delete(held, i, i+1)
					d.unhold(node, t)
					return
				}
			}
		}
	}
	// Not t's hold: an unlock by another goroutine (L8), a read handoff a
	// third goroutine released, or a callback's. Whose hold it freed can't
	// be told. With several distinct holders the lock leaves all of them:
	// keeping it for the wrong one would invent orders the run never proved
	// (a false edge), while dropping it misses edges, which is safe
	// ([lockdep-unlock-by-other]).
	hs := d.holders[node]
	if len(hs) == 0 {
		return // not tracked: a callback's own lock, or one its holder's bookkeeping ended with
	}
	multi := false
	for _, h := range hs[1:] {
		if h != hs[0] {
			multi = true
			break
		}
	}
	if multi {
		seen := make(map[*sched.Task]bool, len(hs))
		for _, h := range slices.Clone(hs) { // dropHolds mutates d.holders[node]
			if !seen[h] {
				seen[h] = true
				d.dropHolds(node, h)
			}
		}
		return
	}
	// One holder: its bookkeeping goes with it, one hold of it.
	h := hs[0]
	if g := d.graphs[incOf(h)]; g != nil {
		held := g.held[h]
		for i := len(held) - 1; i >= 0; i-- {
			if held[i].node == node {
				g.held[h] = slices.Delete(held, i, i+1)
				break
			}
		}
	}
	d.unhold(node, h)
}

// dropHolds removes every hold of node by t, from its held set and the
// owner index.
func (d *Detector) dropHolds(node int, t *sched.Task) {
	if g := d.graphs[incOf(t)]; g != nil {
		held := g.held[t]
		for i := len(held) - 1; i >= 0; i-- {
			if held[i].node == node {
				g.held[t] = slices.Delete(held, i, i+1)
			}
		}
	}
	for {
		hs := d.holders[node]
		i := slices.Index(hs, t)
		if i < 0 {
			break
		}
		d.holders[node] = slices.Delete(hs, i, i+1)
	}
	if len(d.holders[node]) == 0 {
		delete(d.holders, node)
	}
}

// unhold removes one of t's holds of the lock from the index.
func (d *Detector) unhold(node int, t *sched.Task) {
	hs := d.holders[node]
	for i, h := range hs {
		if h == t {
			d.holders[node] = slices.Delete(hs, i, i+1)
			break
		}
	}
	if len(d.holders[node]) == 0 {
		delete(d.holders, node)
	}
}

// TaskEnd records that t's goroutine is ending. A goroutine may end
// holding locks (legal in Go: another goroutine may release them later,
// though none can take one it still holds): its held entries and its
// owner index go with it, so no later bookkeeping reads a set of a
// goroutine that no longer runs.
func (d *Detector) TaskEnd(t *sched.Task) {
	g := d.graphs[incOf(t)]
	if g == nil {
		return
	}
	for _, h := range g.held[t] {
		d.unhold(h.node, t)
	}
	delete(g.held, t)
}

// MachineCrashed records that m has crashed or been killed (its Exit
// too): its goroutines run no more defers, so their unlocks never come.
// The machine's graph goes, and with it its tasks' held sets and its
// edges' count -- the cap counts the run's live bookkeeping, and the
// graph's memory went with it; the locks they held stay locked (state
// shared with a dead process, which the run reports on its own), and a
// restart begins a fresh graph.
func (d *Detector) MachineCrashed(m *sched.Machine) {
	for node, hs := range d.holders {
		kept := hs[:0:0] // a fresh slice: nothing else may share the old one's backing
		for _, h := range hs {
			if h.Machine != m {
				kept = append(kept, h)
			}
		}
		if len(kept) == 0 {
			delete(d.holders, node)
		} else {
			d.holders[node] = kept
		}
	}
	if g := d.graphs[m.Inc()]; g != nil {
		d.edges -= len(g.at)
	}
	delete(d.graphs, m.Inc())
}

// addEdge records that "from was held when to was taken": the stack and
// the task once, the first time the edge is seen, and the taking site's
// function name for every sighting up to the site cap. It reports
// whether the edge is new -- just added: a known edge reports false
// however often it is seen, and past the run's edge cap nothing is
// recorded (the report says so).
func (d *Detector) addEdge(g *graph, from, to int, t *sched.Task) bool {
	key := [2]int{from, to}
	if e, ok := g.at[key]; ok {
		// A known edge: no new stack kept, but the taking site joins
		// the edge's set (an excuse must name every one of them); past
		// maxSites the edge is marked and never excusable
		// ([lockdep-excuse-every-site]), so a marked edge's sightings
		// are not even captured.
		if !e.more {
			e.addSite(capturePCs())
		}
		return false
	}
	if d.edges >= d.edgeCap {
		d.capped = true
		return false
	}
	d.edges++
	e := &edgeAt{by: t.String(), pcs: capturePCs()}
	e.addSite(e.pcs)
	g.at[key] = e
	g.adj[from] = append(g.adj[from], to)
	return true
}

// addSite records the taking site's function name of one acquisition of
// the edge, if it's new and the cap isn't reached.
func (e *edgeAt) addSite(pcs []uintptr) {
	e.addSiteOf(siteFunc(pcs))
}

// addSiteOf records one taking site's function name, if it's new and the
// cap isn't reached; past the cap the edge is "more sites" and never
// excusable.
func (e *edgeAt) addSiteOf(fn string) {
	if fn == "" {
		return // no frame outside the kit and the runtime: nothing an excuse names
	}
	if slices.Contains(e.sites, fn) {
		return
	}
	if len(e.sites) >= maxSites {
		e.more = true
		return
	}
	e.sites = append(e.sites, fn)
}

// reportCycle keeps a cycle as a finding, once per run: the path (start
// first, closing back to it) rotated to its smallest node, so the same
// cycle found through another of its edges is the same finding. An
// excuse that covers the cycle holds it as pending instead: the cycle is
// only counted excused at the report, once the run's last sites are in
// (a site taken after the cycle formed can still show the excuse didn't
// cover the whole order; see Report).
func (d *Detector) reportCycle(g *graph, path []int) {
	i := 0
	for j, v := range path {
		if v < path[i] {
			i = j
		}
	}
	cycle := make([]int, 0, len(path))
	cycle = append(cycle, path[i:]...)
	cycle = append(cycle, path[:i]...)
	var key strings.Builder
	for _, v := range cycle {
		fmt.Fprintf(&key, ",%d", v)
	}
	if d.reported[key.String()] {
		return
	}
	d.reported[key.String()] = true
	var b strings.Builder
	b.WriteString("lock order inversion: this run took these locks in a cycle of orders, so a schedule between its steps deadlocks (this one didn't): ")
	for i := range cycle {
		if i > 0 {
			b.WriteString("; ")
		}
		from, to := cycle[i], cycle[(i+1)%len(cycle)]
		e := g.at[[2]int{from, to}]
		fmt.Fprintf(&b, "L%d -> L%d, first taken by %s at %s", from, to, e.by, at(e.pcs))
	}
	text := b.String()
	// An excuse that covers the cycle so far holds it as pending; the
	// report re-judges it against the run's last sites
	// ([lockdep-excuse-every-site]). Without one the cycle is a finding.
	for i := range d.excuses {
		if d.excuseCovers(&d.excuses[i], g, cycle) {
			d.pending = append(d.pending, pendingCycle{cycle: cycle, g: g, excuse: i, text: text})
			return
		}
	}
	d.add(text)
}

// excuseCovers reports whether excuse e covers the whole cycle: every
// recorded site of every edge matches one of the entry's names, and
// every name matches at least one site of the cycle. An edge past its
// site cap ("more sites") can never be checked fully, so no cycle
// through it is excusable.
func (d *Detector) excuseCovers(e *excuse, g *graph, cycle []int) bool {
	used := make([]bool, len(e.names)) // the entry's names a site of the cycle matched
	for i := range cycle {
		edge := g.at[[2]int{cycle[i], cycle[(i+1)%len(cycle)]}]
		if edge == nil || edge.more {
			return false // an unchecked site could be outside the entry
		}
		for _, s := range edge.sites {
			j := matchName(e.names, s)
			if j < 0 {
				return false // a site outside the entry: the excuse would hide a path
			}
			used[j] = true
		}
	}
	return !slices.Contains(used, false) // every name must excuse something
}

// matchName is the index in names of the one matching site fn, and -1:
// a name matches a function exactly, or as a suffix at a package
// boundary, so "yamux.(*Stream).Read" matches
// "github.com/hashicorp/yamux.(*Stream).Read".
func matchName(names []string, fn string) int {
	for i, n := range names {
		if n == fn || strings.HasSuffix(fn, "/"+n) {
			return i
		}
	}
	return -1
}

// StaleExcuses is the entries of the run's excuse list that excused
// nothing, each as written (for the sweep's note,
// [lockdep-excuse-stale]): an excuse that matched no cycle is a typo or
// a dead one, worth a look. nil when the run had no excuses or every
// one excused something.
func (d *Detector) StaleExcuses() []string {
	d.settle()
	var out []string
	for _, e := range d.excuses {
		if !e.used {
			out = append(out, strings.Join(e.names, " <-> "))
		}
	}
	return out
}

// recursiveRead records a goroutine read-locking an RWMutex it already
// read-locks, once per lock per incarnation: a writer arriving between
// the two read locks deadlocks the goroutine (a known Go footgun).
func (d *Detector) recursiveRead(g *graph, node int, t *sched.Task) {
	if g.rec[node] {
		return
	}
	g.rec[node] = true
	d.add(fmt.Sprintf("recursive read lock: L%d was read-locked by %s while it already held it read, at %s: a writer arriving between the two read locks would deadlock the goroutine",
		node, t.String(), at(capturePCs())))
}

// add keeps a finding: up to maxFindings are kept and reported, the rest
// counted for the report's "and N more".
func (d *Detector) add(text string) {
	d.nAll++
	if len(d.findings) < maxFindings {
		d.findings = append(d.findings, text)
	}
}

// Findings is the run's findings, rendered, in the order they were
// found (up to the cap; Report counts the rest).
func (d *Detector) Findings() []string { return d.findings }

// settle re-judges the pending cycles against the run's last sites: an
// excuse covered each when it formed, but a site taken afterwards (a
// path to the same order the entry doesn't name) means it never covered
// the whole cycle, and the cycle is a finding after all
// ([lockdep-excuse-every-site]). The cycles still covered are counted
// excused, and their entries marked used. Idempotent: Report, Stats and
// StaleExcuses all settle first.
func (d *Detector) settle() {
	if d.pending == nil {
		return
	}
	pending := d.pending
	d.pending = nil
	for _, p := range pending {
		if d.excuseCovers(&d.excuses[p.excuse], p.g, p.cycle) {
			d.excuses[p.excuse].used = true
			d.excused++
		} else {
			d.add(p.text)
		}
	}
}

// Report renders the run's findings for the end-of-seed failure, and ""
// when there are none: the findings, numbered, each on its own line,
// then the cap's "and N more", and, when the graph hit its edge cap, the
// note that later orders went unrecorded (a run past it may have missed
// inversions). There is no header line counting the findings: the first
// line is the first finding itself, so a seed that also failed on its own
// keeps its own failure's text -- and its Signature -- first
// ([lockdep-joins-seed-failure]), and a run's signature doesn't split by
// how many findings it happened to make. The edge cap alone doesn't fail
// a seed: it is a note on a report, not a finding.
func (d *Detector) Report() string {
	d.settle()
	if d.nAll == 0 {
		return ""
	}
	var b strings.Builder
	for i, f := range d.findings {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d. %s", i+1, f)
	}
	if d.nAll > len(d.findings) {
		fmt.Fprintf(&b, "\n\n... and %d more (the report caps at %d findings).", d.nAll-len(d.findings), maxFindings)
	}
	if d.capped {
		fmt.Fprintf(&b, "\n\nnote: the lock graph reached its cap of %d edges; later lock orders were not recorded, so inversions after that point may be missed.", d.edgeCap)
	}
	return b.String()
}

// graphOf is t's incarnation's graph, made if this is its first hold. A
// task lives within one incarnation (a crash kills its machine's tasks),
// so its graph never changes under it. A dead incarnation's machine gets
// no graph: graphOf is the one place a graph is made, so without this a
// call reported after the machine's crash -- a hook running after the
// detector's own MachineCrashed, say -- would resurrect what the crash
// dropped. Such acquisitions are dropped; the restarted incarnation makes
// a fresh graph of its own.
func (d *Detector) graphOf(t *sched.Task) *graph {
	inc := incOf(t)
	if !inc.Alive() {
		return nil
	}
	g := d.graphs[inc]
	if g == nil {
		g = &graph{
			adj:  map[int][]int{},
			at:   map[[2]int]*edgeAt{},
			held: map[*sched.Task][]heldLock{},
			rec:  map[int]bool{},
		}
		d.graphs[inc] = g
	}
	return g
}

// nodeOf is a sched.LockID's number within the run: the scheduler
// numbers a run's locks from 0 in first-seen order (deterministic for
// the seed), so a report reads the same in every process that runs it.
func nodeOf(id uint64) int {
	return int(id & nodeMask)
}

// nodeMask is the low half of a LockID: its number within the run.
const nodeMask = 1<<32 - 1

// incOf is the incarnation a task's acquisitions belong to: its
// machine's current one, or the run's own (the zero Inc) for a task of
// no machine.
func incOf(t *sched.Task) sched.Inc {
	if t == nil || t.Machine == nil {
		return sched.Inc{}
	}
	return t.Machine.Inc()
}

// findCycle is a depth-first walk from start over the graph's edges, in
// the order they were added (deterministic for the seed), for a path to
// any target. It returns the path, start first and the target last (the
// edge target -> start closes the cycle), or nil. The walk runs over the
// detector's scratch buffers (reused, cleared per search -- see the
// Detector's fields), and counts itself in d.searches.
func (d *Detector) findCycle(g *graph, start int, targets []int) []int {
	d.searches++
	clear(d.cycleTargets)
	for _, t := range targets {
		d.cycleTargets[t] = true
	}
	clear(d.cycleOnPath)
	d.cyclePath = append(d.cyclePath[:0], start)
	d.cycleOnPath[start] = true
	var dfs func(v int) []int
	dfs = func(v int) []int {
		for _, w := range g.adj[v] {
			if d.cycleOnPath[w] {
				continue
			}
			if d.cycleTargets[w] {
				return append(d.cyclePath, w)
			}
			d.cycleOnPath[w] = true
			d.cyclePath = append(d.cyclePath, w)
			if r := dfs(w); r != nil {
				return r
			}
			d.cyclePath = d.cyclePath[:len(d.cyclePath)-1]
		}
		return nil
	}
	return dfs(start)
}

// capturePCs is the acquisition's program counters: where an edge was
// first taken, as PCs and nothing else. Taken once per edge, the first
// time it's seen; the frames become text only when a finding is
// reported (site), so the capture is a runtime.Callers into a fixed
// slice -- no debug.Stack text on the run's path.
func capturePCs() []uintptr {
	var pcs [pcDepth]uintptr
	n := runtime.Callers(0, pcs[:])
	return slices.Clone(pcs[:n])
}

// site is pcs' taking site, "fn (file.go:line)": the first frame that is
// neither the kit's own (the lock path and the scheduler under it) nor
// the runtime's, and "" when the capture holds no such frame. The frame
// names carry no arguments and no addresses, so the site reads the same
// in every process that runs the seed.
func site(pcs []uintptr) string {
	frs := runtime.CallersFrames(pcs)
	for {
		f, more := frs.Next()
		if fn := f.Function; fn != "" && !isKitFrame(fn) && !strings.HasPrefix(fn, "runtime.") && !strings.HasPrefix(fn, "runtime/") {
			if f.File == "" {
				return fn
			}
			return fn + " (" + f.File + ":" + strconv.Itoa(f.Line) + ")"
		}
		if !more {
			return ""
		}
	}
}

// siteFunc is pcs' taking site's function name (the same frame site
// renders, without the file:line): what an excuse's names match. ""
// when the capture holds no frame outside the kit and the runtime.
func siteFunc(pcs []uintptr) string {
	frs := runtime.CallersFrames(pcs)
	for {
		f, more := frs.Next()
		if fn := f.Function; fn != "" && !isKitFrame(fn) && !strings.HasPrefix(fn, "runtime.") && !strings.HasPrefix(fn, "runtime/") {
			return fn
		}
		if !more {
			return ""
		}
	}
}

// at is a report's "at ..." site: the taking site, or a placeholder when
// the capture held nothing outside the kit and the runtime.
func at(pcs []uintptr) string {
	if s := site(pcs); s != "" {
		return s
	}
	return "(only the kit's and the runtime's frames)"
}

// kitFrames are the packages whose frames are hidden above the user's
// code (internal/sched's libraryPackages, plus this one). The white-box
// tests' acquire helper is hidden by its exact name too: a synthetic
// task's acquisition goes through it, and the site's real user code is
// the test's own function, not the helper (the helper's frame matches
// this entry exactly, so the package prefix above doesn't swallow it).
var kitFrames = []string{
	"github.com/prince776/go-dst-kit/internal/sched.",
	"github.com/prince776/go-dst-kit/internal/lockdep.",
	"github.com/prince776/go-dst-kit/internal/lockdep.acquire",
	"github.com/prince776/go-dst-kit/dst.",
	"github.com/prince776/go-dst-kit/internal/simworld.",
}

func isKitFrame(fn string) bool {
	for _, p := range kitFrames {
		if strings.HasPrefix(fn, p) {
			return true
		}
	}
	return false
}
