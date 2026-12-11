package lockdep

import (
	"fmt"
	"slices"
	"strings"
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

// lock is a lock instance's number in the run: distinct, in the order
// the tests meet them, as the scheduler numbers a run's locks.
var lockSeq uint64

func lock() uint64 { lockSeq++; return lockSeq - 1 }

func acquire(d *Detector, t *sched.Task, l uint64) { d.Acquire(t, l, sched.LockPlain, false) }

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
	for _, want := range []string{"lock order inversion", "L0 -> L1", "g1", "g2", "first taken by"} {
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
	// The report is the findings, numbered, each on its own line -- no
	// header counting them: the first line is the first finding, so a
	// joined failure keeps its own failure's signature and a run's
	// signature doesn't split by its finding count.
	rep := d.Report()
	if !strings.HasPrefix(rep, "1. lock order inversion") || !strings.Contains(rep, "L0 -> L1") {
		t.Errorf("report doesn't open with the first finding:\n%s", rep)
	}
	if n := strings.Count(rep, "\n"); n != 0 {
		t.Errorf("the one-finding report has %d line breaks, want 0:\n%q", n, rep)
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
// second instance (or re-locking after an unlock, or a successful
// TryRLock -- which could not have blocked) is.
func TestRecursiveRead(t *testing.T) {
	d := New()
	rw := lock()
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
	d.Acquire(t1, lock(), sched.LockRead, false)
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
	// A successful TryRLock of a read-held RWMutex is not recursion
	// either: the try could not have blocked, so no writer arriving
	// between the two read locks deadlocks the goroutine.
	d2 := New()
	rw2 := lock()
	d2.Acquire(t1, rw2, sched.LockRead, false)
	d2.Acquire(t1, rw2, sched.LockRead, true) // TryRLock succeeds under the RLock
	if d2.nAll != 0 {
		t.Fatalf("a TryRLock under an RLock reported as a recursive read lock: %v", d2.findings)
	}
}

// Verifies: [lockdep-reads-are-locks]
// Fails if: two goroutines read-locking two RWMutexes in opposite orders
// are not reported (a writer queueing between the two read locks would
// deadlock; the report is conservative until a writer has been seen).
func TestReadReadCycle(t *testing.T) {
	d := New()
	ra, rb := lock(), lock()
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
	if len(d.holders[nodeOf(a)]) != 0 {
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
	rw := lock()
	d.Acquire(t1, rw, sched.LockRead, false)
	d.Acquire(t1, rw, sched.LockRead, false) // also the recursive-read finding; fine here
	d.Release(t2, rw)
	if len(d.holders[nodeOf(rw)]) != 1 {
		t.Fatal("the index dropped a hold before the last RUnlock")
	}
	d.Release(t2, rw)
	if len(d.holders[nodeOf(rw)]) != 0 {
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
	rw := lock()
	b, c := lock(), lock()
	r1, r2, planter := task("r1"), task("r2"), task("planter")
	d.Acquire(r1, rw, sched.LockRead, false)
	d.Acquire(r2, rw, sched.LockRead, false)
	d.Release(r1, rw) // R1's own RUnlock: only R1's hold goes
	if hs := d.holders[nodeOf(rw)]; len(hs) != 1 || hs[0] != r2 {
		t.Fatalf("R1's RUnlock disturbed the other reader's hold: %v", d.holders[nodeOf(rw)])
	}
	acquire(d, r1, b) // R1 no longer holds rw: no edge from it
	g := d.graphs[sched.Inc{}]
	if len(g.adj[nodeOf(rw)]) != 0 {
		t.Fatalf("a false edge from the released read lock: %v", g.adj)
	}
	acquire(d, r2, c) // R2 still holds rw: the real edge rw->c
	if adj := g.adj[nodeOf(rw)]; len(adj) != 1 || adj[0] != nodeOf(c) {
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
// held sets and owner entries behind, or drops another machine's; or
// keeps the dead graph's edges counting (the run's order count, and the
// cap over, overstate).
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
	// An edge in the doomed graph (a machine task acquires holding nothing
	// here -- Task.String wants a real scheduler -- so the edge goes in
	// directly, as a run's would have recorded it).
	k := lock()
	g1 := d.graphs[m1.Inc()]
	g1.at[[2]int{nodeOf(a), nodeOf(k)}] = &edgeAt{by: "crashed"}
	g1.adj[nodeOf(a)] = append(g1.adj[nodeOf(a)], nodeOf(k))
	d.edges++
	if n := d.Stats().Orders; n != 1 {
		t.Fatalf("%d orders recorded, want the one a->k", n)
	}
	d.MachineCrashed(m1)
	if _, ok := d.graphs[m1.Inc()]; ok {
		t.Fatal("the crashed machine's graph kept")
	}
	if n := d.Stats().Orders; n != 0 {
		t.Fatal("the dead graph's edge kept counting: its graph and its edge count go together")
	}
	if len(d.holders[nodeOf(a)]) != 0 {
		t.Fatal("the crashed machine's held lock kept in the holder index")
	}
	if len(d.holders[nodeOf(b)]) != 1 || d.holders[nodeOf(b)][0] != t2 {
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

// Verifies: [lockdep-kills-drop-state]
// Fails if: an acquisition reported for an already-crashed machine (a
// crash hook running after the detector's own could produce one)
// resurrects the dead incarnation's graph -- the graph the crash dropped
// is made again, with the dead task's holds -- or a restart fails to
// start the fresh one. A real scheduler here: the machine's crash hook
// must reach the detector, which only NewProcess wires.
func TestDeadIncarnationNoGraph(t *testing.T) {
	s := sched.New(sched.Options{})
	d := New()
	s.SetLockObserver(d) // before NewProcess, so the machine's crash hook reaches d
	m := s.NewProcess(&sched.Host{}, "p")
	g := &sched.Task{ID: 1, Name: "g", Machine: m}
	a, b := lock(), lock()
	d.Acquire(g, a, sched.LockPlain, false) // holds a at the kill; no edge (it held nothing before)
	if len(d.graphs) != 1 {
		t.Fatal("the live machine's acquisitions make no graph")
	}
	s.Kill(m) // the detector's hook (registered first) drops the graph
	if len(d.graphs) != 0 {
		t.Fatal("the crashed machine's graph kept")
	}
	// The resurrection the guard is for: a call for the dead machine's
	// task after its crash must record nothing.
	d.Acquire(g, b, sched.LockPlain, false)
	if len(d.graphs) != 0 || d.Stats().Orders != 0 {
		t.Fatalf("the dead incarnation's graph resurrected: %v", d.graphs)
	}
	// The restart begins a fresh incarnation, and its acquisitions
	// record again.
	s.Restart(m)
	d.Acquire(g, a, sched.LockPlain, false)
	if len(d.graphs) != 1 {
		t.Fatal("the restarted incarnation records nothing")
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
	if !strings.HasPrefix(rep, "1. lock order inversion") || !strings.Contains(rep, "... and 1 more (the report caps at 100 findings)") {
		t.Errorf("report doesn't open with the first finding and count past the cap:\n%s", rep)
	}
	if strings.Contains(rep, "lock-order findings:") {
		t.Errorf("report has a count header again (a run's signature would split by its finding count):\n%s", rep)
	}
	if st := d.Stats(); !st.On || st.Capped || st.Findings != 101 || st.Cap != defaultEdges {
		t.Errorf("Stats of the uncapped seed: %+v", st)
	}

	// The edge cap: a real cycle first (so a report exists to carry the
	// note), then distinct edges up to the cap, then one more. On a small
	// cap, so the test doesn't grow with the default (the cap is
	// Options.LockdepMaxOrders; the default's reach is what the forks'
	// runs show).
	d2 := New()
	d2.edgeCap = 64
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
		tt := task(fmt.Sprintf("e%d", d2.locks))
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
	d3.edgeCap = 64
	for range 64 + 1 {
		e, f := lock(), lock()
		tt := task(fmt.Sprintf("e%d", d3.locks))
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

// Verifies: [lockdep-report-caps]
// Fails if: the run's edge cap counts a dead incarnation's edges: the
// cap reached and a crashed machine's graph gone, a survivor's new order
// goes unrecorded -- less checked than the run's memory allows -- and
// the order count overstates.
func TestCapCountsLiveEdges(t *testing.T) {
	d := New()
	m := &sched.Machine{}
	doomed := &sched.Task{ID: 1, Name: "doomed", Machine: m}
	hold := lock()
	acquire(d, doomed, hold) // creates the doomed graph
	g := d.graphs[m.Inc()]
	// The cap fills with the doomed graph's edges. A machine task acquires
	// holding nothing in these white-box tests (Task.String wants a real
	// scheduler), so the edges go in directly, as a run's would have
	// recorded them.
	for range defaultEdges {
		to := lock()
		g.at[[2]int{nodeOf(hold), nodeOf(to)}] = &edgeAt{by: "doomed"}
		g.adj[nodeOf(hold)] = append(g.adj[nodeOf(hold)], nodeOf(to))
		d.edges++
	}
	// Past the cap: a real acquisition's edge is not recorded.
	surv := task("survivor")
	sh, sk := lock(), lock()
	acquire(d, surv, sh)
	acquire(d, surv, sk)
	if !d.capped || d.edges != defaultEdges {
		t.Fatalf("the cap not reached or recorded past: capped %v, edges %d", d.capped, d.edges)
	}
	d.MachineCrashed(m)
	// The dead graph's edges freed their slots: a survivor's new order records.
	d.Release(surv, sk) // its hold stayed though the edge didn't; let it go
	sk2 := lock()
	acquire(d, surv, sk2)
	if d.edges != 1 {
		t.Fatalf("the survivor's order unrecorded: %d edges, want its own one", d.edges)
	}
	if st := d.Stats(); !st.Capped || st.Orders != 1 {
		t.Errorf("Stats: %+v (Capped stays: some orders went unrecorded)", st)
	}
}

// Verifies: [lockdep-excuse-every-site]
// Fails if: an edge that saw more pairs than its bound stays excusable
// (the dropped pair could be outside the entry, so a cycle through it
// must be reported), a pair whose holder or taker the entry doesn't name
// is excused (the holder's function is half of what an order records), a
// pair captured without a name is excused, or an entry that excused
// nothing is not stale.
func TestExcuseSiteCapAndStale(t *testing.T) {
	d, err := NewWithExcuses([]string{"fA <-> fB <-> fC <-> fD"}, 0)
	if err != nil {
		t.Fatalf("the entry must parse: %v", err)
	}
	// The pair rule, driven directly: both functions of every recorded
	// pair must match one of the entry's names, and every name must
	// match. A two-node cycle 1->2->1 with one pair per edge.
	g := &graph{
		adj:  map[int][]int{},
		at:   map[[2]int]*edgeAt{},
		held: map[*sched.Task][]heldLock{},
		rec:  map[int]bool{},
	}
	cycle := []int{1, 2}
	g.at[[2]int{1, 2}] = &edgeAt{pairs: []sitePair{{holder: "fA", taker: "fB"}}}
	g.at[[2]int{2, 1}] = &edgeAt{pairs: []sitePair{{holder: "fC", taker: "fD"}}}
	if !d.excuseCovers(&d.excuses[0], g, cycle) {
		t.Errorf("an entry naming both ends of every pair: not covered")
	}
	// The holder end is part of the pair: a cycle whose order is taken by
	// another function that holds the first lock (a helper called from
	// two holders) is not covered by an entry naming only the real
	// caller.
	g.at[[2]int{1, 2}] = &edgeAt{pairs: []sitePair{{holder: "fOther", taker: "fB"}}}
	if d.excuseCovers(&d.excuses[0], g, cycle) {
		t.Errorf("a pair whose holder the entry doesn't name: covered")
	}
	g.at[[2]int{1, 2}] = &edgeAt{pairs: []sitePair{{holder: "fA", taker: "fOther"}}}
	if d.excuseCovers(&d.excuses[0], g, cycle) {
		t.Errorf("a pair whose taker the entry doesn't name: covered")
	}
	// Fail closed: a pair captured without a name (no frame outside the
	// kit's and the runtime's) matches nothing, so the cycle is reported
	// rather than excused by the edge's other pairs.
	g.at[[2]int{1, 2}] = &edgeAt{pairs: []sitePair{{holder: "", taker: "fB"}}}
	if d.excuseCovers(&d.excuses[0], g, cycle) {
		t.Errorf("a pair with an unnamed holder: covered")
	}
	// The cap's effect: an edge marked "more pairs" is never excusable,
	// even with every recorded pair matching (the dropped pair could be
	// outside the entry).
	g.at[[2]int{1, 2}] = &edgeAt{
		pairs: []sitePair{{holder: "fA", taker: "fB"}, {holder: "fC", taker: "fD"}},
		more:  true, // as a run past the bound leaves it
	}
	if d.excuseCovers(&d.excuses[0], g, cycle) {
		t.Errorf("a cycle through a \"more pairs\" edge: covered")
	}
	// The cap's own rule: maxSites distinct pairs fit, the next marks the
	// edge; a repeated pair counts once and never marks.
	e := &edgeAt{}
	for i := range maxSites {
		e.addPair(fmt.Sprintf("h%d", i), fmt.Sprintf("t%d", i))
	}
	if e.more || len(e.pairs) != maxSites {
		t.Fatalf("the edge marked before its bound: %+v", e)
	}
	e.addPair("h0", "t0")
	if len(e.pairs) != maxSites || e.more {
		t.Fatalf("a duplicate pair counted against the cap: %+v", e)
	}
	e.addPair("over", "pair")
	if !e.more {
		t.Fatalf("the edge past its pair bound not marked: %+v", e)
	}
	// The real pipeline records the pair: one sighting per edge, one pair
	// each, both ends the acquisition's function. (A white-box
	// acquisition happens entirely under testing.tRunner -- the kit's
	// frames and this package's are hidden -- so both ends are that; the
	// end-to-end covering cases are in dsttest.)
	d2, err := NewWithExcuses([]string{"testing.tRunner <-> testing.tRunner"}, 0)
	if err != nil {
		t.Fatalf("the entry must parse: %v", err)
	}
	a, b := lock(), lock()
	ta, tb := task("ga"), task("gb")
	acquire(d2, ta, a)
	acquire(d2, ta, b) // the edge a->b, one sighting
	acquire(d2, tb, b)
	acquire(d2, tb, a) // closes the cycle
	g2 := d2.graphs[incOf(ta)]
	e2 := g2.at[[2]int{nodeOf(a), nodeOf(b)}]
	if e2 == nil || len(e2.pairs) != 1 || e2.pairs[0] != (sitePair{holder: "testing.tRunner", taker: "testing.tRunner"}) {
		t.Fatalf("the edge's recorded pairs: %+v", e2)
	}
	// The cycle is reported, not excused: its pairs are all inside the
	// entry, so it is held as pending and judged at the report, where the
	// entry's two names -- the same function, a match marking the first
	// name only -- fail the every-name rule.
	st := d2.Stats() // settles the pending cycle
	if st.Excused != 0 || st.Findings != 1 {
		t.Errorf("the white-box cycle: excused %d, findings %d (want 0, 1)", st.Excused, st.Findings)
	}
	// A stale entry: parsed, never matched.
	d3, err := NewWithExcuses([]string{"lockdep.unusedA <-> lockdep.unusedB"}, 0)
	if err != nil {
		t.Fatalf("the entry must parse: %v", err)
	}
	if stale := d3.StaleExcuses(); len(stale) != 1 || stale[0] != "lockdep.unusedA <-> lockdep.unusedB" {
		t.Errorf("the unused entry not stale: %v", stale)
	}
}

// Verifies: [lockdep-repeat-capture-free]
// Fails if: a repeat of a known order records a site pair (so it
// captured and named its stack) in a run with no excuses, or, with
// excuses, a repeat's pair is wrong or not joined to the edge's one pair.
//
// A repeat of a known order records nothing without excuses: the pairs
// are an excuse's input, and with no excuse nothing reads them, so the
// repeat captures no stack and records no pair -- detection's cost
// returns to its pre-excuse level (the internals page's Cost section).
// With excuses the same repeat joins the edge's pairs, deduplicated.
func TestRepeatRecordsNoPairsWithoutExcuses(t *testing.T) {
	x, y := lock(), lock()
	g := task("g")

	d := New() // no excuses
	acquire(d, g, x)
	acquire(d, g, y) // the edge, first sighting: its site is kept for the finding text
	d.Release(g, y)
	d.Release(g, x)
	for range 100 {
		acquire(d, g, x)
		acquire(d, g, y) // a known edge: nothing captured, nothing recorded
		d.Release(g, y)
		d.Release(g, x)
	}
	e := d.graphs[incOf(g)].at[[2]int{nodeOf(x), nodeOf(y)}]
	if e == nil {
		t.Fatal("the edge was not recorded")
	}
	if len(e.pairs) != 0 {
		t.Errorf("repeats recorded pairs with no excuses: %+v", e.pairs)
	}

	d2, err := NewWithExcuses([]string{"testing.tRunner <-> testing.tRunner"}, 0)
	if err != nil {
		t.Fatalf("the entry must parse: %v", err)
	}
	acquire(d2, g, x)
	acquire(d2, g, y)
	d2.Release(g, y)
	d2.Release(g, x)
	for range 100 {
		acquire(d2, g, x)
		acquire(d2, g, y)
		d2.Release(g, y)
		d2.Release(g, x)
	}
	e2 := d2.graphs[incOf(g)].at[[2]int{nodeOf(x), nodeOf(y)}]
	if e2 == nil {
		t.Fatal("the edge was not recorded")
	}
	if len(e2.pairs) != 1 || e2.pairs[0] != (sitePair{holder: "testing.tRunner", taker: "testing.tRunner"}) {
		t.Errorf("the repeats did not join the one pair: %+v", e2.pairs)
	}
}

// newTestGraph is an empty graph for the white-box region tests.
func newTestGraph() *graph {
	return &graph{
		adj:  map[int][]int{},
		at:   map[[2]int]*edgeAt{},
		held: map[*sched.Task][]heldLock{},
		rec:  map[int]bool{},
	}
}

// order adds the edge from -> to with one recorded pair.
func (g *graph) order(from, to int, holder, taker string) {
	g.adj[from] = append(g.adj[from], to)
	g.at[[2]int{from, to}] = &edgeAt{by: "t1", pairs: []sitePair{{holder: holder, taker: taker}}}
}

// Verifies: [lockdep-excuse-every-site]
// Fails if: an entry covering the cycle a search finds excuses the new
// orders although another cycle through them takes an order the entry
// doesn't name -- whether that cycle leaves the new lock through another
// hop (the reviewer's 2-cycle + 3-cycle) or through the same one (the
// 3-cycle + 4-cycle that shared its first hop, which a rerun without the
// first hop never examined); the finding then is not a cycle through the
// uncovered order; a region the entry fully covers is not excused; an
// uncovered order that lies off every cycle through the new orders (it
// can't reach them) blocks the excuse; or a pair an uncovered order
// gets after the cycle was held pending doesn't turn it into a finding.
func TestExcuseRegion(t *testing.T) {
	entry := []string{"fA <-> fB <-> fC <-> fD"}
	newD := func() *Detector {
		d, err := NewWithExcuses(entry, 0)
		if err != nil {
			t.Fatalf("the entry must parse: %v", err)
		}
		return d
	}
	// Different first hops: node 1's new order (2 -> 1) closes the
	// covered 2-cycle 1->2->1 and the 3-cycle 1->3->2->1 (1->3 outside).
	d := newD()
	g := newTestGraph()
	g.order(1, 2, "fA", "fB")
	g.order(2, 1, "fC", "fD")
	g.order(1, 3, "fX", "fX")
	g.order(3, 2, "fC", "fD")
	d.reportCycles(g, 1, []int{2})
	if len(d.findings) != 1 || len(d.pending) != 0 {
		t.Fatalf("the covered 2-cycle hid the 3-cycle: %d findings, %d pending", len(d.findings), len(d.pending))
	}
	if n := strings.Count(d.findings[0], "->"); n != 3 {
		t.Errorf("the finding names %d orders, want the 3-cycle's 3: %s", n, d.findings[0])
	}
	// The same first hop: 1->2->3->1 is covered (3 -> 1 is the new
	// order), 1->2->4->3->1 takes 2->4 and 4->3 outside the entry.
	d = newD()
	g = newTestGraph()
	g.order(1, 2, "fA", "fB")
	g.order(2, 3, "fB", "fC")
	g.order(2, 4, "fX", "fX")
	g.order(4, 3, "fX", "fX")
	g.order(3, 1, "fC", "fD")
	d.reportCycles(g, 1, []int{3})
	if len(d.findings) != 1 || len(d.pending) != 0 {
		t.Fatalf("the covered 3-cycle hid the 4-cycle that shares its first hop: %d findings, %d pending", len(d.findings), len(d.pending))
	}
	if n := strings.Count(d.findings[0], "->"); n != 4 {
		t.Errorf("the finding names %d orders, want the 4-cycle's 4: %s", n, d.findings[0])
	}
	// A fully covered region is excused (pending, then counted excused),
	// and an uncovered order off every cycle -- 2 -> 9 leads nowhere --
	// doesn't block it.
	d = newD()
	g = newTestGraph()
	g.order(1, 2, "fA", "fB")
	g.order(2, 1, "fC", "fD")
	g.order(2, 9, "fX", "fX")
	d.reportCycles(g, 1, []int{2})
	if len(d.findings) != 0 || len(d.pending) != 1 {
		t.Fatalf("the covered region: %d findings, %d pending (want 0, 1)", len(d.findings), len(d.pending))
	}
	if st := d.Stats(); st.Excused != 1 || st.Findings != 0 {
		t.Errorf("the covered region: %+v (want it excused)", st)
	}
	// A pair an order of the region gets later, off the found cycle,
	// shows the entry didn't cover the region: the report makes it a
	// finding. (1->3->2 is a second path inside the region.)
	d = newD()
	g = newTestGraph()
	g.order(1, 2, "fA", "fB")
	g.order(2, 1, "fC", "fD")
	g.order(1, 3, "fA", "fB")
	g.order(3, 2, "fC", "fD")
	d.reportCycles(g, 1, []int{2})
	if len(d.findings) != 0 || len(d.pending) != 1 {
		t.Fatalf("the covered region with two paths: %d findings, %d pending (want 0, 1)", len(d.findings), len(d.pending))
	}
	g.at[[2]int{1, 3}].addPair("fX", "fX")
	if st := d.Stats(); st.Excused != 0 || st.Findings != 1 {
		t.Errorf("a late pair outside the entry on a region order off the found cycle: %+v (want a finding)", st)
	}
}

// Verifies: [lockdep-excuse-every-site]
// Fails if: the region's orders are not those between locks reachable
// from the new lock that reach a target (a dead-end branch or an order
// back into the past would be in, or a cycle's order out), or the walks
// are not deterministic.
func TestRegionOrders(t *testing.T) {
	g := newTestGraph()
	for _, e := range [][2]int{{1, 2}, {2, 3}, {2, 4}, {4, 3}, {3, 1}, {2, 9}, {7, 1}} {
		g.order(e[0], e[1], "f", "f")
	}
	// From 1, target 3: reachable 1,2,3,4,9; those reaching 3: 1,2,3,4.
	got := regionOrders(g, 1, []int{3})
	want := [][2]int{{1, 2}, {2, 3}, {2, 4}, {3, 1}, {4, 3}}
	if !slices.Equal(got, want) {
		t.Errorf("region orders %v, want %v", got, want)
	}
}

// Verifies: [lockdep-excuse-malformed]
// Fails if: an entry with fewer than two names, or an empty one, parses
// instead of failing with the entry named.
func TestParseExcusesMalformed(t *testing.T) {
	for _, entry := range []string{"onename", "a <-> ", " <-> b", ""} {
		if _, err := NewWithExcuses([]string{entry}, 0); err == nil {
			t.Errorf("the malformed entry %q parsed", entry)
		}
	}
}

// Verifies: [lockdep-searches-new-edges]
// Fails if: a repeat of a known order searches the graph: the search
// count grows with every acquisition of an edge already in the graph
// (the reviewer measured 4.4ms per repeat at 30k per-key locks under
// one lock), instead of the single walk the new edge's first
// acquisition runs -- and the searches must not stop altogether: a
// genuinely new edge still walks.
func TestLockdepSearchesOnlyOnNewEdges(t *testing.T) {
	d := New()
	g := task("g")
	held, target := lock(), lock()
	// A fan under the target: what a walk over the graph would cover.
	acquire(d, g, target)
	for i := 0; i < 64; i++ {
		k := lock()
		acquire(d, g, k) // target->k
		d.Release(g, k)
	}
	d.Release(g, target)
	fan := d.searches
	// The order under test, taken a thousand times: the first adds the
	// edge held->target and searches for it; the repeats are known.
	acquire(d, g, held)
	acquire(d, g, target)
	if d.searches != fan+1 {
		t.Fatalf("the new edge's acquisition ran %d cycle searches, want 1", d.searches-fan)
	}
	for i := 0; i < 1000; i++ {
		d.Release(g, target)
		acquire(d, g, target) // the known edge held->target
	}
	if d.searches != fan+1 {
		t.Fatalf("the 1000 repeats of the known order ran %d more cycle searches, want none", d.searches-fan-1)
	}
	// A genuinely new edge still searches: detection is not disabled.
	d.Release(g, target)
	acquire(d, g, lock()) // held->fresh: new
	if d.searches != fan+2 {
		t.Fatalf("the new edge's acquisition ran %d cycle searches, want 1", d.searches-fan-1)
	}
	if n := d.nAll; n != 0 {
		t.Errorf("%d findings in an acyclic graph: %v", n, d.findings)
	}
}

// Verifies: [lockdep-unlock-by-other]
// Fails if: a read-lock handoff released by a third goroutine keeps the
// lock in the wrong reader's held set: g2, whose hold the release may
// have freed, then takes x under what it no longer holds and an r->x
// order is invented, closing a false cycle with g4's real x->r (the
// reviewer's reproducer reported one finding here). The second half
// proves the fix does not blunt detection: a real cycle through the same
// locks is still found after the fallback dropped the tracking.
func TestReleaseFallbackSeveralHolders(t *testing.T) {
	d := New()
	r, x := lock(), lock()
	g1, g2, g3, g4 := task("g1"), task("g2"), task("g3"), task("g4")
	d.Acquire(g1, r, sched.LockRead, false)
	d.Acquire(g2, r, sched.LockRead, false)
	d.Release(g3, r) // a third goroutine frees one read hold: whose, can't be told
	acquire(d, g2, x)
	d.Release(g2, x)
	d.Release(g1, r)
	acquire(d, g4, x)
	d.Acquire(g4, r, sched.LockRead, false) // x->r: real, and the only order proved
	if n := d.nAll; n != 0 {
		t.Fatalf("the handoff invented %d findings: %v", n, d.findings)
	}
	// A real cycle through the same locks is still found.
	d.Acquire(g1, r, sched.LockRead, false) // g1 read-locks r again
	acquire(d, g1, x)                       // r->x: closes r->x->r with g4's x->r
	if n := d.nAll; n != 1 {
		t.Fatalf("the real cycle through the shared lock went unreported: %d findings", n)
	}
}
