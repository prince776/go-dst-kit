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
//   - a cycle in a process incarnation's graph is a finding, each
//     distinct cycle reported once, with every edge's first acquisition
//     site. Locks are per instance: two different mutexes of the same
//     type never share an edge (a class-level ordering across instances
//     is missed; Linux's classes catch it, this doesn't).
//   - an RLock counts as a lock: read-read cycles can deadlock once a
//     writer queues, so they are reported (conservatively: an RWMutex
//     that never sees a writer can't).
//   - a goroutine read-locking an RWMutex it already read-locks is its
//     own finding: a writer arriving between the two deadlocks it.
//   - the graph is per process incarnation: no edge crosses hosts or
//     incarnations, so a restart begins fresh, and a package-level lock
//     shared by several processes records each acquiring task's own
//     order, never a false cycle mixing two processes'.
//   - a machine's crash or kill drops that machine's graph and its
//     tasks' held sets: killed goroutines run no defers, so their
//     unlocks never come.
//   - an RWMutex read-locked by several goroutines at once tracks each
//     holder's hold separately; an unlock from another goroutine than
//     the holder's (Go allows it) removes the earliest holder's hold; a
//     goroutine that ends while holding locks leaves the bookkeeping with
//     it.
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
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/prince776/go-dst-kit/internal/sched"
)

const (
	maxFindings = 100 // findings kept and reported per run

	// pcDepth is how many frames a new edge's capture holds. The kit's
	// lock path and the runtime's above the taking site are a handful of
	// frames; the first frame that is neither is the site.
	pcDepth = 32
)

// maxEdges is the run's cap on distinct "held -> acquired" edges: a long
// run of per-key locks can grow the graph without bound. 32768 keeps the
// graph near ~10-15 MB at the cap (an edge costs its map entry, the
// taking task's name and a few hundred bytes of PCs: roughly 400 B, so
// 32768 edges bound the graph near 13 MB), while leaving the two forks
// measured at 100 seeds (pebble 6014, rosedb 5864 distinct orders) at
// ~18% of it. A var, so tests can run past a small cap
// (SetEdgeCapForTest).
var maxEdges = 32768

// SetEdgeCapForTest lowers or restores the run's edge cap and returns
// the old value: a test of the cap's note runs a seed past a small cap
// instead of past 32768 orders. Test-only; internal/lockdep is
// internal, so this is no public API.
func SetEdgeCapForTest(n int) int {
	old := maxEdges
	maxEdges = n
	return old
}

// Stats is a run's lockdep numbers, for the seed's record: the sweep's
// one-line summary (max locks, max orders, findings) and the edge cap's
// note are built from every seed's.
type Stats struct {
	On       bool // detection ran for the seed
	Locks    int  // distinct lock instances seen (the report's L numbers)
	Orders   int  // distinct "held -> acquired" orders recorded
	Findings int  // findings, past the findings' cap counted too
	Capped   bool // the edge cap was reached: later orders unrecorded
	Cap      int  // the run's edge cap
}

// Stats is the run's numbers so far.
func (d *Detector) Stats() Stats {
	return Stats{On: true, Locks: len(d.labelAt), Orders: d.edges, Findings: d.nAll, Capped: d.capped, Cap: maxEdges}
}

// Detector collects one run's lock orders. simworld makes one per run
// and sets it on the scheduler (SetLockObserver) while the option is
// on; without one, dst's lock primitives observe nothing.
type Detector struct {
	holders  map[any][]*sched.Task // the lock instance -> its holders now, run-wide, in acquisition order: a write lock has one holder at a time; an RWMutex read-locked by several has each
	graphs   map[sched.Inc]*graph
	labels   map[any]int     // the lock instance -> its number in reports, in first-seen order
	labelAt  []label         // the number's identity: type's name
	reported map[string]bool // the cycles found, by their nodes rotated to the smallest
	findings []string        // rendered findings, in the order found, up to maxFindings
	nAll     int             // all findings, the uncapped ones counted too
	edges    int             // distinct edges recorded, across graphs
	capped   bool            // the edge cap is reached: later orders are not recorded
}

// label is a lock's report identity: its type's name, its number the
// Detector's labels map gives it.
type label struct {
	typ string
}

// graph is one process incarnation's view. Locks can't be shared across
// hosts and a restart begins afresh, so no edge ever crosses incarnations.
type graph struct {
	adj  map[int][]int     // node -> the nodes it was taken under, in the order the edges were added
	at   map[[2]int]edgeAt // the edge's first acquisition: who, and where
	held map[*sched.Task][]heldLock
	rec  map[any]bool // the locks already reported as recursively read-locked here
}

// edgeAt is an edge's first sighting: the task that first took the lock
// under the from-lock, and the acquisition's program counters. The PCs
// become "fn (file.go:line)" frames only when a finding is reported
// (site), so a new edge's capture costs a runtime.Callers into a small
// fixed slice, and the report never carries a raw address.
type edgeAt struct {
	by  string
	pcs []uintptr
}

type heldLock struct {
	lock any
	kind sched.LockKind
}

// New makes a run's detector.
func New() *Detector {
	return &Detector{
		holders:  map[any][]*sched.Task{},
		graphs:   map[sched.Inc]*graph{},
		labels:   map[any]int{},
		reported: map[string]bool{},
	}
}

// Acquire records a lock the simulated goroutine t has just taken: kind
// says which, tried whether it was a TryLock that succeeded (no edge
// into the lock: it could not have blocked). Callbacks between steps
// never get here: dst observes goroutines only.
func (d *Detector) Acquire(t *sched.Task, lock any, kind sched.LockKind, tried bool) {
	if t == nil {
		return
	}
	g := d.graphOf(t)
	held := g.held[t]
	for _, h := range held {
		if h.lock == lock {
			// A goroutine takes a lock it already holds. A write lock of
			// a write-held one never gets here (the run deadlocks and
			// reports that first); what arrives is a read lock of a
			// read-locked RWMutex: its own finding, a writer queueing
			// between the two would deadlock it. No edge into the lock.
			if kind == sched.LockRead {
				d.recursiveRead(g, lock, t)
			}
			g.held[t] = append(held, heldLock{lock, kind})
			d.holders[lock] = append(d.holders[lock], t)
			return
		}
	}
	if !tried {
		n := d.label(lock)
		var targets []int
		for _, h := range held {
			if d.addEdge(g, h.lock, lock, t) {
				targets = append(targets, d.labels[h.lock])
			}
		}
		if len(targets) > 0 {
			// A path from the lock back to one it was taken under closes
			// a cycle: a deadlock another schedule reaches.
			if path := findCycle(g, n, targets); path != nil {
				d.reportCycle(g, path)
			}
		}
	}
	g.held[t] = append(held, heldLock{lock, kind})
	d.holders[lock] = append(d.holders[lock], t)
}

// Release records an Unlock/RUnlock of lock by t, who may be no task (a
// callback between steps releasing what a goroutine took) and not the
// holder's goroutine (Go lets another goroutine unlock, and the
// bookkeeping must not corrupt). The lock leaves t's own held set when t
// holds it; otherwise it leaves the earliest holder's (the index is in
// acquisition order, so the fallback is deterministic): a read lock
// several goroutines hold at once is released by each without touching
// the others' sets. The edges stay: an order once taken is an order the
// run proved possible.
func (d *Detector) Release(t *sched.Task, lock any) {
	if t != nil {
		if g := d.graphs[incOf(t)]; g != nil {
			held := g.held[t]
			for i := len(held) - 1; i >= 0; i-- {
				if held[i].lock == lock {
					g.held[t] = slices.Delete(held, i, i+1)
					d.unhold(lock, t)
					return
				}
			}
		}
	}
	// Not t's hold: an unlock by another goroutine (L8), or a callback's.
	// The earliest holder's bookkeeping goes with it.
	hs := d.holders[lock]
	if len(hs) == 0 {
		return // not tracked: a callback's own lock, or one its holder's bookkeeping ended with
	}
	h := hs[0]
	if g := d.graphs[incOf(h)]; g != nil {
		held := g.held[h]
		for i := len(held) - 1; i >= 0; i-- {
			if held[i].lock == lock {
				g.held[h] = slices.Delete(held, i, i+1)
				break
			}
		}
	}
	d.unhold(lock, h)
}

// unhold removes one of t's holds of lock from the index.
func (d *Detector) unhold(lock any, t *sched.Task) {
	hs := d.holders[lock]
	for i, h := range hs {
		if h == t {
			d.holders[lock] = slices.Delete(hs, i, i+1)
			break
		}
	}
	if len(d.holders[lock]) == 0 {
		delete(d.holders, lock)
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
		d.unhold(h.lock, t)
	}
	delete(g.held, t)
}

// MachineCrashed records that m has crashed or been killed (its Exit
// too): its goroutines run no more defers, so their unlocks never come.
// The machine's graph goes, and with it its tasks' held sets; the locks
// they held stay locked (state shared with a dead process, which the run
// reports on its own), and a restart begins a fresh graph.
func (d *Detector) MachineCrashed(m *sched.Machine) {
	for lock, hs := range d.holders {
		kept := hs[:0:0] // a fresh slice: nothing else may share the old one's backing
		for _, h := range hs {
			if h.Machine != m {
				kept = append(kept, h)
			}
		}
		if len(kept) == 0 {
			delete(d.holders, lock)
		} else {
			d.holders[lock] = kept
		}
	}
	delete(d.graphs, m.Inc())
}

// addEdge records that "from was held when to was taken": the stack and
// the task once, the first time the edge is seen; a known edge costs a
// map lookup, no stack walk. It reports whether the edge is in the graph
// afterwards (whether it was known or just added): past the run's edge
// cap no more edges are recorded, and the report says so.
func (d *Detector) addEdge(g *graph, from, to any, t *sched.Task) bool {
	f, n := d.label(from), d.label(to)
	key := [2]int{f, n}
	if _, ok := g.at[key]; ok {
		return true
	}
	if d.edges >= maxEdges {
		d.capped = true
		return false
	}
	d.edges++
	g.at[key] = edgeAt{by: t.String(), pcs: capturePCs()}
	g.adj[f] = append(g.adj[f], n)
	return true
}

// reportCycle keeps a cycle as a finding, once per run: the path (start
// first, closing back to it) rotated to its smallest node, so the same
// cycle found through another of its edges is the same finding.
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
	b.WriteString("lock order inversion: this run took these locks in a cycle of orders, so a schedule between its steps deadlocks (this one didn't):")
	for i := range cycle {
		from, to := cycle[i], cycle[(i+1)%len(cycle)]
		e := g.at[[2]int{from, to}]
		fmt.Fprintf(&b, "\n  L%d (%s) -> L%d (%s), first taken by %s at %s",
			from, d.labelAt[from].typ, to, d.labelAt[to].typ, e.by, at(e.pcs))
	}
	d.add(b.String())
}

// recursiveRead records a goroutine read-locking an RWMutex it already
// read-locks, once per lock per incarnation: a writer arriving between
// the two read locks deadlocks the goroutine (a known Go footgun).
func (d *Detector) recursiveRead(g *graph, lock any, t *sched.Task) {
	if g.rec[lock] {
		return
	}
	g.rec[lock] = true
	n := d.label(lock)
	d.add(fmt.Sprintf("recursive read lock: L%d (%s) was read-locked by %s while it already held it read, at %s: a writer arriving between the two read locks would deadlock the goroutine",
		n, d.labelAt[n].typ, t.String(), at(capturePCs())))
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

// Report renders the run's findings for the end-of-seed failure, and ""
// when there are none: the cap's "and N more", and, when the graph hit
// its edge cap, the note that later orders went unrecorded (a run past
// it may have missed inversions). The edge cap alone doesn't fail a
// seed: it is a note on a report, not a finding.
func (d *Detector) Report() string {
	if d.nAll == 0 {
		return ""
	}
	var b strings.Builder
	if d.nAll == 1 {
		b.WriteString("lockdep: 1 lock-order finding:")
	} else {
		fmt.Fprintf(&b, "lockdep: %d lock-order findings:", d.nAll)
	}
	for i, f := range d.findings {
		fmt.Fprintf(&b, "\n\n%d. %s", i+1, f)
	}
	if d.nAll > len(d.findings) {
		fmt.Fprintf(&b, "\n\n... and %d more (the report caps at %d findings).", d.nAll-len(d.findings), maxFindings)
	}
	if d.capped {
		fmt.Fprintf(&b, "\n\nnote: the lock graph reached its cap of %d edges; later lock orders were not recorded, so inversions after that point may be missed.", maxEdges)
	}
	return b.String()
}

// graphOf is t's incarnation's graph, made if this is its first hold. A
// task lives within one incarnation (a crash kills its machine's tasks),
// so its graph never changes under it.
func (d *Detector) graphOf(t *sched.Task) *graph {
	inc := incOf(t)
	g := d.graphs[inc]
	if g == nil {
		g = &graph{
			adj:  map[int][]int{},
			at:   map[[2]int]edgeAt{},
			held: map[*sched.Task][]heldLock{},
			rec:  map[any]bool{},
		}
		d.graphs[inc] = g
	}
	return g
}

// label is the lock's report identity, numbered the first time it's
// seen: deterministic for the seed (first-seen order), so a report reads
// the same in every process that runs it.
func (d *Detector) label(lock any) int {
	if id, ok := d.labels[lock]; ok {
		return id
	}
	typ := "?"
	if t := reflect.TypeOf(lock); t != nil {
		typ = t.String()
	}
	id := len(d.labelAt)
	d.labels[lock] = id
	d.labelAt = append(d.labelAt, label{typ})
	return id
}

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
// edge target -> start closes the cycle), or nil.
func findCycle(g *graph, start int, targets []int) []int {
	isTarget := make(map[int]bool, len(targets))
	for _, t := range targets {
		isTarget[t] = true
	}
	path := []int{start}
	onPath := map[int]bool{start: true}
	var dfs func(v int) []int
	dfs = func(v int) []int {
		for _, w := range g.adj[v] {
			if onPath[w] {
				continue
			}
			if isTarget[w] {
				return append(path, w)
			}
			onPath[w] = true
			path = append(path, w)
			if r := dfs(w); r != nil {
				return r
			}
			path = path[:len(path)-1]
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

// at is a report's "at ..." site: the taking site, or a placeholder when
// the capture held nothing outside the kit and the runtime.
func at(pcs []uintptr) string {
	if s := site(pcs); s != "" {
		return s
	}
	return "(only the kit's and the runtime's frames)"
}

// kitFrames are the packages whose frames are hidden above the user's
// code (internal/sched's libraryPackages, plus this one).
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
