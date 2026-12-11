package lockdep

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// White-box tests of the detector's bookkeeping, with synthetic tasks (a
// nil Machine: the zero Inc's graph, and Task.String never reaches a
// scheduler). The planted end-to-end tests, and the laws these verify,
// are in dsttest; a machine task here acquires only while holding nothing
// (Task.String dereferences a real task's scheduler), so every edge is
// added by a nil-Machine task.
//
// These verify the Detector's methods. The wiring that calls them (the
// scheduler's finish() calling TaskEnd, the machine's crash hook calling
// MachineCrashed) has no test that can fail on its removal: a dead
// goroutine's leftover entries are read by no later bookkeeping (a fresh
// goroutine is a fresh Task, a restart a fresh Inc), so dropping the
// calls only grows memory, it changes no run's outcome. What the wiring
// is for (the bookkeeping going with the dead goroutine) is what these
// tests prove the methods do.

// task is a synthetic goroutine of no machine.
func task(name string) *sched.Task { return &sched.Task{ID: 1, Name: name} }

// lock is a lock instance: a distinct allocation, typed as the report
// names it.
func lock() any { return new(int) }

func acquire(d *Detector, t *sched.Task, l any) { d.Acquire(t, l, sched.LockPlain, false) }

// Verifies: [lockdep-reports-inversions]
// Fails if: a cycle of "acquired while holding" orders is not reported,
// a path that is no cycle is, the same cycle is reported twice, or the
// report doesn't name both locks and where each order was first taken.
func TestCycleReported(t *testing.T) {
	d := New()
	a, b := lock(), lock()
	t1, t2 := task("g1"), task("g2")
	// A path is not a cycle: g1 holds a and takes b.
	acquire(d, t1, a)
	acquire(d, t1, b)
	if len(d.findings) != 0 {
		t.Fatalf("a path reported as a cycle: %v", d.findings)
	}
	// g2 holds b and takes a: the edge b->a closes the cycle, reported
	// when that last edge is added.
	acquire(d, t2, b)
	acquire(d, t2, a)
	if len(d.findings) != 1 || d.nAll != 1 {
		t.Fatalf("the cycle a->b->a not reported once: %d findings, %v", d.nAll, d.findings)
	}
	f := d.findings[0]
	for _, want := range []string{"lock order inversion", "*int", "g1", "g2", "first taken by"} {
		if !strings.Contains(f, want) {
			t.Errorf("the finding doesn't say %q:\n%s", want, f)
		}
	}
	// The same cycle found through another of its edges is the same
	// finding: g3 holds b (a fresh task of the same run) and takes a.
	g3 := task("g3")
	acquire(d, g3, b)
	acquire(d, g3, a)
	if len(d.findings) != 1 || d.nAll != 1 {
		t.Fatalf("the cycle reported twice: %d findings", d.nAll)
	}
	// A report with one finding says so in the singular, and renders it.
	if rep := d.Report(); !strings.Contains(rep, "lockdep: 1 lock-order finding:") || !strings.Contains(rep, "1. lock order inversion") {
		t.Errorf("report:\n%s", rep)
	}

	// A 3-cycle: g1 takes y under x, g2 takes z under y, g3 takes x
	// under z -- the last edge closes it, and all three orders are named.
	d3 := New()
	x, y, z := lock(), lock(), lock()
	a1, a2, a3 := task("h1"), task("h2"), task("h3")
	acquire(d3, a1, x)
	acquire(d3, a1, y)
	acquire(d3, a2, y)
	acquire(d3, a2, z)
	acquire(d3, a3, z)
	acquire(d3, a3, x)
	if len(d3.findings) != 1 {
		t.Fatalf("the 3-cycle not reported once: %d findings, %v", d3.nAll, d3.findings)
	}
	if n := strings.Count(d3.findings[0], "->"); n != 3 {
		t.Errorf("the 3-cycle names %d orders, want 3:\n%s", n, d3.findings[0])
	}

	// A nil task (a callback between steps) records nothing.
	d4 := New()
	d4.Acquire(nil, lock(), sched.LockPlain, false)
	if len(d4.holders) != 0 || len(d4.graphs) != 0 || d4.nAll != 0 {
		t.Fatal("a nil task recorded something")
	}
}

// Verifies: [lockdep-tryleaves-no-edge]
// Fails if: a successful TryLock adds an edge into the lock (an order
// closed only through a try reported), or none out of it (an order taken
// under a try-held lock missed).
func TestTryLockNoEdge(t *testing.T) {
	d := New()
	a, b := lock(), lock()
	t1, t2 := task("g1"), task("g2")
	// g1 try-locks a (it succeeds: no edge into a), then takes b: the
	// edge a->b is real -- the try-held lock joins the held set.
	d.Acquire(t1, a, sched.LockPlain, true)
	acquire(d, t1, b)
	// g2 takes b, then try-locks a (free: it succeeds). An edge into a
	// try-locked lock would close a->b->a here; there is none, so no
	// finding: this order could not deadlock.
	acquire(d, t2, b)
	d.Acquire(t2, a, sched.LockPlain, true)
	if len(d.findings) != 0 {
		t.Fatalf("a TryLock-only order reported: %v", d.findings)
	}
	// The outgoing edge from the try-held lock is real: g3 takes b, then
	// a blocking, closing a->b->a -- a deadlock a schedule reaches.
	g3 := task("g3")
	acquire(d, g3, b)
	acquire(d, g3, a)
	if len(d.findings) != 1 {
		t.Fatalf("the cycle through the try-held lock not reported: %d findings", d.nAll)
	}
	if f := d.findings[0]; !strings.Contains(f, "g1") {
		t.Errorf("the a->b edge doesn't name its first taker (g1, under its try-locked a):\n%s", f)
	}
}

// Verifies: [lockdep-recursive-read]
// Fails if: a goroutine read-locking an RWMutex it already read-locks is
// not reported, is reported more than once per lock, or read-locking a
// second instance (or re-locking after an unlock) is.
func TestRecursiveRead(t *testing.T) {
	d := New()
	rw := new(sync.RWMutex)
	t1 := task("g1")
	d.Acquire(t1, rw, sched.LockRead, false)
	d.Acquire(t1, rw, sched.LockRead, false) // recursive: its own finding
	if len(d.findings) != 1 || !strings.Contains(d.findings[0], "recursive read lock") {
		t.Fatalf("the recursive read lock not reported: %v", d.findings)
	}
	// A third read lock: the same finding, not another (once per lock
	// per incarnation).
	d.Acquire(t1, rw, sched.LockRead, false)
	if d.nAll != 1 || len(d.findings) != 1 {
		t.Fatalf("the recursive read lock reported %d times", d.nAll)
	}
	// Safe twins: a second instance is not recursion, and the held sets
	// of the recursive locks don't disturb it.
	d.Acquire(t1, new(sync.RWMutex), sched.LockRead, false)
	if d.nAll != 1 {
		t.Fatalf("RLock of a second instance reported: %v", d.findings)
	}
	// After an RUnlock the set is clean: read-locking rw again is not
	// recursion.
	d.Release(t1, rw)
	d.Release(t1, rw)
	d.Acquire(t1, rw, sched.LockRead, false)
	if d.nAll != 1 {
		t.Fatalf("a re-locked-after-unlock RLock reported: %v", d.findings)
	}
}

// Verifies: [lockdep-reads-are-locks]
// Fails if: two goroutines read-locking two RWMutexes in opposite orders
// are not reported (a writer queueing between the two read locks would
// deadlock; the report is conservative until a writer has been seen).
func TestReadReadCycle(t *testing.T) {
	d := New()
	ra, rb := new(sync.RWMutex), new(sync.RWMutex)
	t1, t2 := task("reader1"), task("reader2")
	d.Acquire(t1, ra, sched.LockRead, false)
	d.Acquire(t1, rb, sched.LockRead, false) // edge ra->rb
	d.Acquire(t2, rb, sched.LockRead, false)
	d.Acquire(t2, ra, sched.LockRead, false) // edge rb->ra: the cycle
	if len(d.findings) != 1 || !strings.Contains(d.findings[0], "lock order inversion") {
		t.Fatalf("the read-read cycle not reported: %v", d.findings)
	}
}

// Verifies: [lockdep-unlock-by-other]
// Fails if: an unlock by another goroutine than the holder leaves the
// lock in the holder's held set or the holder index (a later acquisition
// by the old holder adding a stale edge), or drops a hold before the
// last RUnlock of a read-locked RWMutex.
func TestReleaseByOther(t *testing.T) {
	d := New()
	a, b := lock(), lock()
	t1, t2 := task("holder"), task("unlocker")
	acquire(d, t1, a)
	// Another goroutine unlocks what the holder took (Go allows it): the
	// lock leaves the holder's held set and the holder index.
	d.Release(t2, a)
	if len(d.holders[a]) != 0 {
		t.Fatal("the holder index kept the released lock")
	}
	g := d.graphs[sched.Inc{}]
	if len(g.held[t1]) != 0 {
		t.Fatal("the holder's held set kept the released lock")
	}
	// The holder's next acquisition adds no stale edge from it.
	acquire(d, t1, b)
	if len(g.adj) != 0 {
		t.Fatalf("a stale edge from the released lock: %v", g.adj)
	}
	// Releasing an untracked lock is a no-op, not a panic.
	d.Release(nil, a)
	d.Release(t2, lock())

	// Read locks: each hold stays in the index until its RUnlock.
	rw := new(sync.RWMutex)
	d.Acquire(t1, rw, sched.LockRead, false)
	d.Acquire(t1, rw, sched.LockRead, false) // also the recursive-read finding; fine here
	d.Release(t2, rw)
	if len(d.holders[rw]) != 1 {
		t.Fatal("the index dropped a hold before the last RUnlock")
	}
	d.Release(t2, rw)
	if len(d.holders[rw]) != 0 {
		t.Fatal("the index kept a hold after the last RUnlock")
	}
}

// Verifies: [lockdep-shared-reads]
// Fails if: one of several goroutines read-locking one RWMutex releasing
// disturbs another's hold (the releasing goroutine's next acquisition
// adding an edge from a lock it no longer holds -- a false cycle -- or
// the other's real orders under the shared read lock not recorded, a
// missed cycle).
func TestSharedReads(t *testing.T) {
	d := New()
	rw := new(sync.RWMutex)
	b, c := lock(), lock()
	r1, r2, planter := task("r1"), task("r2"), task("planter")
	d.Acquire(r1, rw, sched.LockRead, false)
	d.Acquire(r2, rw, sched.LockRead, false)
	d.Release(r1, rw) // R1's own RUnlock: only R1's hold goes
	if hs := d.holders[rw]; len(hs) != 1 || hs[0] != r2 {
		t.Fatalf("R1's RUnlock disturbed the other reader's hold: %v", d.holders[rw])
	}
	acquire(d, r1, b) // R1 no longer holds rw: no edge from it
	g := d.graphs[sched.Inc{}]
	if len(g.adj[d.labels[rw]]) != 0 {
		t.Fatalf("a false edge from the released read lock: %v", g.adj)
	}
	acquire(d, r2, c) // R2 still holds rw: the real edge rw->c
	if adj := g.adj[d.labels[rw]]; len(adj) != 1 || adj[0] != d.labels[c] {
		t.Fatalf("the real edge rw->c missing: %v", g.adj)
	}
	// The planted twin: C->rw closes rw->c->rw, reported.
	d.Acquire(planter, c, sched.LockPlain, false)
	d.Acquire(planter, rw, sched.LockRead, false)
	if d.nAll != 1 || !strings.Contains(d.findings[0], "lock order inversion") {
		t.Fatalf("the planted cycle rw->c->rw not reported: %v", d.findings)
	}
}

// Verifies: [lockdep-holder-ends]
// Fails if: a goroutine that ends while holding locks leaves its held
// entries or its owner-index entries behind.
func TestTaskEndDrops(t *testing.T) {
	d := New()
	a, b := lock(), lock()
	t1, t2 := task("g1"), task("g2")
	acquire(d, t1, a)
	acquire(d, t1, b) // edge a->b
	d.TaskEnd(t1)     // the goroutine ends holding a and b
	if len(d.holders) != 0 {
		t.Fatalf("the holder index kept a dead goroutine's locks: %v", d.holders)
	}
	if g := d.graphs[sched.Inc{}]; len(g.held[t1]) != 0 {
		t.Fatal("the held set kept a dead goroutine's locks")
	}
	// The edges stay (an order once taken is an order the run proved
	// possible), and a fresh holder starts clean: g2 takes a, then b --
	// the known edge adds nothing new, and no cycle comes of it.
	acquire(d, t2, a)
	acquire(d, t2, b)
	if d.nAll != 0 {
		t.Fatalf("the dead goroutine's held set made a cycle: %v", d.findings)
	}
}

// Verifies: [lockdep-kills-drop-state]
// Fails if: a machine's crash or kill leaves its graph or its tasks'
// held sets and owner entries behind, or drops another machine's.
func TestMachineCrashedDrops(t *testing.T) {
	d := New()
	m1, m2 := &sched.Machine{}, &sched.Machine{}
	t1 := &sched.Task{ID: 1, Name: "crashed", Machine: m1}
	t4 := &sched.Task{ID: 1, Name: "other", Machine: m2}
	t2 := task("survivor") // no machine: the zero Inc's graph
	a, b := lock(), lock()
	acquire(d, t1, a) // held at the crash; no edge (it held nothing before)
	acquire(d, t2, b)
	acquire(d, t4, lock()) // another machine's task, holding one lock
	d.MachineCrashed(m1)
	if _, ok := d.graphs[m1.Inc()]; ok {
		t.Fatal("the crashed machine's graph kept")
	}
	if len(d.holders[a]) != 0 {
		t.Fatal("the crashed machine's held lock kept in the holder index")
	}
	if len(d.holders[b]) != 1 || d.holders[b][0] != t2 {
		t.Fatal("the survivor's bookkeeping disturbed")
	}
	if g2 := d.graphs[m2.Inc()]; g2 == nil || len(g2.held[t4]) != 1 {
		t.Fatal("another machine's graph disturbed")
	}
	// The survivor's graph is intact: its next acquisition still records
	// its own edges.
	c := lock()
	acquire(d, t2, c) // edge b->c
	g := d.graphs[sched.Inc{}]
	if len(g.adj) == 0 {
		t.Fatal("the survivor's graph lost its edges")
	}
	// A restart begins a fresh graph: a new task of m1 (as after a
	// restart, a new incarnation) records its own orders, none of the
	// dead incarnation's.
	t3 := &sched.Task{ID: 2, Name: "reborn", Machine: m1}
	acquire(d, t3, a) // a is free again (its bookkeeping went with the crash)
	g3 := d.graphs[m1.Inc()]
	if g3 == nil || len(g3.held[t3]) != 1 {
		t.Fatalf("the reborn task's graph not fresh: %v", g3)
	}
}

// Verifies: [lockdep-per-process-graphs]
// Fails if: two machines' acquisitions of one shared lock land in one
// graph (a package-level lock shared by processes could mix two
// processes' orders into a false cycle), or not in the acquiring task's
// own incarnation's graph.
func TestPerIncGraphs(t *testing.T) {
	d := New()
	m1, m2 := &sched.Machine{}, &sched.Machine{}
	x := &sched.Task{ID: 1, Name: "x", Machine: m1}
	y := &sched.Task{ID: 1, Name: "y", Machine: m2}
	shared := lock()
	// Each acquires while holding nothing: no edge is added (and no
	// machine task's String is reached); the bookkeeping is what the law
	// is about.
	d.Acquire(x, shared, sched.LockPlain, false)
	d.Acquire(y, shared, sched.LockPlain, false)
	gx, gy := d.graphs[m1.Inc()], d.graphs[m2.Inc()]
	if gx == nil || gy == nil || gx == gy {
		t.Fatalf("the two machines share a graph: %v", d.graphs)
	}
	if len(gx.held[x]) != 1 || len(gy.held[y]) != 1 {
		t.Fatalf("the acquisition didn't land in the acquiring task's incarnation's graph: %v %v", gx.held, gy.held)
	}
	if len(gx.adj) != 0 || len(gy.adj) != 0 {
		t.Fatalf("an edge crossed the incarnations: %v %v", gx.adj, gy.adj)
	}
}

// Verifies: [lockdep-report-caps]
// Fails if: findings past the cap are kept or silently dropped (the
// report must count them, "and N more"), or the graph past its edge cap
// keeps recording, or says nothing (in the report or in the seed's Stats:
// a seed that hit the cap says so whether it found anything or not), or
// the edge cap alone fails a seed.
func TestCaps(t *testing.T) {
	// The findings cap: 101 distinct 2-cycles.
	d := New()
	for i := range 101 {
		l1, l2 := lock(), lock()
		ta, tb := task(fmt.Sprintf("a%d", i)), task(fmt.Sprintf("b%d", i))
		acquire(d, ta, l1)
		acquire(d, ta, l2)
		acquire(d, tb, l2)
		acquire(d, tb, l1) // the closing edge: a finding per cycle
	}
	if d.nAll != 101 || len(d.findings) != 100 {
		t.Fatalf("findings kept %d of %d (want %d of %d)", len(d.findings), d.nAll, 100, 101)
	}
	rep := d.Report()
	if !strings.Contains(rep, "lockdep: 101 lock-order findings:") || !strings.Contains(rep, "... and 1 more (the report caps at 100 findings)") {
		t.Errorf("report doesn't count past the cap:\n%s", rep)
	}
	if st := d.Stats(); !st.On || st.Capped || st.Findings != 101 || st.Cap != maxEdges {
		t.Errorf("Stats of the uncapped seed: %+v", st)
	}

	// The edge cap: a real cycle first (so a report exists to carry the
	// note), then distinct edges up to the cap, then one more. On a small
	// cap, so the test doesn't grow with the default (the knob is for
	// tests; the default's reach is what the forks' runs show).
	old := SetEdgeCapForTest(64)
	defer SetEdgeCapForTest(old)
	d2 := New()
	p, q := lock(), lock()
	tp1, tp2 := task("p1"), task("p2")
	acquire(d2, tp1, p)
	acquire(d2, tp1, q) // edge p->q
	acquire(d2, tp2, q)
	acquire(d2, tp2, p) // edge q->p: the cycle
	if d2.nAll != 1 {
		t.Fatalf("the setup cycle not reported: %v", d2.findings)
	}
	for range 64 - 2 { // distinct single edges, one per task
		e, f := lock(), lock()
		tt := task(fmt.Sprintf("e%d", len(d2.labels)))
		acquire(d2, tt, e)
		acquire(d2, tt, f)
	}
	if d2.edges != 64 {
		t.Fatalf("edges recorded %d, want the cap 64", d2.edges)
	}
	e, f := lock(), lock()
	over := task("over") // past the cap: not recorded
	acquire(d2, over, e)
	acquire(d2, over, f)
	if !d2.capped || d2.edges != 64 {
		t.Fatalf("the edge cap not reached or recorded past: capped %v, edges %d", d2.capped, d2.edges)
	}
	rep = d2.Report()
	if !strings.Contains(rep, "lock order inversion") || !strings.Contains(rep, "reached its cap of 64 edges") {
		t.Errorf("report missing the cycle or the cap note:\n%s", rep)
	}
	if st := d2.Stats(); !st.On || !st.Capped || st.Cap != 64 || st.Orders != 64 || st.Findings != 1 {
		t.Errorf("Stats of the capped seed with a finding: %+v", st)
	}

	// The edge cap alone doesn't fail a seed: no findings, no report --
	// but the seed's record says so, which is what the sweep's note is
	// built from.
	d3 := New()
	for range 64 + 1 {
		e, f := lock(), lock()
		tt := task(fmt.Sprintf("e%d", len(d3.labels)))
		acquire(d3, tt, e)
		acquire(d3, tt, f)
	}
	if !d3.capped || d3.nAll != 0 || d3.Report() != "" {
		t.Fatalf("the edge cap alone: capped %v, findings %d, report %q", d3.capped, d3.nAll, d3.Report())
	}
	if st := d3.Stats(); !st.On || !st.Capped || st.Cap != 64 || st.Orders != 64 || st.Findings != 0 {
		t.Errorf("Stats of the capped seed without a finding: %+v", st)
	}
}
