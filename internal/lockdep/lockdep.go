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
// Caps: findings are reported up to a cap (the rest counted, "and N
// more"), and the graph's edges up to another, past which no edges are
// recorded and the report says so rather than run on.
package lockdep

import (
	"fmt"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// The caps: a long run of per-key locks can grow the graph without
// bound, and past a hundred findings a seed's report is noise; both
// stop and say so in the report.
const (
	maxFindings = 100  // findings kept and reported per run
	maxEdges    = 8192 // distinct "held -> acquired" edges recorded per run
)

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
// under the from-lock, and its stack with the kit's frames stripped.
type edgeAt struct {
	by    string
	stack string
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
	g.at[key] = edgeAt{by: t.String(), stack: captureStack()}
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
			from, d.labelAt[from].typ, to, d.labelAt[to].typ, e.by, firstLine(e.stack))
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
		n, d.labelAt[n].typ, t.String(), firstLine(captureStack())))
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

// captureStack is the acquisition's stack with the kit's own frames
// stripped, the user's code first: where an edge was first taken. Taken
// once per edge, the first time it's seen.
func captureStack() string {
	lines := strings.Split(strings.TrimSpace(string(debug.Stack())), "\n")
	var out []string
	for i := 1; i+1 < len(lines); i += 2 {
		fn := lines[i]
		// The capture machinery itself (runtime/debug.Stack and its
		// runtime/ internals) goes with the kit's frames above the
		// user's code.
		if len(out) == 0 && (isKitFrame(fn) || strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "runtime/")) {
			continue // the kit's frames above the user's code
		}
		if strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/internal/sched.(*Task).main") {
			break // the run's own frames below the user's code
		}
		out = append(out, fn, lines[i+1])
	}
	return strings.Join(out, "\n")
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

// firstLine is a stack's first frame with its site -- the function and
// its file:line, "fn (file.go:123)" -- the actionable line of a report:
// the site an edge or a recursive read was first seen at.
func firstLine(stack string) string {
	i := strings.IndexByte(stack, '\n')
	if i < 0 {
		return stack
	}
	site := strings.TrimSpace(stack[i+1:])
	if k := strings.Index(site, " +0x"); k >= 0 {
		site = site[:k] // the frame's program counter, not part of the site
	}
	if site == "" {
		return stack[:i]
	}
	fn := stack[:i]
	// A func literal's name carries its address, which changes between
	// runs: the report is deterministic for the seed, so it goes.
	if k := strings.LastIndex(fn, "(0x"); k >= 0 && strings.HasSuffix(fn, "?)") {
		fn = fn[:k]
	}
	return fn + " (" + site + ")"
}
