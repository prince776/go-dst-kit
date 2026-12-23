// Package execution runs jobs: in this process, or in worker processes
// of the test binary. One interface, two implementations; a caller picks
// one and nothing above it knows which.
//
// A job is opaque bytes, handled by the same function either way (the
// caller's handler: decode, run, encode), so a result in-process and from
// a worker went through the same encoding. Workers add what one process
// can't give:
//   - a job that ends its process (os.Exit, a fatal runtime error, a
//     signal) is one crashed job, with the output it printed, and the
//     others go on in a replacement worker;
//   - a worker is replaced once its budget is spent (jobs, goroutines its
//     runs left parked, heap), which frees what those runs left behind;
//   - a job can be kept off a given worker (Job.Avoid), so a rerun runs in
//     another process;
//   - a job can ask for a worker that has run no job (Job.Fresh), so it
//     runs in a process whose history is only its own start.
//
// The coordinator (the process calling Do) holds all state across jobs;
// a worker holds nothing but what its budget measures.
//
// What it guarantees is stated, and tested, in dsttest, which drives it
// (each id below is a law of dsttest's):
//   - [exec-same] A job's result is the same in-process and in a worker.
//   - [worker-races-reported] In a -race build, a data race the race
//     detector finds in a worker during a job is that job's
//     (Outcome.Race, with the report), as the race fails a test that runs
//     in this process; with Spawn.RaceLog the worker judges its own
//     ([race-verdict]), and Outcome.Race stays empty.
//   - [process-end-is-one-seed] A job that ends its worker is one crashed
//     job, with its output; the rest run.
//   - [worker-recycle] A worker past its budget is replaced, and so is
//     one that reports itself poisoned (Usage.Poisoned).
//   - [no-seed-in-coordinator] Under Workers, no job runs in the
//     coordinator.
//   - [worker-gomaxprocs] Unless the environment sets GOMAXPROCS (or the
//     command line -test.cpu), each worker runs with GOMAXPROCS 1, however
//     many workers there are: a run is one goroutine at a time, and more
//     Ps only add thread wake-ups to each handoff (tutorial ch5, one
//     worker: 2 or 8 Ps were 14-20% slower than 1).
//
// Verified:
//   - [breach-never-hangs] A worker that breaks the protocol doesn't keep
//     Do waiting, and nothing it sent is given out as a sound answer: one
//     that dies in the middle of an answer is a crashed job; one that
//     sends what isn't a message is killed, its job a crashed job saying
//     so; one that answers a job it wasn't given fails Do, saying so.
//   - [hung-worker-is-one-job] A worker that never answers its job and
//     never ends (blocked outside any run) doesn't keep Do waiting past
//     this process's own -test.timeout: the worker's (Spawn.Ends, else a
//     margin short of this process's) is shorter, so its testing package
//     ends it first, and the job is a crashed job (Crash.TimedOut, with
//     how long it Ran) with "test timed out" and what the worker printed.
//     With no -test.timeout and no Ends there is no limit, as for any
//     test.
//   - [refused-worker-is-silent] A worker whose hello is another
//     version's, or for another call (Spawn.Tag), is killed: Do fails
//     saying so, and gives out none of its answers.
//   - [unready-worker-fails-do] A worker that can't be started, or ends
//     before its hello, fails Do (with what it printed); a job it was
//     given has no outcome. One that hung before its hello, until its
//     timeout, fails Do saying it hung, with its goroutines.
//   - [default-workers] With no count given, the number of workers is
//     GOMAXPROCS, but no more than fit in a quarter of physical memory
//     at 512 MiB each (rounded to the nearest, at least 1); GOMAXPROCS
//     where memory can't be read (DefaultWorkers).
//   - [fresh-first] Under Workers, a Fresh job starts ahead of every job
//     that isn't Fresh: on a new worker if fewer than n are live, else on
//     the replacement of the first worker to come free. Under either, a
//     job whose NotAfter has passed before it started never starts and has
//     no outcome.
//   - [dispatch-is-constant] Handing out a job costs the same however
//     many are waiting: a sweep's time grows with its seeds, not their
//     square. Jobs still start in order, follow-ups first.
//   - [worker-heap-default] With no heap budget given, a worker's is a
//     quarter of the machine's physical memory shared by the n workers,
//     at least 128 MiB and at most 1 GiB (DefaultHeap); 1 GiB where
//     physical memory can't be read. It is read with the standard library
//     alone: sysctl hw.memsize on macOS, /proc/meminfo's MemTotal on
//     Linux.
//   - [worker-tempdir-cleaned] A worker's TMPDIR is its own directory,
//     removed when the worker exits (normally, killed, or crashed): the
//     testing package's t.TempDir() cleanups can't survive a worker's
//     os.Exit. A worker's os.TempDir() differs from the coordinator's;
//     bundle directories are safe: they are computed in the coordinator
//     and passed to workers as absolute paths.
package execution

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/internal/execution/wire"
)

// Job is one unit of work. Avoid, if not 0, is a worker (Outcome.Worker)
// the job must not run on: a rerun that has to run in another process.
// Fresh asks for a worker that has run no job — a process whose history is
// only its own start — which a worker that has run jobs can't be: it may
// carry what they left behind. Under Workers a Fresh job runs on a new
// worker as its first job, ahead of every job that isn't Fresh; in-process,
// every job runs in this process and Avoid and Fresh are ignored. NotAfter,
// if not zero, is when the job may no longer start: one still waiting then
// is dropped, with no outcome (a determinism rerun past the test's
// deadline cut).
type Job struct {
	ID       uint64
	Body     []byte
	Avoid    int
	Fresh    bool
	NotAfter time.Time
}

// Outcome is a job's result: Body, the handler's answer; or Crash, when
// the job ended its process. Worker is where it ran (1, 2, ...: a worker
// that replaces one gets a new number).
type Outcome struct {
	ID     uint64
	Body   []byte
	Crash  *Crash
	Worker int
	// Race is the race detector's report of data races the job made (a
	// -race build): what the worker printed during the job. Empty for a
	// worker with a race log (Spawn.RaceLog), which judges its own.
	Race string
}

// Crash is how a job ended its worker: How ("exit status 3", "signal:
// killed", with the fatal error's line when it printed one) and Output,
// what the worker printed (stdout and stderr) from the job's start, the
// last 64 KiB of it.
type Crash struct {
	How    string
	Output string
	// TimedOut: the worker was ended by its own timeout (Spawn.Ends, or
	// childTimeout) with the job unanswered, after Ran on it. Whether the
	// job hung or just ran out of time is the caller's to judge.
	TimedOut bool
	Ran      time.Duration
}

// Handler answers one job's body.
type Handler func(body []byte) []byte

// Executor runs jobs.
type Executor interface {
	// Do runs jobs and calls out with each outcome, one at a time, in the
	// order they finish. out may return follow-up jobs, which run before
	// the jobs not yet started, and stop, which drops those (follow-ups
	// still run). Do returns once every job it started is done; its error
	// is a failure of the executor itself (a worker that never started),
	// not of a job.
	Do(jobs []Job, out func(Outcome) (more []Job, stop bool)) error
	// Close ends the workers.
	Close() error
}

// ---- in-process ----

type inProcess struct {
	n      int
	handle Handler
	looked int // the last Do's queue.looked
}

// InProcess runs up to n jobs at once in goroutines of this process.
func InProcess(n int, handle Handler) Executor { return &inProcess{n: max(n, 1), handle: handle} }

func (e *inProcess) Close() error { return nil }

func (e *inProcess) Do(jobs []Job, out func(Outcome) ([]Job, bool)) error {
	q := newQueue(jobs)
	type done struct{ o Outcome }
	results := make(chan done)
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	running := 0
	finished := false
	for w := 1; w <= e.n; w++ {
		go func() {
			for {
				mu.Lock()
				for !finished && q.expire(time.Now()).empty() {
					cond.Wait()
				}
				if finished {
					mu.Unlock()
					return
				}
				j := q.next(func(Job) bool { return true })
				running++
				mu.Unlock()
				results <- done{Outcome{ID: j.ID, Body: e.handle(j.Body), Worker: w}}
			}
		}()
	}
	for {
		mu.Lock()
		if q.expire(time.Now()).empty() && running == 0 {
			e.looked = q.looked
			finished = true
			cond.Broadcast()
			mu.Unlock()
			return nil
		}
		mu.Unlock()
		d := <-results
		more, stop := out(d.o)
		mu.Lock()
		running--
		q.add(more, stop)
		cond.Broadcast()
		mu.Unlock()
	}
}

// queue is the jobs to start: follow-ups first, in order, then the rest.
// A dispatch costs the same however many jobs wait: the queue counts what
// it would otherwise search for ([dispatch-is-constant]).
type queue struct {
	urgent, pending jobList
	// due is no later than the earliest NotAfter of a waiting job (zero:
	// none has one): before it, nothing can have expired.
	due time.Time
	// looked counts the jobs examined or moved, for [dispatch-is-constant].
	looked int
}

// jobList is waiting jobs in order, and how many of them are Fresh.
type jobList struct {
	jobs  []Job
	fresh int
}

// newQueue is a queue of a copy of jobs.
func newQueue(jobs []Job) *queue {
	q := &queue{}
	q.push(&q.pending, jobs)
	return q
}

func (q *queue) push(l *jobList, jobs []Job) {
	for _, j := range jobs {
		if j.Fresh {
			l.fresh++
		}
		q.note(j.NotAfter)
	}
	l.jobs = append(l.jobs, jobs...)
}

func (q *queue) note(notAfter time.Time) {
	if !notAfter.IsZero() && (q.due.IsZero() || notAfter.Before(q.due)) {
		q.due = notAfter
	}
}

func (q *queue) empty() bool { return len(q.urgent.jobs) == 0 && len(q.pending.jobs) == 0 }

// hasFresh reports whether a Fresh job waits.
func (q *queue) hasFresh() bool { return q.urgent.fresh+q.pending.fresh > 0 }

// expire drops the jobs whose NotAfter has passed, and returns q.
func (q *queue) expire(now time.Time) *queue {
	if q.due.IsZero() || now.Before(q.due) {
		return q
	}
	q.due = time.Time{}
	for _, l := range []*jobList{&q.urgent, &q.pending} {
		q.looked += len(l.jobs)
		l.jobs = slices.DeleteFunc(l.jobs, func(j Job) bool {
			gone := !j.NotAfter.IsZero() && !now.Before(j.NotAfter)
			if !gone {
				q.note(j.NotAfter)
			} else if j.Fresh {
				l.fresh--
			}
			return gone
		})
	}
	return q
}

func (q *queue) add(more []Job, stop bool) {
	q.push(&q.urgent, more)
	if stop {
		q.pending = jobList{}
	}
}

// clear drops every waiting job.
func (q *queue) clear() { q.urgent, q.pending = jobList{}, jobList{} }

// next takes the first job ok accepts, follow-ups first; ok(job) false
// for every one leaves them all (a zero Job, with q unchanged: the caller
// checked).
func (q *queue) next(ok func(Job) bool) Job {
	for _, l := range []*jobList{&q.urgent, &q.pending} {
		for i, j := range l.jobs {
			q.looked++
			if ok(j) {
				// The jobs ahead of it move up one, and the front goes: no
				// cost in the jobs behind.
				q.looked += i
				copy(l.jobs[1:i+1], l.jobs[:i])
				l.jobs[0] = Job{} // let the body go
				l.jobs = l.jobs[1:]
				if j.Fresh {
					l.fresh--
				}
				return j
			}
		}
	}
	return Job{}
}

func (q *queue) find(ok func(Job) bool) bool {
	for _, l := range []*jobList{&q.urgent, &q.pending} {
		for _, j := range l.jobs {
			q.looked++
			if ok(j) {
				return true
			}
		}
	}
	return false
}

// ---- workers ----

// Budget is when a worker is replaced: after Jobs jobs, or once its runs
// left Parked goroutines parked for good, or its heap reached Heap bytes
// (each 0: no limit).
type Budget struct {
	Jobs   int
	Parked int64
	Heap   uint64
}

func (b Budget) spent(u wire.Usage) bool {
	return u.Poisoned || b.Jobs > 0 && u.Jobs >= b.Jobs || b.Parked > 0 && u.Parked >= b.Parked || b.Heap > 0 && u.Heap >= b.Heap
}

// Spawn says how to start a worker: the test binary, rerunning Test (a
// test's name, as t.Name() gives it) with Env added, and the flags this
// process was given (but those that would make the worker run other
// tests, or overwrite this one's profiles).
type Spawn struct {
	Test string
	Env  []string
	// Tag is what the worker must say it serves (Serve's tag): a worker
	// that reached something else is refused, and Do fails.
	Tag string
	// RaceLog (race detection, in a -race build): each worker's race
	// detector writes its reports to a log of its own in the worker's
	// TMPDIR (GORACE log_path, named to the worker by RaceLogEnv), with
	// history_size=0, and the worker judges its jobs' races itself (its
	// handler reads what each job added): the coordinator doesn't count
	// them (Outcome.Race stays empty).
	//
	// Verified:
	//   - [race-log-required] A worker started with Spawn.RaceLog whose
	//     directory (and so its race log) can't be made isn't started: the
	//     Executor's Do fails, naming the race log, rather than the worker's
	//     races going uncounted.
	RaceLog bool
	// Ends, if not zero, is when a worker still running is ended by its
	// testing package (its -test.timeout); zero: childTimeout's.
	Ends time.Time
}

// RaceLogEnv names, in a worker started with Spawn.RaceLog, its race
// log's base path: the race runtime appends ".<pid>".
const RaceLogEnv = "DST_EXECUTION_RACELOG"

// RaceLogFile is this worker's race log (Spawn.RaceLog), "" if it has
// none.
func RaceLogFile() string {
	base := os.Getenv(RaceLogEnv)
	if base == "" || !IsWorker() {
		return ""
	}
	return base + "." + strconv.Itoa(os.Getpid())
}

// Workers runs jobs in up to n worker processes (n+1 for a moment, when
// every worker is one a job must avoid). Usage reports, after each job,
// the run's usage of a worker with the worker's own Usage callback.
func Workers(spawn Spawn, n int, budget Budget) Executor {
	return &workers{spawn: spawn, n: max(n, 1), budget: budget, events: make(chan event)}
}

type workers struct {
	spawn  Spawn
	n      int
	budget Budget
	events chan event
	live   []*worker
	looked int // the last Do's queue.looked
	nextID int
	// ready: some worker has said hello, so the test does reach the call.
	ready bool
	// Usage is the last report of every worker that has reported (ended
	// ones too): a caller sums their counters.
	mu    sync.Mutex
	usage map[int]wire.Usage
}

type worker struct {
	id      int
	cmd     *exec.Cmd
	w       *wire.Writer
	jobsW   *os.File
	out     *ring
	hello   bool
	races   int  // the race detector's reports, at its last job's end
	job     *Job // running
	retired bool
	refused bool // its hello was another version's or another call's: killed, its answers dropped
	exited  chan struct{}
	waitErr error
	tmpDir  string    // the worker's TMPDIR, removed when it exits
	ends    time.Time // when its -test.timeout ends it; zero: never
	since   time.Time // when its job was sent, or its hello if later
}

type event struct {
	w   *worker
	m   wire.Msg
	err error // the pipe ended (io.EOF) or broke
}

// UsageOf reports the last usage of every worker the executor started
// (by worker), or nil for an executor without workers.
func UsageOf(e Executor) map[int]wire.Usage {
	w, ok := e.(*workers)
	if !ok {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[int]wire.Usage, len(w.usage))
	for k, v := range w.usage {
		out[k] = v
	}
	return out
}

func (e *workers) start() (*worker, error) {
	jobsR, jobsW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	resR, resW, err := os.Pipe()
	if err != nil {
		jobsR.Close()
		jobsW.Close()
		return nil, err
	}
	e.nextID++
	w := &worker{id: e.nextID, jobsW: jobsW, w: wire.NewWriter(jobsW), out: newRing(64 << 10), exited: make(chan struct{})}
	// A worker gets its own TMPDIR, removed when it exits (remove): the
	// testing package's t.TempDir() cleanups can't survive a worker's
	// os.Exit, so its t.TempDir() directories would leak.
	if d, err := os.MkdirTemp("", "dst-worker"); err == nil {
		w.tmpDir = d
	} else if e.spawn.RaceLog {
		// Race detection's verdict needs the worker's own log: without it
		// the worker's races would go uncounted, silently (REVIEW-B N5).
		jobsR.Close()
		jobsW.Close()
		resR.Close()
		resW.Close()
		return nil, fmt.Errorf("race detection: making the worker's directory for its race log: %w", err)
	}
	if e.spawn.RaceLog {
		base := w.tmpDir + string(os.PathSeparator) + "race"
		w.cmd = command(e.spawn, workerEnv+"=1", RaceLogEnv+"="+base)
		w.cmd.Env = append(w.cmd.Env, raceLogGORACE(base))
	} else {
		w.cmd = command(e.spawn, workerEnv+"=1")
	}
	if d := timeoutOf(w.cmd.Args); d > 0 {
		w.ends = time.Now().Add(d)
	}
	w.cmd.Env = append(w.cmd.Env, workerProcs()...)
	if w.tmpDir != "" {
		w.cmd.Env = append(w.cmd.Env, "TMPDIR="+w.tmpDir)
	}
	if e.budget.Heap > 0 {
		w.cmd.Env = append(w.cmd.Env, workerHeapEnv+"="+strconv.FormatUint(e.budget.Heap, 10))
	}
	w.cmd.Stdout, w.cmd.Stderr = w.out, w.out
	w.cmd.ExtraFiles = []*os.File{jobsR, resW} // fd 3, fd 4
	if err := w.cmd.Start(); err != nil {
		jobsR.Close()
		jobsW.Close()
		resR.Close()
		resW.Close()
		if w.tmpDir != "" {
			os.RemoveAll(w.tmpDir) // no worker ran: nothing will remove it later
		}
		return nil, err
	}
	jobsR.Close()
	resW.Close()
	go func() {
		r := wire.NewReader(resR)
		for {
			m, err := r.Next()
			if err != nil {
				resR.Close()
				if err != io.EOF {
					// Not a message: the worker is alive and may wait for
					// its next job for good. It is no worker of ours.
					w.cmd.Process.Kill()
				}
				w.waitErr = w.cmd.Wait()
				close(w.exited)
				e.events <- event{w: w, err: err}
				return
			}
			e.events <- event{w: w, m: m}
		}
	}()
	e.live = append(e.live, w)
	return w, nil
}

func (e *workers) Do(jobs []Job, out func(Outcome) ([]Job, bool)) error {
	q := newQueue(jobs)
	defer func() { e.looked = q.looked }()
	running := 0
	var failure error
	dispatch := func() error {
		for !q.expire(time.Now()).empty() {
			var idle []*worker
			for _, w := range e.live {
				if w.job == nil && !w.retired {
					idle = append(idle, w)
				}
			}
			active := 0
			for _, w := range e.live {
				if !w.retired {
					active++
				}
			}
			// A fresh job first, ahead of the others (a determinism rerun
			// must not wait for the sweep's end): it runs on a worker that
			// has run no job, so spawn one under n, or retire an idle worker
			// so its replacement — fresh — takes it; with every worker busy,
			// it waits for the first to come free.
			if q.hasFresh() {
				if active < e.n {
					w, err := e.start()
					if err != nil {
						return fmt.Errorf("execution: starting a worker: %w", err)
					}
					j := q.next(func(j Job) bool { return j.Fresh })
					if err := e.send(w, j); err != nil {
						return err
					}
					running++
					continue
				}
				if len(idle) > 0 {
					e.retire(idle[0])
					continue
				}
				return nil // wait for a worker
			}
			assigned := false
			for _, w := range idle {
				if !q.find(func(j Job) bool { return j.Avoid != w.id && !j.Fresh }) {
					continue
				}
				j := q.next(func(j Job) bool { return j.Avoid != w.id && !j.Fresh })
				if err := e.send(w, j); err != nil {
					return err
				}
				running++
				assigned = true
				break
			}
			if assigned {
				continue
			}
			// A new worker: under n, or when every worker is one the
			// next job must avoid (n of them, all avoided: one more).
			allAvoided := len(idle) > 0 && active >= e.n && !q.find(func(j Job) bool {
				for _, w := range e.live {
					if !w.retired && j.Avoid != w.id {
						return true
					}
				}
				return false
			})
			if active < e.n || allAvoided && active < e.n+1 {
				w, err := e.start()
				if err != nil {
					return fmt.Errorf("execution: starting a worker: %w", err)
				}
				j := q.next(func(j Job) bool { return j.Avoid != w.id })
				if err := e.send(w, j); err != nil {
					return err
				}
				running++
				continue
			}
			return nil // wait for a worker
		}
		return nil
	}
	if err := dispatch(); err != nil {
		return err
	}
	for running > 0 {
		ev := <-e.events
		w := ev.w
		if ev.err == nil {
			switch {
			case ev.m.Type == wire.Hello:
				err := wire.CheckHello(ev.m)
				if err == nil && ev.m.Tag != e.spawn.Tag {
					err = fmt.Errorf("execution: a worker for %s reached a different call: it serves %q, this process %q", e.spawn.Test, ev.m.Tag, e.spawn.Tag)
				}
				w.hello, e.ready = true, e.ready || err == nil
				w.since = time.Now()
				if err != nil {
					// Refused: nothing it says is an answer, and it may
					// never say anything. It ends here; so does Do.
					w.refused = true
					w.cmd.Process.Kill()
					if failure == nil {
						failure = err
					}
				}
				continue
			case w.refused:
				continue
			case ev.m.Type != wire.Done || w.job == nil || ev.m.ID != w.job.ID:
				if failure == nil {
					failure = fmt.Errorf("execution: worker %d sent %q (id %d) out of turn", w.id, ev.m.Type, ev.m.ID)
				}
				continue
			}
			j := w.job
			w.job = nil
			running--
			if ev.m.Usage != nil {
				e.mu.Lock()
				if e.usage == nil {
					e.usage = map[int]wire.Usage{}
				}
				e.usage[w.id] = *ev.m.Usage
				e.mu.Unlock()
				if e.budget.spent(*ev.m.Usage) {
					e.retire(w)
				}
			}
			o := Outcome{ID: j.ID, Body: ev.m.Body, Worker: w.id}
			if ev.m.Usage != nil && ev.m.Usage.Races > w.races && !e.spawn.RaceLog { // [worker-races-reported]
				w.races = ev.m.Usage.Races
				o.Race = raceReport(w.out)
			}
			more, stop := out(o)
			q.add(more, stop)
		} else {
			// The worker ended.
			e.remove(w)
			timedOut := !w.ends.IsZero() && (!time.Now().Before(w.ends) || strings.Contains(w.out.since(), "panic: test timed out after"))
			// A worker started so late that its timeout came before its
			// hello, when others had got ready: its job ran out of time,
			// the call is reached.
			late := timedOut && !w.hello && e.ready && !e.spawn.Ends.IsZero()
			if !w.hello && !late && failure == nil {
				if out := w.out.all(); strings.Contains(out, "panic: test timed out after") {
					failure = fmt.Errorf("execution: a worker (%s) hung before it was ready: it reached no sweep before the test's timeout (-test.timeout; a worker is ended a little before it); its goroutines when it was ended:\n%s", e.spawn.Test, tail(out, 16000))
				} else {
					failure = fmt.Errorf("execution: a worker (%s) ended before it was ready (%v):\n%s", e.spawn.Test, w.waitErr, tail(out, 4000))
				}
			}
			if j := w.job; j != nil {
				w.job = nil
				running--
				if w.refused {
					// Its job has no outcome: Do fails.
				} else if w.hello || late {
					h := how(w.waitErr, w.out.since())
					if ev.err != io.EOF {
						h = fmt.Sprintf("the worker sent what is not a message of the protocol (%v), and was killed", ev.err)
					}
					c := &Crash{How: h, Output: w.out.since(), TimedOut: timedOut}
					if w.hello {
						c.Ran = time.Since(w.since)
					}
					more, stop := out(Outcome{ID: j.ID, Worker: w.id, Crash: c})
					q.add(more, stop)
				} else {
					q.add([]Job{*j}, false) // never started: put it back (Do fails below)
				}
			}
		}
		if failure != nil {
			q.clear()
			continue
		}
		if err := dispatch(); err != nil {
			return err
		}
	}
	return failure
}

func (e *workers) send(w *worker, j Job) error {
	w.job = &j
	w.since = time.Now()
	w.out.mark()
	if err := w.w.Send(wire.Msg{Type: wire.Job, ID: j.ID, Body: j.Body}); err != nil {
		// The worker is gone: its reader reports the end, and the job
		// with it.
		return nil
	}
	return nil
}

func (e *workers) retire(w *worker) {
	w.retired = true
	w.w.Send(wire.Msg{Type: wire.Bye})
	w.jobsW.Close()
}

func (e *workers) remove(w *worker) {
	for i, l := range e.live {
		if l == w {
			e.live = append(e.live[:i:i], e.live[i+1:]...)
			break
		}
	}
	w.jobsW.Close()
	// The worker has exited (its Wait returned): remove its TMPDIR, with
	// the t.TempDir() directories its cleanups couldn't (os.Exit).
	if w.tmpDir != "" {
		os.RemoveAll(w.tmpDir)
	}
}

func (e *workers) Close() error {
	for _, w := range e.live {
		if !w.retired {
			e.retire(w)
		}
	}
	// Drain the ends (the readers send them).
	for len(e.live) > 0 {
		ev := <-e.events
		if ev.err != nil {
			e.remove(ev.w)
		}
	}
	return nil
}

// how describes a worker's end: the process state, and the first line
// of a Go fatal error or unrecovered panic in its output.
func how(waitErr error, output string) string {
	s := "exit status 0"
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		s = ee.ProcessState.String()
	} else if waitErr != nil {
		s = waitErr.Error()
	}
	lines := strings.Split(output, "\n")
	for _, prefixes := range [][]string{{"fatal error: ", "panic: ", "SIG"}, {"runtime: "}} {
		for _, line := range lines {
			for _, p := range prefixes {
				if strings.HasPrefix(line, p) {
					return s + ": " + strings.TrimSpace(line)
				}
			}
		}
	}
	return s
}

// ---- the worker side ----

const workerEnv = "DST_EXECUTION_WORKER"

// workerHeapEnv hands a worker its heap budget (bytes).
const workerHeapEnv = "DST_EXECUTION_WORKER_HEAP"

// WorkerHeap is this worker's heap budget in bytes (Budget.Heap), 0 in a
// process that isn't a worker or whose budget has no heap part.
func WorkerHeap() uint64 {
	n, _ := strconv.ParseUint(os.Getenv(workerHeapEnv), 10, 64)
	return n
}

// HeapInUse is the memory the Go runtime holds for live and not yet
// collected objects, goroutine stacks and its own tables: what the
// process has in use, not what it keeps free or has given back. A run's
// heap check compares it before and during the run.
func HeapInUse() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}, {Name: "/memory/classes/heap/free:bytes"}}
	metrics.Read(s)
	for _, x := range s {
		if x.Value.Kind() != metrics.KindUint64 {
			return 0
		}
	}
	t, r, f := s[0].Value.Uint64(), s[1].Value.Uint64(), s[2].Value.Uint64()
	if r+f > t {
		return 0
	}
	return t - r - f
}

// IsWorker reports whether this process is a worker (Serve's).
func IsWorker() bool { return os.Getenv(workerEnv) != "" }

// Serve is a worker's loop: it says hello (with tag, what it serves),
// then answers each job with
// handle until bye or the end of the pipe, reporting after each job the
// worker's usage (usage's Parked, ParkedRuns and Counters; Heap and Jobs
// are filled in here). The caller exits after it.
func Serve(tag string, handle Handler, usage func() wire.Usage) error {
	in, out := os.NewFile(3, "jobs"), os.NewFile(4, "results")
	if in == nil || out == nil {
		return errors.New("execution: Serve outside a worker")
	}
	w := wire.NewWriter(out)
	if err := w.Send(wire.Msg{Type: wire.Hello, V: wire.Version, PID: os.Getpid(), Tag: tag}); err != nil {
		return err
	}
	r := wire.NewReader(in)
	jobs := 0
	for {
		m, err := r.Next()
		if err == io.EOF || err == nil && m.Type == wire.Bye {
			return nil
		}
		if err != nil {
			return err
		}
		if m.Type != wire.Job {
			return fmt.Errorf("execution: the coordinator sent %q", m.Type)
		}
		body := handle(m.Body)
		jobs++
		u := wire.Usage{}
		if usage != nil {
			u = usage()
		}
		u.Jobs, u.Heap, u.Races = jobs, heapBytes(), raceErrors()
		if err := w.Send(wire.Msg{Type: wire.Done, ID: m.ID, Body: body, Usage: &u}); err != nil {
			return err
		}
	}
}

// heapBytes is the memory the Go runtime holds from the OS (heap, and the
// goroutines' stacks: parked ones included), less what it gave back.
func heapBytes() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 || s[1].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s[0].Value.Uint64() - s[1].Value.Uint64()
}

// ---- spawning ----

// Supported reports whether this platform runs workers (pipes passed as
// extra files: not on Windows).
func Supported() bool { return runtime.GOOS != "windows" }

// RunPattern is the -test.run pattern that selects exactly the test (or
// subtest) named name, as t.Name() gives it: each level anchored and
// quoted.
func RunPattern(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	return strings.Join(parts, "/")
}

// command is the test binary rerunning sp.Test with sp.Env and env added,
// and this process's flags but those that select tests, run benchmarks or
// fuzzing, or write profiles and other output files. os.Exit really exits
// in it (-test.paniconexit0=false): under go test the testing package
// would make os.Exit(0) a panic a test could recover from.
//
// In a -race build, the race runtime's wait at exit (atexit_sleep_ms, a
// second by default, for other threads' reports) is cut to 50ms: a worker
// reports its jobs' races as each ends (Outcome.Race), and every Runner's
// workers paid that second at their end (most of dsttest's time under
// -race). GORACE's own settings come after, and win.
func command(sp Spawn, env ...string) *exec.Cmd {
	args := inherited()
	args = append(args, "-test.run="+RunPattern(sp.Test), "-test.count=1", "-test.paniconexit0=false")
	d := childTimeout()
	if !sp.Ends.IsZero() {
		d = max(time.Until(sp.Ends), time.Second)
	}
	if d > 0 {
		args = append(args, "-test.timeout="+d.String())
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(append(os.Environ(), sp.Env...), env...)
	cmd.Env = append(cmd.Env, "GORACE="+strings.TrimSpace("atexit_sleep_ms=50 "+os.Getenv("GORACE")))
	return cmd
}

// raceLogGORACE is the GORACE of a worker with a race log
// (Spawn.RaceLog), replacing command's (os/exec uses the last of a
// duplicated key): history_size=0, which the user's GORACE may raise
// (it comes after, and wins); then the settings the worker's verdict
// relies on, which override the user's ([race-gorace-pinned]):
//
//   - halt_on_error=0: the first report of any kind (most are the
//     simulation's own, which the filter drops) must not end the worker;
//   - suppress_equal_stacks=1 and suppress_equal_addresses=0: the race
//     runtime (TSan) reports an address once per process unless told
//     not to, so a later seed racing on a reused address would pass. It
//     reports a pair of access stacks (the creating go statement's pc
//     included) once per process too; that stays on: a seed's verdict is
//     a function of those stacks, so a pair the filter dropped once is
//     dropped again, and the worker retires after any seed with a race
//     the filter keeps (dsttest's raceRetire), so a kept race never
//     hides a later seed's. Turning it off costs 4.25x on a raft seed
//     (153k reports, the device's own races, every one written and
//     read);
//   - strip_path_prefix is dropped: the filter reads full file paths;
//   - log_path=base, last: the worker reads its reports there.
func raceLogGORACE(base string) string {
	return "GORACE=" + strings.TrimSpace("atexit_sleep_ms=50 history_size=0 "+userGORACE()) +
		" halt_on_error=0 suppress_equal_stacks=1 suppress_equal_addresses=0 log_path=" + base
}

// racePinned are the GORACE keys a race-detection worker sets itself
// (raceLogGORACE): the user's are dropped.
var racePinned = []string{"halt_on_error", "suppress_equal_stacks", "suppress_equal_addresses", "strip_path_prefix", "log_path"}

// userGORACE is the environment's GORACE without the keys race detection
// pins.
func userGORACE() string {
	var keep []string
	for _, f := range strings.Fields(os.Getenv("GORACE")) {
		k, _, _ := strings.Cut(f, "=")
		if !slices.Contains(racePinned, k) {
			keep = append(keep, f)
		}
	}
	return strings.Join(keep, " ")
}

// timeoutOf is the -test.timeout args give (the last one), 0 for none.
func timeoutOf(args []string) time.Duration {
	var d time.Duration
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "-test.timeout="); ok {
			d, _ = time.ParseDuration(v)
		}
	}
	return d
}

// started is when this process began (near enough: the package's init).
var started = time.Now()

// childTimeout is the -test.timeout a child process gets: what is left
// of this process's own, less a margin (a tenth of it, at least a second
// and at most 30), so that a child that hangs is ended by its own
// testing package, with its goroutines' stacks, while this process is
// still there to say which job it was ([hung-worker-is-one-job]). 0, no
// limit, if this process has none.
func childTimeout() time.Duration {
	f := flag.Lookup("test.timeout")
	if f == nil {
		return 0
	}
	total, err := time.ParseDuration(f.Value.String())
	if err != nil || total <= 0 {
		return 0
	}
	left := total - time.Since(started)
	left -= min(max(left/10, time.Second), 30*time.Second)
	return max(left, time.Second)
}

// workerProcs is the GOMAXPROCS a worker gets, as an environment entry
// ([worker-gomaxprocs]): 1, or none when the user chose it (the
// environment's GOMAXPROCS, or -test.cpu, which the worker inherits).
func workerProcs() []string {
	if _, set := os.LookupEnv("GOMAXPROCS"); set {
		return nil
	}
	if f := flag.Lookup("test.cpu"); f != nil && f.Value.String() != "" {
		return nil
	}
	return []string{"GOMAXPROCS=1"}
}

// dropped are the test binary's flags a child doesn't inherit.
var dropped = regexp.MustCompile(`^test\.(run|skip|count|list|bench.*|fuzz.*|.*profile.*|outputdir|trace|coverprofile|testlogfile|gocoverdir|paniconexit0|shuffle|json|v)$`)

// inherited is the flags set on this process's command line, as
// -name=value, but the dropped ones.
func inherited() []string {
	var args []string
	flagVisit(func(name, value string) {
		if !dropped.MatchString(name) {
			args = append(args, "-"+name+"="+value)
		}
	})
	return args
}

// Isolate runs the calling test alone in a process of its own and
// reports true (the caller returns); in that process it reports false
// and the test runs its body. For tests whose runs leave many goroutines
// parked for good: their memory and the time they add to the stall
// watcher's samples don't reach the other tests.
func Isolate(t interface {
	Helper()
	Name() string
	Fatalf(string, ...any)
}) bool {
	t.Helper()
	if os.Getenv(isolateEnv) == t.Name() {
		return false
	}
	cmd := command(Spawn{Test: t.Name()}, isolateEnv+"="+t.Name())
	cmd.Args = append(cmd.Args, "-test.v=true") // for the test's own PASS line
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s in a process of its own: %v\n%s", t.Name(), err, out)
	}
	// Exit status 0 isn't enough: a process that matched no test, or
	// whose test skipped, exits 0 too.
	if !passed(out, t.Name()) {
		t.Fatalf("%s in a process of its own exited 0 without passing (no \"--- PASS: %s\" line: no test matched, or it skipped):\n%s", t.Name(), t.Name(), out)
	}
	return true
}

// passed reports whether out, a test binary's -test.v output, has test's
// own PASS line.
func passed(out []byte, test string) bool {
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--- PASS: "+test+" (") {
			return true
		}
	}
	return false
}

const isolateEnv = "DST_EXECUTION_ISOLATED"

// ---- output ----

// raceReport is what the worker printed during its job, once the race
// detector's report is in it. The worker counted the race before it
// answered, but its output comes down another pipe, copied by another
// goroutine: the answer can get here first. So wait for the report (it
// was written before the answer was), and if it doesn't come, say so: a
// race the worker counted is never dropped for want of its text.
func raceReport(out *ring) string {
	const marker = "WARNING: DATA RACE"
	for wait := time.Duration(0); wait < raceReportWait; wait += time.Millisecond {
		if s := out.since(); strings.Contains(s, marker) {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	return "(the race detector reported a " + marker[len("WARNING: "):] + " in this job; its report hadn't reached the test's process " + raceReportWait.String() + " later)\n" + out.since()
}

// raceReportWait is how long raceReport waits for the report's text.
var raceReportWait = 10 * time.Second

// ring keeps the last n bytes written, and where the current job began.
type ring struct {
	mu    sync.Mutex
	buf   []byte
	n     int
	total int64 // bytes ever written
	at    int64 // total at mark
}

func newRing(n int) *ring { return &ring{n: n} }

func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.n {
		r.buf = append(r.buf[:0:0], r.buf[len(r.buf)-r.n:]...)
	}
	r.total += int64(len(p))
	return len(p), nil
}

func (r *ring) mark() {
	r.mu.Lock()
	r.at = r.total
	r.mu.Unlock()
}

// since is what was written since the mark (what the ring still holds).
func (r *ring) since() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := min(int64(len(r.buf)), r.total-r.at)
	return string(r.buf[int64(len(r.buf))-k:])
}

func (r *ring) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func flagVisit(fn func(name, value string)) {
	flag.Visit(func(f *flag.Flag) { fn(f.Name, f.Value.String()) })
}
