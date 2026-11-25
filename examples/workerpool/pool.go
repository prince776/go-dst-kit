// Package workerpool is a producer-consumer worker pool written as a state
// machine, so it can be simulated deterministically. It is the worked
// example in docs/goroutines-to-state-machines.md.
//
// The usual Go pool starts N goroutines that read jobs from a channel,
// sleep between retries and send results to another channel. There, the Go
// scheduler and the clock decide which worker takes which job, when work
// finishes and which blocked send wins, so no test can replay an
// interleaving. Here:
//
//   - A worker is a slot (Config.Workers of them), not a goroutine.
//   - Running a job is an effect: Pool asks its Executor to Start it, and
//     its completion is an input (Complete). In production the executor
//     runs jobs on real goroutines (GoExecutor), so the work is as parallel
//     as before. In a simulation the completion is a scheduled event, so a
//     seed decides durations, failures and the order jobs finish in.
//   - Waiting is data: a retry is a record with a due time, released by
//     Tick. Nothing sleeps.
//   - One bound covers everything, as in TigerBeetle: Capacity limits jobs
//     accepted and not yet collected (queued, running, waiting to retry, or
//     finished with the result not yet taken). A retry was counted when its
//     job was accepted, so nothing inside the pool can overflow, and a full
//     pool is a precondition the caller checks (CanAccept), not an error.
//
// Callers don't see any of this: Runner gives them a blocking
// Submit(ctx, job), like sending on a channel.
//
// Only one goroutine may call a Pool's methods (Runner does that in
// production). Workers never touch pool state: they compute and return.
//
// Verified:
//   - [never-over-limit] At most Workers jobs are running at any time.
//   - [work-conserving] After any call returns, a free slot means the queue
//     is empty: queued work never waits for an idle worker.
//   - [every-job-ends-once] Every accepted job ends in exactly one Result,
//     once it succeeds or runs out of attempts.
//   - [bounded-attempts] A job is started at most MaxAttempts times. A
//     failed attempt is retried no sooner than Backoff(attempt) later.
//   - [capacity-bounds-everything] Jobs accepted and not yet collected never
//     exceed Capacity. That counts queued, running and retrying jobs and
//     untaken results.
//   - [submit-needs-room] Submit panics, changing nothing, when CanAccept is
//     false. Overflow is a caller bug, as in TigerBeetle, not a state to
//     handle.
//   - [stray-completions-ignored] A completion for a job that isn't running
//     (a duplicate or late report) changes nothing.
//
// Children: Pool, Config, Executor, GoExecutor, Runner
// Depends on: none
package workerpool

import (
	"fmt"
	"time"
)

// JobID identifies a job. IDs must be unique among jobs in the pool.
type JobID uint64

// Job is a unit of work.
type Job struct {
	ID      JobID
	Payload []byte
	// Attempt is how many times the job has been started before (0 on the
	// first run). Set by the pool.
	Attempt int
}

// Result is a job's final outcome.
type Result struct {
	ID       JobID
	Value    []byte
	Err      error // the last attempt's error, nil on success
	Attempts int
}

// Executor runs jobs' work somewhere else. Start must not block; the
// outcome is reported later through Pool.Complete.
type Executor interface {
	Start(j Job)
}

// Config sizes the pool.
type Config struct {
	Workers int // jobs running at once; must be > 0
	// Capacity is how many jobs may be accepted and not yet collected; it
	// must be at least Workers.
	Capacity    int
	MaxAttempts int // tries per job; 0 means 1
	// Backoff is the delay before attempt n+1 after attempt n failed. Nil
	// means no delay.
	Backoff func(attempt int) time.Duration
}

type retry struct {
	job Job
	at  time.Time
}

// Pool is the state machine. It is not safe for concurrent use.
type Pool struct {
	cfg     Config
	exec    Executor
	queue   []Job
	running map[JobID]Job
	retries []retry
	results []Result
}

// New returns an empty pool that starts jobs on exec.
func New(cfg Config, exec Executor) *Pool {
	if cfg.Workers <= 0 || cfg.Capacity < cfg.Workers {
		panic(fmt.Sprintf("workerpool: Workers = %d, Capacity = %d; need 0 < Workers <= Capacity", cfg.Workers, cfg.Capacity))
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 1
	}
	return &Pool{cfg: cfg, exec: exec, running: map[JobID]Job{}}
}

// CanAccept reports whether Submit may be called.
func (p *Pool) CanAccept() bool { return p.InFlight() < p.cfg.Capacity }

// Submit accepts a job. The caller must check CanAccept first: submitting
// to a full pool is a bug, and Submit panics.
func (p *Pool) Submit(j Job) {
	if !p.CanAccept() {
		panic(fmt.Sprintf("workerpool: Submit(%d) with %d of %d in flight; check CanAccept", j.ID, p.InFlight(), p.cfg.Capacity))
	}
	j.Attempt = 0
	p.queue = append(p.queue, j)
	p.dispatch()
	p.assert()
}

// Complete reports that a running job's attempt finished. A failed attempt
// is retried after the backoff if attempts remain; otherwise the job ends
// with a Result.
func (p *Pool) Complete(id JobID, value []byte, err error, now time.Time) {
	j, ok := p.running[id]
	if !ok {
		return // not running: a duplicate or late report
	}
	delete(p.running, id)
	attempts := j.Attempt + 1
	if err != nil && attempts < p.cfg.MaxAttempts {
		j.Attempt = attempts
		var d time.Duration
		if p.cfg.Backoff != nil {
			d = p.cfg.Backoff(attempts)
		}
		p.retries = append(p.retries, retry{job: j, at: now.Add(d)})
	} else {
		p.results = append(p.results, Result{ID: id, Value: value, Err: err, Attempts: attempts})
	}
	p.dispatch()
	p.assert()
}

// Tick tells the pool the time. Retries whose backoff has passed rejoin
// the queue, behind the jobs already waiting.
func (p *Pool) Tick(now time.Time) {
	keep := p.retries[:0]
	for _, r := range p.retries {
		if now.Before(r.at) {
			keep = append(keep, r)
		} else {
			p.queue = append(p.queue, r.job)
		}
	}
	p.retries = keep
	p.dispatch()
	p.assert()
}

// dispatch fills free slots from the queue, oldest first.
func (p *Pool) dispatch() {
	for len(p.running) < p.cfg.Workers && len(p.queue) > 0 {
		j := p.queue[0]
		p.queue = p.queue[1:]
		p.running[j.ID] = j
		p.exec.Start(j)
	}
}

// assert checks the pool's invariants after every change (TigerStyle: the
// checks stay on in production; they cost a few comparisons).
func (p *Pool) assert() {
	if p.InFlight() > p.cfg.Capacity || len(p.running) > p.cfg.Workers {
		panic(fmt.Sprintf("workerpool: %d in flight (capacity %d), %d running (workers %d)", p.InFlight(), p.cfg.Capacity, len(p.running), p.cfg.Workers))
	}
}

// TakeResults returns the results produced since the last call, which
// frees their capacity.
func (p *Pool) TakeResults() []Result {
	r := p.results
	p.results = nil
	return r
}

// Running, Queued and Retrying count jobs in each state.
func (p *Pool) Running() int  { return len(p.running) }
func (p *Pool) Queued() int   { return len(p.queue) }
func (p *Pool) Retrying() int { return len(p.retries) }

// InFlight counts jobs accepted and not yet collected.
func (p *Pool) InFlight() int {
	return len(p.queue) + len(p.running) + len(p.retries) + len(p.results)
}

// Idle reports whether nothing is in flight.
func (p *Pool) Idle() bool { return p.InFlight() == 0 }
