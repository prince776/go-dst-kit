package dsttest

import (
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/execution/wire"
	"github.com/prince776/go-dst-kit/internal/plantcount"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// runner runs a test's paths: in worker processes of the test binary
// (re-run up to the runner's creation), or, where that isn't possible, in
// this process. Run, Sweep, Explore and Plants are built on it; a tool
// that runs many paths of a test (a shrinker) uses one directly.
//
// In a worker, the test function runs again from the start: its code
// before the call that made the runner runs once per worker, and runners
// made earlier in it (Run, Sweep, Explore and Plants calls) run nothing
// and return the reports they returned in the test's process (see
// prior.go). Keep expensive setup in the setup function, or behind a
// sync.Once.
//
// Results from either are the same ([exec-same]); a Result's Err keeps
// the kit's own error types (InvariantError, FinalError, ...) but an
// error of the program's own comes back as its text: errors.Is against
// the program's sentinel doesn't match it.
type runner struct {
	t     testing.TB
	opts  Options
	setup func(h *Harness)
	ex    execution.Executor
	skip  bool // a runner in a worker that isn't the worker's: does nothing
	// replay is what a skipped runner returns: the reports its call
	// returned in the test's process, in order.
	replay    []Report
	prior     *priorRun // in the test's process: this runner's record
	priorFile string    // the file of earlier reports its workers read
	failed0   bool      // the test had failed before this runner
	nextID    uint64
	// shard is the slice of Run's seeds this process runs (Bazel's test
	// shards); deadline is when the test's time runs out, cutoff when the
	// sweep stops starting seeds for it (both zero when there is none);
	// cut is set when runAll stopped for it.
	shard    shardSpec
	deadline time.Time
	cutoff   time.Time
	cut      bool
	// soft: run's executor failure goes to execErr, not to the test (a
	// bundle's rerun must not take the seed's report with it).
	soft    bool
	execErr error
	// slowest is the longest a finished run took, unfinished the runs
	// ended with their workers at the deadline that hadn't run long
	// enough to be called hung, and for how long they ran
	// ([sweep-honours-deadline]).
	slowest    time.Duration
	unfinished map[uint64]time.Duration
	hits0      map[string]int64 // in this process: the plant counters at the start
	// heapLimit is how far a run's memory in use may grow ([heap-limit]):
	// a worker's heap budget, or in this process the budget of every
	// seed at once; 0: no limit.
	heapLimit uint64
	// failed reports whether the test's tree has failed ([outer-tb-flip]):
	// treeFailed's.
	failed func() bool
	// unattributed: a flip in this process with other runs in flight was
	// reported to the test (once).
	unattributed atomic.Bool
}

// The worker's target: the test (by name) and which of its Runners.
const workerEnv = "DSTTEST_WORKER"

// replayBundleEnv tells a worker that it serves the bundle rerun of the
// replay (-dst.seed, -dst.path) of the test's call with this number, which
// it must reach without replaying it first.
const replayBundleEnv = "DSTTEST_REPLAYBUNDLE"

var (
	runnersMu sync.Mutex
	runners   = map[runnerKey]int{}
)

// runnerKey numbers a test's Runners: by the name the test gives (a
// testing.TB of its own may give another test's), within one execution
// of the real test behind it, which a worker runs again.
type runnerKey struct {
	name string
	real any
}

// realTB is the *testing.T (or B, F) behind tb: tb itself, or found
// through the testing.TB a wrapper holds (in a field, or in a struct it
// embeds, exported or not; the wrapper by pointer or by value); tb when
// there is none.
func realTB(tb testing.TB) any {
	for depth := 0; depth < 8; depth++ {
		switch tb.(type) {
		case *testing.T, *testing.B, *testing.F:
			return tb
		}
		v := reflect.ValueOf(tb)
		switch {
		case v.Kind() == reflect.Struct: // a wrapper held by value: a copy to look into
			c := reflect.New(v.Type()).Elem()
			c.Set(v)
			v = c.Addr()
		case v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct:
			return tb
		}
		inner := heldTB(v.Elem(), 0)
		if inner == nil {
			return tb
		}
		tb = inner
	}
	return tb
}

var tbType = reflect.TypeOf((*testing.TB)(nil)).Elem()

// heldTB is the first testing.TB field of struct v (addressable), looking
// into the structs it holds.
func heldTB(v reflect.Value, depth int) testing.TB {
	for i := range v.NumField() {
		f := v.Field(i)
		f = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem() // readable, exported or not
		switch {
		case f.Type() == tbType && !f.IsNil():
			return f.Interface().(testing.TB)
		case f.Kind() == reflect.Struct && depth < 4:
			if t := heldTB(f, depth+1); t != nil {
				return t
			}
		}
	}
	return nil
}

// newRunner returns a runner for test t's paths under opts and setup. In
// a worker process for one of t's Runners, it serves that runner's
// requests and exits the process, so the test's code after it never runs
// there.
func newRunner(t testing.TB, opts Options, setup func(h *Harness)) *runner {
	t.Helper()
	opts.defaults()
	opts.testName = t.Name()
	if opts.call == 0 { // the caller's own number (beginCall's), not the latest call on t
		opts.call = callOf(t)
	}
	if err := lockdepConfigErr(opts); err != nil {
		t.Fatalf("dsttest: %v (checked before any seed or worker starts)", err)
	}
	if err := raceConfigErr(opts); err != nil {
		t.Fatalf("dsttest: %v (checked before any seed or worker starts)", err)
	}
	r := &runner{t: t, opts: opts, setup: setup, failed: treeFailed(t, execution.IsWorker())}
	key := runnerKey{t.Name(), realTB(t)}
	runnersMu.Lock()
	n := runners[key]
	runners[key] = n + 1
	runnersMu.Unlock()
	if target, ok := os.LookupEnv(workerEnv); ok {
		idx, name, _ := strings.Cut(target, ":")
		want, _ := strconv.Atoi(idx)
		if name == t.Name() && want == n {
			checkPriorMet(name, want)
			r.heapLimit = execution.WorkerHeap()
			if err := raceQuietT(t); err != nil { // race detection: the filter, not testing, judges the worker's races
				fmt.Fprintf(os.Stderr, "dsttest: worker: %v\n", err)
				os.Exit(3)
			}
			if err := execution.Serve(optionsTag(opts), r.handle, usage); err != nil {
				fmt.Fprintf(os.Stderr, "dsttest: worker: %v\n", err)
				os.Exit(3)
			}
			os.Exit(0)
		}
		r.skip = true
		var why string
		r.replay, why = meetPrior(t, n, optionsTag(opts), name, want)
		if name == t.Name() || strings.HasPrefix(name, t.Name()+"/") {
			noteEarlierRun(t, key, n, name, want, why)
		}
		return r
	}
	recordPrior(r, n)
	if d, ok := deadlineOf(t, os.Getenv, procStart); ok {
		r.deadline, r.cutoff = d, cutoffOf(d, procStart)
	}
	if opts.inProcess || *flagInProcess || !execution.Supported() || t.Name() == "" {
		raceNote(t, opts, inProcessWhy(opts, t))
		b := budget(opts.Parallel)
		if opts.budget != nil {
			b = *opts.budget
		}
		r.heapLimit = b.Heap * uint64(max(opts.Parallel, 1))
		r.ex = execution.InProcess(opts.Parallel, r.handle)
		r.hits0 = plantcount.All()
	} else {
		b := budget(opts.Parallel)
		if opts.budget != nil {
			b = *opts.budget
		}
		env := []string{workerEnv + "=" + strconv.Itoa(n) + ":" + t.Name()}
		if opts.replayOf != 0 {
			env = append(env, replayBundleEnv+"="+strconv.Itoa(opts.replayOf))
		}
		raceNote(t, opts, "")
		if raceInWorkers(opts) {
			env = append(env, sched.RaceEnv+"=1") // the workers' runs have race detection
		}
		file, err := writePrior(r)
		if err != nil {
			t.Fatalf("dsttest: handing the earlier runs' reports to the workers: %v", err)
		}
		if file != "" {
			env = append(env, priorEnv+"="+file)
			r.priorFile = file
		}
		sp := execution.Spawn{Test: t.Name(), Env: env, Tag: optionsTag(opts), RaceLog: raceInWorkers(opts)}
		if !r.cutoff.IsZero() {
			// Workers live half the margin past the cutoff, so seeds in
			// flight finish, and this process still has time to report.
			sp.Ends = r.cutoff.Add(r.deadline.Sub(r.cutoff) / 2)
		}
		r.ex = execution.Workers(sp, opts.Parallel, b)
	}
	return r
}

// inProcessWhy is why a runner runs its seeds in this process.
func inProcessWhy(o Options, t testing.TB) string {
	switch {
	case *flagInProcess:
		return "-dst.inprocess"
	case !execution.Supported():
		return "no worker processes on this platform"
	case t.Name() == "":
		return "a testing.TB with no name"
	}
	return "the kit's own in-process runner"
}

// replayed is what a skipped runner's next call returns: the report the
// call returned in the test's process, or an empty one (a run off the
// worker's path, or a report too large to hand over).
func (r *runner) replayed() Report {
	if len(r.replay) == 0 {
		return Report{}
	}
	rep := r.replay[0]
	r.replay = r.replay[1:]
	return rep
}

var (
	earlierMu sync.Mutex
	earlier   = map[runnerKey]*earlierRun{}
)

// noteEarlierRun is called in a worker serving run want of test target
// (its runners counted from 0) as test t, target or one target is a
// subtest of, makes an earlier runner, n. It returned the report the
// test's own call did, or none (why). If the test then ends before it
// reaches run want, it took another path in this process, and the worker
// says so where the parent shows its output, instead of the parent's bare
// "ended before it was ready" ([worker-explains-early-end]).
func noteEarlierRun(t testing.TB, key runnerKey, n int, target string, want int, why string) {
	earlierMu.Lock()
	defer earlierMu.Unlock()
	last := earlier[key]
	earlier[key] = &earlierRun{n: n, at: callerOutside(), why: why}
	if last != nil {
		return // its Cleanup is registered: it reads the latest
	}
	t.Cleanup(func() {
		earlierMu.Lock()
		e := earlier[key]
		earlierMu.Unlock()
		how := "returned or skipped"
		if t.Failed() {
			how = "failed"
		}
		got := "returned the report the test's own did"
		hint := "Make the runs, and what decides them, independent of what differs between processes (the time, randomness, the environment, a map's order)"
		if e.why != "" {
			got = e.why
			hint = "Make every run first, unconditionally and in a fixed order, then assert on their reports"
		}
		fmt.Fprintf(os.Stderr, "dsttest: this worker ran %s again to serve its run %d of %s (runs counted from 1), "+
			"but the test %s before reaching it. Its last run before that, run %d of %s (%s), %s. %s ([worker-explains-early-end]).\n",
			strings.SplitN(target, "/", 2)[0], want+1, target, how, e.n+1, t.Name(), e.at, got, hint)
	})
}

type earlierRun struct {
	n       int
	at, why string
}

// callerOutside is the file:line of the first caller outside this
// package: the test's own call.
func callerOutside() string {
	pcs := make([]uintptr, 16)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for {
		f, more := frames.Next()
		if !strings.Contains(f.Function, "go-dst-kit/dsttest.") {
			return filepath.Base(f.File) + ":" + strconv.Itoa(f.Line)
		}
		if !more {
			return "?"
		}
	}
}

// outerPoisoned: a run in this process failed the test's own
// *testing.T, which stays failed: a worker reports itself poisoned, and is
// replaced ([outer-tb-flip]).
var outerPoisoned atomic.Bool

// outerFailed is the failure of a run that failed the test's own
// *testing.T: simulated code called t.Errorf (or Fail) on the t the test
// function has, which the run can't tie to anything it checks, and which a
// worker process never reports ([outer-tb-flip]). own: the t given to the
// runner (or a subtest of it) failed; else only a t above it did, which in
// this process another test running beside it (a parallel subtest) or a
// race report fails too, so the message says it may not be the seed's.
func outerFailed(own bool) error {
	if !own {
		return &MisuseError{Message: outerTreeMessage}
	}
	return &MisuseError{Message: outerMessage}
}

// outerFlip reports whether err is outerFailed's.
func outerFlip(err error) bool {
	var me *MisuseError
	return errors.As(err, &me) && (me.Message == outerMessage || me.Message == outerTreeMessage)
}

const outerTreeMessage = "dsttest: the test tree failed during this seed's run (another subtest or a race report may be the cause): not the t given to Run, but a t above it (its parent, which a subtest running in parallel beside it or a race report also fails). " +
	"If it was simulated code failing the test's own *testing.T (the parent t, one a mock controller holds), that failure isn't the seed's: inside a simulation, assert with h.T(check), whose failures fail the seed. Replay the seed alone (-dst.seed) to tell ([outer-tb-flip])"

const outerMessage = "dsttest: simulated code failed the test's own *testing.T (t.Error, t.Errorf or t.Fail, from h.Go, a host or a check, on a t of the test: the one given to Run, its parent, or one a mock controller holds): " +
	"that failure isn't the seed's, and in a worker process it is never reported. Inside a simulation, assert with h.T(check), whose failures fail the seed ([outer-tb-flip])"

// outerUnattributed is the test's failure when the test's tree failed
// during a run in this process with other runs in flight: which run did it
// is unknown, so none is blamed ([outer-tb-flip]).
func outerUnattributed(paths []string) error {
	return &MisuseError{Message: fmt.Sprintf("dsttest: simulated code failed the test's own *testing.T (t.Error, t.Errorf or t.Fail on a t the test captured, from h.Go, a host or a check) during one of the runs %s, which ran at once in this process: "+
		"no seed is blamed. Rerun with -dst.parallel=1 to find it, or assert with h.T(check), whose failures fail the seed ([outer-tb-flip])", strings.Join(paths, ", "))}
}

// inFlight are the runs this process is running: a flip of the test's
// tree is a run's only if no other ran beside it.
var inFlight flights

type flights struct {
	mu   sync.Mutex
	now  map[int]*flightRec // running, by start number
	next int                // the next start's number
}

// flightRec is a running run's: its path, and the paths of the runs
// started since it did. A run's record goes when it ends, so the set holds
// only what is in flight.
type flightRec struct {
	path  string
	since []string
}

// flight is one run's record: its start number, and the runs in flight
// when it started.
type flight struct {
	n      int
	before []string
}

func (f *flights) start(path string) flight {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.now == nil {
		f.now = map[int]*flightRec{}
	}
	fl := flight{n: f.next}
	f.next++
	for _, k := range slices.Sorted(maps.Keys(f.now)) {
		fl.before = append(fl.before, f.now[k].path)
		f.now[k].since = append(f.now[k].since, path)
	}
	f.now[fl.n] = &flightRec{path: path}
	return fl
}

// end reports whether the run was alone (none in flight when it started,
// none started since), and every run beside it, its own first; it forgets
// the run.
func (f *flights) end(fl flight) (alone bool, during []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := f.now[fl.n]
	delete(f.now, fl.n)
	during = append([]string{rec.path}, fl.before...)
	during = append(during, rec.since...)
	return len(during) == 1, during
}

// treeFailed returns whether the test tree tb is in has failed: in a
// worker (root), any test of the process, which runs this one test alone;
// otherwise tb's top-level test, which a subtest's failure marks failed
// too (testing marks parents failed, never children). So a failure on a t
// other than tb (the parent of the subtest that called Sweep, a mock
// controller's) is seen ([outer-tb-flip]). It reads testing's tree by
// reflection; where that fails (a TB of no *testing.T, a testing that
// changed), it is tb.Failed.
func treeFailed(tb testing.TB, root bool) func() bool {
	v := reflect.ValueOf(realTB(tb))
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return tb.Failed
	}
	c := v.Elem().FieldByName("common")
	if !c.IsValid() || c.Kind() != reflect.Struct {
		return tb.Failed
	}
	cur := reflect.NewAt(c.Type(), unsafe.Pointer(c.UnsafeAddr())) // *common
	parent := func(x reflect.Value) reflect.Value {
		f := x.Elem().FieldByName("parent")
		if !f.IsValid() || f.Kind() != reflect.Pointer || f.Type() != x.Type() {
			return reflect.Value{}
		}
		p := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
		if p.IsNil() {
			return reflect.Value{}
		}
		return reflect.NewAt(p.Type().Elem(), p.UnsafePointer())
	}
	for {
		p := parent(cur)
		if !p.IsValid() || !root && !parent(p).IsValid() {
			break // the root, or (not root) cur is a top-level test
		}
		cur = p
	}
	m := cur.MethodByName("Failed")
	if !m.IsValid() || m.Type().NumIn() != 0 || m.Type().NumOut() != 1 || m.Type().Out(0).Kind() != reflect.Bool {
		return tb.Failed
	}
	return func() bool { return tb.Failed() || m.Call(nil)[0].Bool() }
}

// usage is a worker's report after each run: what the runs left parked
// for good, and the plant switches' counters.
func usage() wire.Usage {
	g, runs := sched.Parked()
	return wire.Usage{Parked: g, ParkedRuns: runs, Counters: plantcount.All(), Poisoned: outerPoisoned.Load() || raceRetire.Load()}
}

// Close ends the runner's workers.
func (r *runner) Close() {
	if r.ex != nil {
		r.ex.Close()
	}
	if r.priorFile != "" {
		os.Remove(r.priorFile)
	}
}

// Run runs paths under variant v and returns their Results, in order.
func (r *runner) Run(paths []Path, v variant) []Result {
	out := make([]Result, len(paths))
	if r.skip {
		return out
	}
	reqs := make([]request, len(paths))
	for i, p := range paths {
		reqs[i] = request{Path: p.String(), Variant: v}
	}
	r.run(reqs, func(i int, rr resultRecord, _ int) ([]followUp, bool) {
		out[i] = rr.R
		out[i].vlog = rr.Log
		return nil, false
	})
	return out
}

// followUp is a request to run next, in another worker than the one whose
// result asked for it if avoid, and in a worker that has run no job if
// fresh (ahead of the jobs that aren't); with beforeCut, only if it can
// start before the sweep's cutoff.
type followUp struct {
	request
	avoid     bool
	fresh     bool
	beforeCut bool
}

// run runs reqs. Each one's result goes to out, with i its index: in
// reqs, or for a follow-up out returned, numbered on after them in the
// order returned. Follow-ups run before the requests not yet started;
// stop drops those.
func (r *runner) run(reqs []request, out func(i int, rr resultRecord, worker int) (more []followUp, stop bool)) {
	index := map[uint64]int{}
	paths := map[uint64]string{}
	n := 0
	job := func(q request, avoid int, fresh bool, notAfter time.Time) execution.Job {
		id := r.nextID
		r.nextID++
		index[id], paths[id] = n, q.Path
		n++
		return execution.Job{ID: id, Body: encodeRequest(q), Avoid: avoid, Fresh: fresh, NotAfter: notAfter}
	}
	jobs := make([]execution.Job, len(reqs))
	for i, q := range reqs {
		jobs[i] = job(q, 0, false, time.Time{})
	}
	err := r.ex.Do(jobs, func(o execution.Outcome) ([]execution.Job, bool) {
		var rr resultRecord
		if o.Crash != nil {
			p, _ := ParsePath(paths[o.ID])
			rr.unfinished = r.outOfTime(o.Crash, time.Now())
			rr.ran = o.Crash.Ran
			rr.R = Result{Seed: p.Seed, Path: p, Err: &EndedError{Seed: p.Seed, How: o.Crash.How, Output: o.Crash.Output, ran: o.Crash.Ran}}
			rr.R.Kind = failureOf(rr.R.Err).Kind
			// The worker's record never came back: its detection flags are
			// the ones its runs had (REVIEW-B N8: a race worker's replay
			// line needs -race).
			rr.R.detection = detectionFlags(raceInWorkers(r.opts))
		} else {
			var err error
			rr, err = decodeResult(o.Body)
			r.slowest = max(r.slowest, rr.R.Wall)
			if err != nil {
				p, _ := ParsePath(paths[o.ID])
				rr.R = Result{Seed: p.Seed, Path: p, Err: fmt.Errorf("dsttest: decoding the result of %v: %v", p, err)}
			}
			if o.Race != "" { // [worker-races-reported]
				// Keep the seed's own failure too: the race wraps it, so
				// errors.As finds both and the message shows both. The race
				// is the outer error: a race detector report poisons the
				// whole worker process, so it decides the Kind.
				race := &RaceError{Seed: rr.R.Seed, Report: o.Race, err: rr.R.Err}
				rr.R.Err = race
				rr.R.Kind = failureOf(rr.R.Err).Kind
			}
		}
		more, stop := out(index[o.ID], rr, o.Worker)
		var mj []execution.Job
		for _, f := range more {
			avoid := 0
			if f.avoid {
				avoid = o.Worker
			}
			var notAfter time.Time
			if f.beforeCut {
				notAfter = r.cutoff
			}
			mj = append(mj, job(f.request, avoid, f.fresh, notAfter))
		}
		return mj, stop
	})
	if err != nil && r.soft {
		r.execErr = err
	} else if err != nil {
		r.t.Fatalf("dsttest: %v\nThe workers run the test function again up to the call that made this runner (Run, Sweep, Explore, Plants): it must get there the same way in a new process (see runner).", err)
	}
}

// outOfTime reports whether a job that ended its worker is one that ran
// out of the test's time, not one that hung: the worker's timeout ended
// it past the cutoff, and it hadn't run for as long as the whole margin
// or four times the slowest run that finished.
func (r *runner) outOfTime(c *execution.Crash, now time.Time) bool {
	return c.TimedOut && !r.cutoff.IsZero() && !now.Before(r.cutoff) &&
		c.Ran < max(r.deadline.Sub(r.cutoff), 4*r.slowest)
}

// unfinishedNote names the runs outOfTime set aside, "" for none.
func (r *runner) unfinishedNote() string {
	if len(r.unfinished) == 0 {
		return ""
	}
	var list []string
	for _, seed := range slices.Sorted(maps.Keys(r.unfinished)) {
		if len(list) == 8 {
			list = append(list, fmt.Sprintf("and %d more", len(r.unfinished)-8))
			break
		}
		list = append(list, fmt.Sprintf("%d (after %v)", seed, r.unfinished[seed].Round(time.Millisecond)))
	}
	return fmt.Sprintf(". Still running when their workers were ended, so counted as not run, not as hung: seeds %s; if one of them never finishes, replay it alone (-dst.seed=N)", strings.Join(list, ", "))
}

// handle runs one request: the same in a worker and in-process.
func (r *runner) handle(body []byte) []byte {
	if r.opts.FreshPools { // [pools-emptied-between-seeds]
		// Two GCs empty every process-wide pool (the second empties what
		// the first moved to the victim cache), so the run starts with the
		// pools a library keeps buffers in — encoding/json/v2's streaming
		// encoders — as empty as in a fresh process, whatever the seeds
		// this process ran before left in them. The kit's own encoding of
		// the request and result uses pools of its own, below, and the run
		// never reads them.
		runtime.GC()
		runtime.GC()
	}
	var rr resultRecord
	q, err := decodeRequest(body)
	if err != nil {
		rr.R.Err = fmt.Errorf("dsttest: a request: %v", err)
		return encodeResult(rr)
	}
	p, err := ParsePath(q.Path)
	if err != nil {
		rr.R.Err = fmt.Errorf("dsttest: a request's path: %v", err)
		return encodeResult(rr)
	}
	// Every run is in flight from here (a bundle's and a pin's too), so
	// a flip of the test's tree is blamed on a run only if it ran alone.
	fl := inFlight.start(p.String())
	ended := false
	defer func() {
		if !ended {
			inFlight.end(fl)
		}
	}()
	o := q.Variant.apply(r.opts)
	o.heapLimit = r.heapLimit
	o.recordPairs = q.Pairs
	if q.Want == wantSteps || q.Want == wantBundle {
		// A recording rerun (a bundle's, a pin's) holds every step and log
		// line: it grows past what the run it repeats used, and a heap
		// failure would lose the bundle as "didn't reproduce" ([heap-limit]).
		o.heapLimit = 0
	}
	if raceVerdictOn() && q.Want != wantResult {
		defer workerRaceLog.skip() // a recording rerun's races are no seed's verdict
	}
	switch q.Want {
	case wantSteps:
		o.recordSteps = true
		if q.BundleDir != "" { // a nondeterministic seed's run: its bundle, whatever it did
			res, err := bundleAt(q.Test, o.withCall(q.Call), r.setup, p, 0, q.BundleDir, nil)
			rr.R = res
			if err != nil {
				rr.Bundle = err.Error()
			}
			rr.Steps, rr.Sites = rr.R.stepLog, siteNames(rr.R.stepLog)
			return encodeResult(rr)
		}
	case wantBundle:
		var raceErr error
		if q.Race != "" {
			raceErr = &RaceError{Seed: p.Seed, Report: q.Race, filtered: true}
		}
		res, err := bundleAt(q.Test, o.withCall(q.Call), r.setup, p, q.Fingerprint, q.BundleDir, raceErr)
		rr.R = res
		if err != nil {
			rr.Bundle = err.Error()
		}
		return encodeResult(rr)
	}
	t0 := time.Now()
	f0, own0 := r.failed(), r.t.Failed()
	var logf func(string, ...any)
	var vlog strings.Builder
	if execution.IsWorker() && *flagVerbose && (*flagSeed != 0 || *flagPath != "") {
		// A replay (-dst.seed, -dst.path with -dst.v) run in a worker
		// (race detection): its event log goes back with the result, for
		// the test's process to print.
		logf = func(format string, args ...any) { fmt.Fprintf(&vlog, format+"\n", args...) }
	}
	if raceVerdictOn() && q.Want == wantResult {
		// Race detection: the seed's race pass, then its invariant pass
		// (raceverdict.go). A recording rerun (a pin's) is the invariant
		// pass alone.
		rr.R = raceSeed(func(o Options) Result {
			if o.racePass {
				return runPath(p, o, r.setup, nil) // the event log is the invariant pass's
			}
			return runPath(p, o, r.setup, logf)
		}, o)
	} else {
		rr.R = runPath(p, o, r.setup, logf)
	}
	rr.Log = vlog.String()
	rr.R.Wall = time.Since(t0)
	flipped := !f0 && r.failed()
	// In a worker, which runs this one test, any flip is the run's; in this
	// process, one only above the runner's t may be a sibling's or a race's.
	own := execution.IsWorker() || !own0 && r.t.Failed()
	alone, during := inFlight.end(fl)
	ended = true
	if flipped { // [outer-tb-flip]
		outerPoisoned.Store(true) // a worker's t stays failed: it is replaced
		switch {
		case !alone: // in this process, beside other runs: whose it was is unknown
			if r.unattributed.CompareAndSwap(false, true) {
				r.t.Errorf("%v", outerUnattributed(during))
			}
		case rr.R.Err == nil:
			rr.R.Err, rr.R.Kind = outerFailed(own), "misuse"
		}
	}
	rr.Checks = rr.R.checks
	if q.Want == wantSteps {
		rr.Steps, rr.Sites = rr.R.stepLog, siteNames(rr.R.stepLog)
	}
	return encodeResult(rr)
}

// runAll runs paths (opts.Parallel at once); the first checks of them,
// and every failing one, run again — in a fresh worker process, one that
// has run no job, so a seed whose run depended on what its worker's
// earlier seeds left behind is caught too ([rerun-fresh-process]); ahead
// of the seeds not yet started, and never once the sweep's deadline cut
// came ([sweep-honours-deadline]) — to check determinism, and a nondeterministic one more times, recording
// every step, to find where (pinpoint): a batch of four, then more
// batches while every rerun played the same, up to pinRuns runs in all
// ([nondeterminism-located]). Without KeepGoing it stops starting runs
// after a failure: those not run have a zero Seed.
func (r *runner) runAll(paths []Path, checks int, pairs bool) ([]Result, []*Divergence) {
	results := make([]Result, len(paths))
	divs := make([]*Divergence, len(paths))
	if r.skip {
		return results, divs
	}
	const (
		batch   = 4         // pinpoint reruns at a time
		pinRuns = 3 * batch // the most a seed is pinpoint-rerun
		retried = "\n  the pinpoint reruns all played the same in this process: what decided the run is probably process-wide here (a map's order, package-level state, a value fixed at init). For reruns in fresh processes, run the test with worker processes (not -dst.inprocess)."
	)
	type kind struct {
		what string // "run", "rerun", "pin"
		of   int    // the path's index
		dir  string // a pin's bundle ("" if bundles are off)
	}
	var kinds []kind
	reqs := make([]request, len(paths))
	for i, p := range paths {
		reqs[i] = request{Path: p.String(), Pairs: pairs}
		kinds = append(kinds, kind{"run", i, ""})
	}
	pins := map[int][]Result{}
	pinDirs := map[int][]string{}
	r.run(reqs, func(i int, rr resultRecord, worker int) ([]followUp, bool) {
		k := kinds[i]
		var more []followUp
		add := func(f followUp, what string) {
			more = append(more, f)
			kinds = append(kinds, kind{what, k.of, f.BundleDir})
		}
		addPins := func(p Path) {
			base := nondetDir(r.t.Name(), r.opts.call, p)
			n := len(pinDirs[k.of]) // the batch's runs number on from the pins so far
			for range batch {
				n++
				q := request{Path: p.String(), Pairs: pairs, Want: wantSteps}
				if base != "" { // each pin writes its bundle ([nondeterministic-bundles])
					q.BundleDir, q.Test, q.Call = filepath.Join(base, fmt.Sprintf("run%d", n)), r.t.Name(), r.opts.call
				}
				add(followUp{request: q}, "pin")
			}
		}
		res := rr.R
		switch k.what {
		case "run":
			if rr.unfinished { // never finished: not a result, and no more seeds start
				if r.unfinished == nil {
					r.unfinished = map[uint64]time.Duration{}
				}
				r.unfinished[res.Seed] = rr.ran
				r.cut = true
				return nil, true
			}
			results[k.of] = res
			// A heap failure is the machine's, not the seed's: a rerun
			// would pass and be called nondeterminism ([heap-limit]).
			if !isHeapLimit(res.Err) && (res.Err != nil || k.of < checks) {
				// Fresh, not just avoided: a worker that has run other
				// seeds may carry what they left behind (process-wide
				// pools, package state), and the check must not land on
				// one ([rerun-fresh-process]).
				add(followUp{request: request{Path: res.Path.String(), Pairs: pairs}, avoid: true, fresh: true, beforeCut: true}, "rerun")
			}
			if !r.cutoff.IsZero() && !time.Now().Before(r.cutoff) {
				r.cut = true // no more seeds start: the sweep reports what it ran ([sweep-honours-deadline])
			}
			return more, (res.Err != nil && !r.opts.KeepGoing) || r.cut
		case "rerun":
			if rr.unfinished { // as one that never started
				break
			}
			if d := compare(results[k.of], res); d != nil {
				divs[k.of] = d
				addPins(res.Path)
			}
		case "pin":
			if rr.unfinished {
				if divs[k.of].At == "" {
					divs[k.of].At = "\n  the test's time ran out before the reruns that locate it finished"
				}
				break
			}
			pins[k.of] = append(pins[k.of], res)
			pinDirs[k.of] = append(pinDirs[k.of], k.dir)
			if len(pins[k.of])%batch != 0 {
				break
			}
			at, a, b := pinpoint(pins[k.of])
			switch {
			case b >= 0: // two reruns played differently: located
				divs[k.of].At = at + keepPinBundles(nondetDir(r.t.Name(), r.opts.call, res.Path), pinDirs[k.of], a, b)
			case len(pins[k.of]) < pinRuns: // all agreed so far: try another batch
				addPins(res.Path)
			default: // every rerun agreed: nothing to locate
				divs[k.of].At = retried + keepPinBundles(nondetDir(r.t.Name(), r.opts.call, res.Path), pinDirs[k.of], 0, -1)
			}
		}
		return more, false
	})
	return results, divs
}

// bundle writes the bundle of a failing Result r, rerunning its path
// with a recorder where the runs run: its directory, or why there is
// none.
func (r *runner) bundle(res Result) (string, error) {
	dir := bundleDir(r.t.Name(), r.opts.call, res.Path)
	if dir == "" || r.skip {
		return "", nil
	}
	if isHeapLimit(res.Err) {
		return "", errors.New("a heap failure depends on the machine's memory and the Go runtime: a rerun may not reproduce it")
	}
	var why string
	var crashed error
	q := request{Path: res.Path.String(), Want: wantBundle, BundleDir: dir, Test: r.t.Name(), Call: r.opts.call, Fingerprint: res.Fingerprint}
	if re := (*RaceError)(nil); errors.As(res.Err, &re) && re.err == nil {
		q.Race = re.Report // race detection alone failed it ([race-bundle-failure])
	}
	r.soft, r.execErr = true, nil
	defer func() { r.soft = false }()
	r.run([]request{q}, func(_ int, rr resultRecord, _ int) ([]followUp, bool) {
		why = rr.Bundle
		var end *EndedError
		if errors.As(rr.R.Err, &end) {
			crashed = end
		}
		return nil, false
	})
	switch {
	case r.execErr != nil:
		return "", r.execErr
	case crashed != nil:
		return "", fmt.Errorf("the rerun of %v ended the process: no bundle", res.Path)
	case why != "":
		return "", errors.New(why)
	}
	return dir, nil
}

// reached is how often each plant switch was reached by the runner's
// runs so far.
func (r *runner) reached(names []string) []int64 {
	out := make([]int64, len(names))
	if r.skip {
		return out
	}
	if r.hits0 != nil {
		now := plantcount.All()
		for i, n := range names {
			out[i] = now[n] - r.hits0[n]
		}
		return out
	}
	for _, u := range execution.UsageOf(r.ex) {
		for i, n := range names {
			out[i] += u.Counters[n]
		}
	}
	return out
}

// pinpointOf describes the first step where the first of runs (which
// recorded every step) and a later one that played differently differ
// ("" if every pair's step logs agreed).
func pinpointOf(runs []Result) string {
	at, _, _ := pinpoint(runs)
	return at
}

// pinpoint is pinpointOf, and the indices of the two runs it compared
// (0 and -1 if every pair's step logs agreed).
func pinpoint(runs []Result) (string, int, int) {
	names := map[uint64]string{}
	for _, r := range runs {
		for k, v := range r.sites {
			names[k] = v
		}
	}
	first := runs[0]
	for i, r := range runs[1:] {
		if r.Fingerprint != first.Fingerprint || outcome(r) != outcome(first) {
			if at, same := firstDifference(first.stepLog, r.stepLog, names); !same {
				return at, 0, i + 1
			}
		}
	}
	return "", 0, -1
}

// nondetDir is where a nondeterministic seed's runs' bundles go: beside
// its failure bundle's directory ("" if bundles are off).
func nondetDir(test string, call int, p Path) string {
	dir := bundleDir(test, call, p)
	if dir == "" {
		return ""
	}
	return dir + "-nondeterministic"
}

// keepPinBundles keeps the bundles of the pin runs a and b (indices into
// dirs) as base/A and base/B, removes the others, and says where they
// are: two runs of one seed that played differently, for dst diff
// ([nondeterministic-bundles]). With b < 0 (every rerun agreed: nothing
// to compare) it keeps none. It is "" when it kept none.
func keepPinBundles(base string, dirs []string, a, b int) string {
	if base == "" {
		return ""
	}
	if b < 0 {
		for _, d := range dirs {
			os.RemoveAll(d)
		}
		os.Remove(base)
		return ""
	}
	keep := func(i int, name string) string {
		if i < 0 || i >= len(dirs) || dirs[i] == "" {
			return ""
		}
		if _, err := os.Stat(filepath.Join(dirs[i], "manifest.json")); err != nil {
			return ""
		}
		to := filepath.Join(base, name)
		os.RemoveAll(to)
		if os.Rename(dirs[i], to) != nil {
			return ""
		}
		return to
	}
	ba, bb := keep(a, "A"), keep(b, "B")
	for _, d := range dirs {
		os.RemoveAll(d)
	}
	if ba != "" && bb != "" {
		return fmt.Sprintf("\n  bundles of two runs that played differently: dst diff %s %s", ba, bb)
	}
	return ""
}

// siteNames names the sites a step log holds, in this process.
func siteNames(log []sched.StepRecord) map[uint64]string {
	out := map[uint64]string{}
	for _, r := range log {
		for _, s := range []uint64{r.Resume, r.Handoff} {
			if n := sched.SiteName(s); n != "" {
				out[s] = n
			}
		}
	}
	return out
}

// budget is a worker's budget, one of n: -dst.budget, else 1000 runs,
// 4000 goroutines left parked, and a heap of a quarter of the machine's
// memory shared by the n workers, between 128 MiB and 1 GiB
// ([worker-heap-default]).
func budget(n int) execution.Budget {
	b := execution.Budget{Jobs: 1000, Parked: 4000, Heap: execution.DefaultHeap(execution.PhysicalMemory(), n)}
	for _, kv := range strings.Split(*flagBudget, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), ":")
		if !ok {
			continue
		}
		n, err := parseSize(v)
		if err != nil {
			panic(fmt.Sprintf("dsttest: -dst.budget=%q: %v", *flagBudget, err))
		}
		switch k {
		case "runs":
			b.Jobs = int(n)
		case "parked":
			b.Parked = int64(n)
		case "heap":
			b.Heap = n
		default:
			panic(fmt.Sprintf("dsttest: -dst.budget=%q: %q isn't runs, parked or heap", *flagBudget, k))
		}
	}
	return b
}

// parseSize parses a count with an optional k, m or g (powers of 1024).
func parseSize(s string) (uint64, error) {
	mult := uint64(1)
	switch {
	case strings.HasSuffix(s, "k"):
		mult, s = 1<<10, strings.TrimSuffix(s, "k")
	case strings.HasSuffix(s, "m"):
		mult, s = 1<<20, strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "g"):
		mult, s = 1<<30, strings.TrimSuffix(s, "g")
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err == nil && n > math.MaxUint64/mult {
		return 0, fmt.Errorf("%s%s is more than fits (2^64-1)", s, map[uint64]string{1: "", 1 << 10: "k", 1 << 20: "m", 1 << 30: "g"}[mult])
	}
	return n * mult, err
}

// optionsTag names a runner's options, so a worker that reached a runner
// with other options than the test's (a test that takes another path in
// a new process: a map's order, the environment) is refused rather than
// answering for it. It reads every value of the options but functions,
// channels and what pointers point to (which may differ between
// processes, as may FirstSeed, which -dst.first=random draws per process,
// Corpus, a t.TempDir() perhaps, and Parallel, which defaults to the
// process's GOMAXPROCS (a worker's is its share): only the test's process
// uses them).
func optionsTag(o Options) string {
	o.FirstSeed, o.Corpus, o.Parallel, o.call = 0, "", 0, 0
	var b strings.Builder
	describe(&b, reflect.ValueOf(o), 0)
	h := fnv.New64a()
	h.Write([]byte(b.String()))
	return fmt.Sprintf("%016x", h.Sum64())
}

func describe(b *strings.Builder, v reflect.Value, depth int) {
	if depth > 12 {
		b.WriteString("…")
		return
	}
	switch v.Kind() {
	case reflect.Invalid:
		b.WriteString("nil")
	case reflect.Bool:
		fmt.Fprint(b, v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		fmt.Fprint(b, v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		fmt.Fprint(b, v.Uint())
	case reflect.Float32, reflect.Float64:
		fmt.Fprint(b, v.Float())
	case reflect.Complex64, reflect.Complex128:
		fmt.Fprint(b, v.Complex())
	case reflect.String:
		fmt.Fprintf(b, "%q", v.String())
	case reflect.Slice, reflect.Array:
		b.WriteString("[")
		for i := range v.Len() {
			describe(b, v.Index(i), depth+1)
			b.WriteString(",")
		}
		b.WriteString("]")
	case reflect.Map:
		var kv []string
		for _, k := range v.MapKeys() {
			var e strings.Builder
			describe(&e, k, depth+1)
			e.WriteString(":")
			describe(&e, v.MapIndex(k), depth+1)
			kv = append(kv, e.String())
		}
		slices.Sort(kv)
		b.WriteString("{" + strings.Join(kv, ",") + "}")
	case reflect.Struct:
		b.WriteString(v.Type().String() + "{")
		for i := range v.NumField() {
			describe(b, v.Field(i), depth+1)
			b.WriteString(";")
		}
		b.WriteString("}")
	case reflect.Interface:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		describe(b, v.Elem(), depth+1)
	default: // func, chan, pointer, unsafe pointer: their identity is per process
		b.WriteString(v.Kind().String())
	}
}
