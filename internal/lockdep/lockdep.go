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
//     edge's first acquisition site: a search returns one cycle, and an
//     excuse that covers it excuses it only if the entry covers every
//     order of the region the new orders close cycles in (the locks
//     reachable from the new lock that reach the held ones), so an
//     excuse never hides another cycle through the same orders. Locks are
//     per instance: two different mutexes of the same type never share an
//     edge (a class-level ordering across instances is missed; Linux's
//     classes catch it, this doesn't).
//   - the observer knows a lock by its number in the run (sched.LockID
//     on the lock), never by the lock object: the detector's
//     bookkeeping holds no lock, so a lock a request is done with can be
//     freed while the run goes on.
//   - an excuse (Options.LockdepExcuse: function names joined by
//     " <-> ") quiets a cycle it fully covers: every recorded order of
//     the cycle records the pair of functions -- where the held lock
//     was taken, where the new one was -- and both functions of every
//     recorded pair match one of the entry's names, with every name
//     matching a function of the cycle's pairs. A cycle with any pair
//     outside the entry is reported as usual, so an excuse never hides
//     a different path that takes the same order (another function
//     holding the first lock is a different path); an excused cycle is
//     counted ("excused"), not a finding, and doesn't fail the seed. An
//     entry that excused nothing in the sweep is stale (a note, not a
//     failure). An edge keeps every distinct pair up to a cap; past it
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

	// maxSites bounds how many distinct pairs (where the held lock was
	// taken, where the new one was) one edge keeps. Past it the edge is
	// marked "more pairs" and is never excusable
	// ([lockdep-excuse-every-site]): an excuse names the pairs it
	// covers, and an unbounded set can't be checked against it.
	maxSites = 8

	// pcDepth is how many frames a new edge's capture holds. The kit's
	// lock path and the runtime's above the taking site are a handful of
	// frames; the first frame that is neither is the site.
	pcDepth = 32
)

// defaultEdges is the run's cap on distinct "held -> acquired" edges
// when the sweep doesn't set one (dsttest's Options.LockdepMaxOrders,
// -dst.lockdepmax): a long run of per-key locks can grow the graph
// without bound. 32768 leaves two locking-heavy workloads measured at
// 100 seeds (about 6,000 distinct orders each) at ~18% of it. At the cap
// the bookkeeping is 11 to 17 MB: an edge costs its map entries, the
// taking task's name, the program counters of its stack (up to pcDepth,
// 256 B) and, with excuses, up to maxSites site pairs; measured end to
// end (heap after GC, fresh lock pairs), about 330 B an order from a
// shallow stack and about 500 B from a 40-frame one, about 30 B more
// with excuses.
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
	nGraphs  int               // graphs made so far: the next one's number
	locks    int               // distinct locks seen, high-water (the scheduler numbers them from 0 in first-seen order)
	reported map[cycleKey]bool // the cycles judged, by graph, nodes and the pairs they recorded at the sighting
	findings []string          // rendered findings, in the order found, up to maxFindings
	nAll     int               // all findings, the uncapped ones counted too
	edges    int               // distinct edges recorded, across graphs
	capped   bool              // the edge cap is reached: later orders are not recorded
	// edgeCap is the run's cap on distinct edges (dsttest's
	// Options.LockdepMaxOrders, -dst.lockdepmax): defaultEdges when the
	// sweep set none.
	edgeCap int
	excuses []excuse // the run's excuse list (Options.LockdepExcuse), nil: none
	// siteNames caches the taking function of a captured stack, so a
	// run with excuses symbolizes each distinct stack once, not every
	// acquisition. Bounded (maxSiteNames); only a run with excuses fills it.
	siteNames map[[pcDepth]uintptr]string
	excused   int // cycles an excuse excused (counted, not findings)
	// pending are the cycles whose recorded pairs were all inside one
	// excuse when they formed, kept to re-judge at the report: a pair
	// taken afterwards (another path to the same order) shows the excuse
	// didn't cover the whole cycle, and it is a finding after all; a name
	// the run reaches afterwards completes the entry
	// ([lockdep-excuse-every-site]).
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
// covers. A cycle is excused by it when both functions of every
// recorded pair of every edge of the cycle match one of these names,
// and every name matches a function of a pair of the cycle
// ([lockdep-excuse-every-site]); an entry that excused nothing in the
// run is stale ([lockdep-excuse-stale]).
type excuse struct {
	names []string
	used  bool // the entry excused at least one cycle this run
}

// pendingCycle is a cycle whose region's recorded pairs were all inside
// one excuse when it formed: its nodes, the region's orders, the graph it
// lives in and its rendered text, for the report's re-judging against
// the run's last pairs.
type pendingCycle struct {
	cycle  []int
	region [][2]int // every order between the locks of the cycle's region, the new orders included: all must stay inside the entry
	g      *graph
	text   string // the finding's text, if it has to be reported after all
}

// cycleKey is a cycle sighting's identity: the graph it was found in
// (each process incarnation judges its own -- the same locks' cycle in
// another process, or in a restarted incarnation, has its own sites and
// pairs), the cycle's nodes rotated to its smallest, and the pairs its
// orders recorded at the sighting. The pairs are part of the identity so
// an excused cycle never marks a cycle through different functions as
// seen ([lockdep-excuse-every-site]). The graph is named by its number,
// never by the graph: a key is kept for the whole run and must not pin
// a dead incarnation's graph ([lockdep-report-caps]).
type cycleKey struct {
	g     int    // the graph's number (graph.id)
	rot   string // the cycle's nodes, rotated to the smallest: ",1,2,3"
	pairs string // every order's recorded pairs at the sighting, in cycle order: "holder>taker;..."
}

// graph is one process incarnation's view. Locks can't be shared across
// hosts and a restart begins afresh, so no edge ever crosses incarnations.
type graph struct {
	id   int                // its number in the run, for the cycle keys
	keys []cycleKey         // the cycles judged in it, dropped from the detector's set with the graph
	adj  map[int][]int      // node -> the nodes it was taken under, in the order the edges were added
	at   map[[2]int]*edgeAt // the edge's acquisitions: the first site, and every distinct one up to the cap
	held map[*sched.Task][]heldLock
	rec  map[int]bool // the locks already reported as recursively read-locked here
}

// edgeAt is an edge's sightings: the task and PCs of the first
// acquisition, then every distinct site pair -- where the held lock was
// taken, where the new one was -- up to maxSites. An excuse must name
// both ends of every recorded pair of every edge of a cycle, so a pair
// the cap dropped would make an excuse hide a path it doesn't know:
// past the cap the edge is "more pairs" and never excusable
// ([lockdep-excuse-every-site]). The PCs become "fn (file.go:line)"
// frames only when a finding is reported (site), so a new edge's capture
// costs a runtime.Callers into a small fixed slice, and the report never
// carries a raw address.
type edgeAt struct {
	by    string
	pcs   []uintptr
	pairs []sitePair // the distinct (holder, taker) pairs, first first
	more  bool       // a pair past maxSites was seen (and dropped): the edge is never excusable
}

// sitePair is one acquisition of an edge: where the held lock was taken
// (the holder) and where the new lock was taken (the taker), as
// function names. An entry's names match both ends
// ([lockdep-excuse-every-site]). A pair with an empty component is
// recorded like any other: an empty name matches nothing, so the edge
// is unexcusable rather than excused by its other pairs.
type sitePair struct {
	holder string
	taker  string
}

type heldLock struct {
	node int
	kind sched.LockKind
	// fn is where this lock was taken (the taking function's name): the
	// holder end of the pairs of edges taken under it. Captured only
	// when the run has excuses (an excuse is the only reader); "" then.
	fn string
}

// New makes a run's detector on the default edge cap
// (defaultEdges).
func New() *Detector {
	return &Detector{
		holders:      map[int][]*sched.Task{},
		graphs:       map[sched.Inc]*graph{},
		reported:     map[cycleKey]bool{},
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
	// An excuse matches the pair of functions of every recorded order,
	// so with excuses this acquisition captures where it happens: the
	// taker end of the edge's pairs, and the holder end of the edges
	// taken under it. Without excuses nothing reads the names, and the
	// capture is skipped: the run's path pays for it only when excuses
	// exist.
	var pcs []uintptr
	var fn string
	if d.excuses != nil {
		pcs, fn = d.captureNamed()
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
			g.held[t] = append(held, heldLock{node, kind, fn})
			d.holders[node] = append(d.holders[node], t)
			return
		}
	}
	if !tried {
		var targets []int
		for _, h := range held {
			if d.addEdge(g, h, node, t, pcs, fn) {
				targets = append(targets, h.node)
			}
		}
		if len(targets) > 0 {
			// A path from the lock back to one it was taken under closes
			// a cycle: a deadlock another schedule reaches. Only a new
			// edge can complete one -- a known edge's cycles were
			// searched when it was added ([lockdep-searches-new-edges]).
			d.reportCycles(g, node, targets)
		}
	}
	g.held[t] = append(held, heldLock{node, kind, fn})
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
		// The graph's pairs can grow no more, so its held cycles' verdicts
		// are final: settled now, they keep neither the graph nor its
		// sightings' keys for the rest of the run ([lockdep-report-caps]).
		d.settleGraph(g)
		for _, k := range g.keys {
			delete(d.reported, k)
		}
	}
	delete(d.graphs, m.Inc())
}

// addEdge records that "h.node was held when to was taken": the stack
// and the task once, the first time the edge is seen, and the
// (holder, taker) pair for every sighting up to the pair cap, when the
// run has excuses (only an excuse reads the pairs). It reports whether
// the edge is new -- just added: a known edge reports false however
// often it is seen, and past the run's edge cap nothing is recorded (the
// report says so).
func (d *Detector) addEdge(g *graph, h heldLock, to int, t *sched.Task, pcs []uintptr, fn string) bool {
	key := [2]int{h.node, to}
	if e, ok := g.at[key]; ok {
		// A known edge: no new stack kept, but the pair joins the edge's
		// set (an excuse must name both ends of every one of them); past
		// maxSites the edge is marked and never excusable
		// ([lockdep-excuse-every-site]), so a marked edge's sightings are
		// not even captured.
		if d.excuses != nil && !e.more {
			e.addPair(h.fn, fn)
		}
		return false
	}
	if d.edges >= d.edgeCap {
		d.capped = true
		return false
	}
	d.edges++
	if pcs == nil {
		pcs = capturePCs() // the finding text names the edge's first site
	}
	e := &edgeAt{by: t.String(), pcs: pcs}
	if d.excuses != nil {
		e.addPair(h.fn, fn)
	}
	g.at[key] = e
	g.adj[h.node] = append(g.adj[h.node], to)
	return true
}

// addPair records one acquisition of the edge as the pair (where the
// held lock was taken, where the new one was), if it's new and the cap
// isn't reached; past the cap the edge is "more pairs" and never
// excusable. An empty component is recorded like any other: it matches
// no name, so the edge is unexcusable rather than excused by its other
// pairs.
func (e *edgeAt) addPair(holder, taker string) {
	p := sitePair{holder, taker}
	if slices.Contains(e.pairs, p) {
		return
	}
	if len(e.pairs) >= maxSites {
		e.more = true
		return
	}
	e.pairs = append(e.pairs, p)
}

// reportCycles judges the cycles the new orders into node close: one
// search finds a cycle, and judgeCycle decides it. An excuse that covers
// the found cycle is not enough to excuse the new orders: another cycle
// through them may take an order the entry doesn't name, so the excuse
// must cover the whole region the new orders close cycles in (see
// judgeCycle, regionOrders) -- no rerun, no bound
// ([lockdep-excuse-every-site]).
func (d *Detector) reportCycles(g *graph, node int, targets []int) {
	path := d.findCycle(g, node, targets)
	if path == nil {
		return
	}
	d.judgeCycle(g, node, targets, path)
}

// regionOrders is every order between locks of the region the new orders
// (targets -> start) close cycles in: the locks reachable from start that
// can also reach a target -- two linear walks, forward from start and
// backward from the targets within what the first reached. Every cycle
// through a new order lies inside the region, so an entry covering all of
// its orders (the new ones included, both ends are in the region) covers
// every such cycle, with no enumeration of them. An order of the region
// on no cycle through the new orders makes the excuse fail too: the safe
// direction. The orders are in a deterministic order.
func regionOrders(g *graph, start int, targets []int) [][2]int {
	fwd := map[int]bool{start: true}
	order := []int{start} // the reachable locks, in discovery order
	for i := 0; i < len(order); i++ {
		for _, w := range g.adj[order[i]] {
			if !fwd[w] {
				fwd[w] = true
				order = append(order, w)
			}
		}
	}
	rev := map[int][]int{} // the reachable locks' orders, reversed
	for _, u := range order {
		for _, w := range g.adj[u] {
			rev[w] = append(rev[w], u)
		}
	}
	in := map[int]bool{}
	var queue []int
	for _, t := range targets {
		if fwd[t] && !in[t] {
			in[t] = true
			queue = append(queue, t)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, u := range rev[queue[i]] {
			if !in[u] {
				in[u] = true
				queue = append(queue, u)
			}
		}
	}
	var edges [][2]int
	for _, u := range order {
		if !in[u] {
			continue
		}
		for _, w := range g.adj[u] {
			if in[w] {
				edges = append(edges, [2]int{u, w})
			}
		}
	}
	return edges
}

// judgeCycle judges the cycle a search found for the new orders into node
// (from targets): its path (start first, closing back to it) rotated to
// its smallest node, and keyed with its graph and the pairs its orders
// recorded, so the same locks' cycle in another process -- or through
// different functions -- is judged on its own and an excused cycle never
// marks an uncovered one as seen. A cycle no excuse's pairs cover is a
// finding. One an entry's pairs cover is held pending only if that entry
// covers every order of the region (regionOrders) too: another cycle
// through the new orders may take an order the entry doesn't name, which
// the excuse must not hide; otherwise it is a finding (the found cycle
// is the one reported). A pending cycle is re-judged at the report
// against the run's last pairs (a pair taken afterwards can show the
// excuse didn't cover the whole order, and a name the run reaches
// afterwards can complete the entry; see Report).
func (d *Detector) judgeCycle(g *graph, node int, targets, path []int) {
	cycle := rotateCycle(path)
	key := cycleKeyOf(g, cycle)
	if d.reported[key] {
		return // judged already: a cycle is reported once
	}
	d.markReported(g, key)
	// An excuse with every recorded pair of the whole region inside it
	// holds the cycle as pending: the report re-judges it against the
	// run's last pairs -- a pair taken afterwards can show the excuse
	// didn't cover the whole order, and a name the run reaches afterwards
	// can still complete the entry ([lockdep-excuse-every-site]). With no
	// such excuse the cycle is a finding: pairs only ever accumulate
	// outside an entry.
	var region [][2]int
	partial := -1 // the first entry covering the found cycle but not the region
	for i := range d.excuses {
		if !d.excusePairsInside(&d.excuses[i], g, cycle) {
			continue
		}
		if region == nil {
			region = regionOrders(g, node, targets)
		}
		if d.regionInside(&d.excuses[i], g, region) {
			d.pending = append(d.pending, pendingCycle{cycle: cycle, region: region, g: g, text: cycleText(g, cycle)})
			return
		}
		if partial < 0 {
			partial = i
		}
	}
	if partial >= 0 {
		// The found cycle is covered but the region isn't: report a cycle
		// through an order the entry doesn't name, when one is cheap to
		// find, so the finding shows the real problem and not the covered
		// cycle beside it.
		if alt := d.uncoveredCycle(g, node, targets, region, &d.excuses[partial]); alt != nil {
			cycle = rotateCycle(alt)
			if altKey := cycleKeyOf(g, cycle); altKey != key {
				if d.reported[altKey] {
					return
				}
				d.markReported(g, altKey)
			}
		}
	}
	d.add(cycleText(g, cycle))
}

// markReported notes a judged cycle, and in its graph, so the crash that
// ends the graph drops the note with it.
func (d *Detector) markReported(g *graph, key cycleKey) {
	d.reported[key] = true
	g.keys = append(g.keys, key)
}

// maxUncoveredTries bounds how many of a region's uncovered orders
// uncoveredCycle tries to route a cycle through before it gives up (the
// finding is then the found cycle).
const maxUncoveredTries = 16

// uncoveredCycle looks for a cycle through the new orders (targets ->
// node) that takes an order of the region the entry e doesn't cover: a
// path from node to the order's start, the order, and a path from its end
// to a target, the two sharing no lock. A heuristic (two linear walks per
// order, no enumeration): nil when none turns up, and the found cycle is
// reported instead. The path is in findCycle's form: node first, a target
// last.
func (d *Detector) uncoveredCycle(g *graph, node int, targets []int, region [][2]int, e *excuse) []int {
	tries := 0
	for _, k := range region {
		if d.regionInside(e, g, [][2]int{k}) {
			continue
		}
		if tries++; tries > maxUncoveredTries {
			return nil
		}
		u, v := k[0], k[1]
		p1 := []int{node}
		if u != node {
			if p1 = slices.Clone(d.findPath(g, node, []int{u}, nil)); p1 == nil {
				continue
			}
		}
		if v == node {
			if slices.Contains(targets, u) {
				return p1
			}
			continue
		}
		if slices.Contains(p1, v) {
			continue
		}
		if slices.Contains(targets, v) {
			return append(p1, v)
		}
		if p2 := d.findPath(g, v, targets, p1); p2 != nil {
			return append(p1, p2...)
		}
	}
	return nil
}

// rotateCycle is a found path (start first, closing back to it) as the
// cycle's nodes rotated to its smallest.
func rotateCycle(path []int) []int {
	i := 0
	for j, v := range path {
		if v < path[i] {
			i = j
		}
	}
	cycle := make([]int, 0, len(path))
	cycle = append(cycle, path[i:]...)
	return append(cycle, path[:i]...)
}

// cycleKeyOf is a cycle sighting's identity: its graph, its nodes
// rotated to the smallest and the pairs its orders recorded now, so the
// same locks' cycle in another process -- or through different functions
// -- is judged on its own and an excused cycle never marks an uncovered
// one as seen.
func cycleKeyOf(g *graph, cycle []int) cycleKey {
	var rot, pk strings.Builder
	for _, v := range cycle {
		fmt.Fprintf(&rot, ",%d", v)
	}
	for i := range cycle {
		from, to := cycle[i], cycle[(i+1)%len(cycle)]
		if e := g.at[[2]int{from, to}]; e != nil {
			for _, p := range e.pairs {
				fmt.Fprintf(&pk, "%s>%s;", p.holder, p.taker)
			}
		}
	}
	return cycleKey{g: g.id, rot: rot.String(), pairs: pk.String()}
}

// cycleText is a cycle's finding text. It starts at the edge whose site
// reads smallest (ties: the next edges' sites, then the node numbers),
// not at the lowest lock number: numbers are first-seen order in a run,
// so seeds that meet the same cycle's locks in another order would
// otherwise print it from another edge, and its Signature (the first
// line) would split one bug in two ([lockdep-cycle-canonical]).
func cycleText(g *graph, cycle []int) string {
	sites := make([]string, len(cycle))
	for i := range cycle {
		sites[i] = at(g.at[[2]int{cycle[i], cycle[(i+1)%len(cycle)]}].pcs)
	}
	start := 0
	for r := 1; r < len(cycle); r++ {
		for k := range cycle {
			a, b := sites[(r+k)%len(cycle)], sites[(start+k)%len(cycle)]
			if a != b {
				if a < b {
					start = r
				}
				break
			}
		}
	}
	var b strings.Builder
	b.WriteString("lock order inversion: this run took these locks in a cycle of orders, so a schedule between its steps deadlocks (this one didn't): ")
	for k := range cycle {
		i := (start + k) % len(cycle)
		if k > 0 {
			b.WriteString("; ")
		}
		from, to := cycle[i], cycle[(i+1)%len(cycle)]
		e := g.at[[2]int{from, to}]
		fmt.Fprintf(&b, "L%d -> L%d, first taken by %s at %s", from, to, e.by, sites[i])
	}
	return b.String()
}

// excusePairsInside reports whether both functions of every recorded
// pair of every edge of the cycle match one of the entry's names --
// the half of the every-site rule pairs can only ever fail, since
// pairs accumulate: a cycle with a pair outside the entry is a finding
// for good. The other half (every name matching a function of a pair)
// can still complete as the run goes -- a named function may take its
// part of the cycle only after the cycle closed -- so it is judged at
// the report (excuseCovers, via settle). An edge past its pair cap
// ("more pairs") can never be checked fully, so no cycle through it is
// excusable.
func (d *Detector) excusePairsInside(e *excuse, g *graph, cycle []int) bool {
	for i := range cycle {
		edge := g.at[[2]int{cycle[i], cycle[(i+1)%len(cycle)]}]
		if edge == nil || edge.more {
			return false // an unchecked pair could be outside the entry
		}
		for _, p := range edge.pairs {
			if matchName(e.names, p.holder) < 0 || matchName(e.names, p.taker) < 0 {
				return false // a pair outside the entry: the excuse would hide a path
			}
		}
	}
	return true
}

// regionInside reports whether both functions of every recorded pair of
// every order of the region match one of the entry's names (an order past
// its pair cap never does): the entry covers everything the new orders
// can close a cycle through.
func (d *Detector) regionInside(e *excuse, g *graph, region [][2]int) bool {
	for _, k := range region {
		edge := g.at[k]
		if edge == nil || edge.more {
			return false
		}
		for _, p := range edge.pairs {
			if matchName(e.names, p.holder) < 0 || matchName(e.names, p.taker) < 0 {
				return false
			}
		}
	}
	return true
}

// excuseCovers reports whether excuse e covers the whole cycle: both
// functions of every recorded pair of every edge match one of the
// entry's names, and every name matches a function of a pair of the
// cycle. Judged at the report, against the run's last pairs
// ([lockdep-excuse-every-site]).
func (d *Detector) excuseCovers(e *excuse, g *graph, cycle []int) bool {
	if !d.excusePairsInside(e, g, cycle) {
		return false
	}
	used := make([]bool, len(e.names)) // the entry's names a function of the cycle matched
	for i := range cycle {
		edge := g.at[[2]int{cycle[i], cycle[(i+1)%len(cycle)]}]
		for _, p := range edge.pairs {
			used[matchName(e.names, p.holder)] = true
			used[matchName(e.names, p.taker)] = true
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
// one excused something. An entry unused by this run is not yet stale:
// the sweep's note is over the whole sweep, so the summary subtracts
// the entries UsedExcuses lists from these.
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

// UsedExcuses is the entries of the run's excuse list that excused at
// least one cycle, each as written: the sweep's stale note ([lockdep-
// excuse-stale]) is the entries no seed in it used, so a seed's used
// entries keep an entry another seed never reached from being reported
// stale.
func (d *Detector) UsedExcuses() []string {
	d.settle()
	var out []string
	for _, e := range d.excuses {
		if e.used {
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

// settle re-judges the pending cycles against the run's last pairs:
// every recorded pair was inside one excuse when the cycle formed, but
// a pair taken afterwards (a path to the same order the entry doesn't
// name) means it never covered the whole cycle, and a name the run
// reaches afterwards completes the entry; the cycle is a finding or
// excused at the report, whichever the run's record says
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
		d.judgePending(p)
	}
}

// settleGraph settles the pending cycles of one graph, the one a crash
// ends: its pairs are final.
func (d *Detector) settleGraph(g *graph) {
	kept := d.pending[:0]
	for _, p := range d.pending {
		if p.g == g {
			d.judgePending(p)
		} else {
			kept = append(kept, p)
		}
	}
	clear(d.pending[len(kept):]) // no stale pointer to the graph past the kept ones
	d.pending = kept
}

// judgePending is a held cycle's verdict against its graph's pairs now:
// excused (counted, its entry used) when an entry still covers it and its
// region, a finding otherwise.
func (d *Detector) judgePending(p pendingCycle) {
	for i := range d.excuses {
		if d.excuseCovers(&d.excuses[i], p.g, p.cycle) && d.regionInside(&d.excuses[i], p.g, p.region) {
			d.excuses[i].used = true
			d.excused++
			return
		}
	}
	d.add(p.text)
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
		d.nGraphs++
		g = &graph{
			id:   d.nGraphs,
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
// edge target -> start closes the cycle), or nil. Counts itself in
// d.searches.
func (d *Detector) findCycle(g *graph, start int, targets []int) []int {
	d.searches++
	return d.findPath(g, start, targets, nil)
}

// findPath is the walk behind findCycle: a path from start to any of
// goals, never through a blocked lock. It runs over the detector's
// scratch buffers (reused, cleared per search -- see the Detector's
// fields); the path is the buffer's until the next walk.
func (d *Detector) findPath(g *graph, start int, goals, blocked []int) []int {
	clear(d.cycleTargets)
	for _, t := range goals {
		d.cycleTargets[t] = true
	}
	clear(d.cycleOnPath)
	for _, b := range blocked {
		d.cycleOnPath[b] = true
	}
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

// maxSiteNames bounds the siteNames cache (a few hundred bytes an entry).
const maxSiteNames = 4096

// captureNamed is a run-with-excuses capture: the acquisition's PCs
// and the taking function's name, symbolized once per distinct stack.
// The PC slice is nil for a cached stack (the caller keeps no copy: a
// new edge captures its own, for the finding's text).
func (d *Detector) captureNamed() ([]uintptr, string) {
	var key [pcDepth]uintptr
	n := runtime.Callers(0, key[:])
	if fn, ok := d.siteNames[key]; ok {
		return nil, fn
	}
	pcs := slices.Clone(key[:n])
	fn := siteFunc(pcs)
	if d.siteNames == nil {
		d.siteNames = map[[pcDepth]uintptr]string{}
	}
	if len(d.siteNames) < maxSiteNames {
		d.siteNames[key] = fn
	}
	return pcs, fn
}

// capturePCs is the acquisition's program counters: where a lock was
// taken, as PCs and nothing else. A new edge keeps its first capture
// for the finding's text; a run with excuses captures every acquisition
// (the excuse matches the taking functions' names). The frames become
// text only when a finding is reported (site), so the capture is a
// runtime.Callers into a fixed slice -- no debug.Stack text on the run's
// path.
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
// renders, without the file:line): the taker end of the pairs an
// excuse's names match. "" when the capture holds no frame outside the
// kit and the runtime.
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
// code (internal/sched's libraryPackages, plus dst's, simworld's and
// this one). The package prefix swallows this package's own frames too,
// the white-box tests' included: a synthetic task's acquisition shows
// its runner (testing.tRunner) as the site, not the test function.
var kitFrames = []string{
	"github.com/prince776/go-dst-kit/internal/sched.",
	"github.com/prince776/go-dst-kit/internal/lockdep.",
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
