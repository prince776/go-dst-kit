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
//   - A full queue is an answer (ErrFull), not a blocked send, so the pool
//     can't deadlock on its own channels.
//
// Only one goroutine may call a Pool's methods (Run does that in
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
//   - [full-is-explicit] Submit never blocks. With QueueLimit jobs waiting it
//     returns ErrFull and accepts nothing.
//   - [stray-completions-ignored] A completion for a job that isn't running
//     (a duplicate or late report) changes nothing.
//
// Children: Pool, Config, Executor, GoExecutor, Run
// Depends on: none
package workerpool

import (
	"errors"
	"fmt"
	"time"
)

// ErrFull is returned by Submit when the queue is at its limit.
var ErrFull = errors.New("workerpool: queue full")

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
	Workers     int // jobs running at once; must be > 0
	QueueLimit  int // jobs waiting to start (not counting retries); 0 means unlimited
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
	if cfg.Workers <= 0 {
		panic(fmt.Sprintf("workerpool: Workers = %d, must be > 0", cfg.Workers))
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 1
	}
	return &Pool{cfg: cfg, exec: exec, running: map[JobID]Job{}}
}

// Submit queues a job. It never blocks: if QueueLimit jobs are already
// waiting it returns ErrFull, and the caller decides what to do (back off,
// shed load).
func (p *Pool) Submit(j Job) error {
	if p.cfg.QueueLimit > 0 && len(p.queue) >= p.cfg.QueueLimit {
		return ErrFull
	}
	j.Attempt = 0
	p.queue = append(p.queue, j)
	p.dispatch()
	return nil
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

// TakeResults returns the results produced since the last call.
func (p *Pool) TakeResults() []Result {
	r := p.results
	p.results = nil
	return r
}

// Running, Queued and Retrying count jobs in each state.
func (p *Pool) Running() int  { return len(p.running) }
func (p *Pool) Queued() int   { return len(p.queue) }
func (p *Pool) Retrying() int { return len(p.retries) }

// Idle reports whether no job is queued, running or waiting to retry.
func (p *Pool) Idle() bool { return len(p.queue) == 0 && len(p.running) == 0 && len(p.retries) == 0 }
