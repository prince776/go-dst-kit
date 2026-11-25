package workerpool

import (
	"context"
	"errors"
	"time"
)

// ErrClosed is returned by Runner.Submit after the runner has stopped.
var ErrClosed = errors.New("workerpool: runner stopped")

// Completion is one attempt's outcome, reported by an executor.
type Completion struct {
	ID    JobID
	Value []byte
	Err   error
}

// GoExecutor runs jobs on a fixed set of goroutines. Pair it with a pool
// whose Workers equals the executor's workers: the pool never starts more
// jobs than that, so Start never blocks.
//
// This is the only concurrent code in the package besides Runner's loop,
// and it holds no pool state: each goroutine computes and reports.
//
// Verified:
//   - [real-parallelism] With n workers, n jobs run their work at the same
//     time.
type GoExecutor struct {
	work chan Job
	done chan Completion
}

// NewGoExecutor starts workers goroutines that run process. Completions
// arrive on Done. Close stops the goroutines.
func NewGoExecutor(workers int, process func(Job) ([]byte, error)) *GoExecutor {
	e := &GoExecutor{work: make(chan Job, workers), done: make(chan Completion, workers)}
	for range workers {
		go func() {
			for j := range e.work {
				v, err := process(j)
				e.done <- Completion{ID: j.ID, Value: v, Err: err}
			}
		}()
	}
	return e
}

// Start hands j to a worker goroutine.
func (e *GoExecutor) Start(j Job) { e.work <- j }

// Done delivers completions.
func (e *GoExecutor) Done() <-chan Completion { return e.done }

// Close stops the workers once they finish their current jobs.
func (e *GoExecutor) Close() { close(e.work) }

// Runner is the production pool: the state machine, an executor of real
// goroutines, and the one goroutine that owns the pool. Its API is ordinary
// blocking Go.
//
// Verified:
//   - [submit-blocks-until-accepted] Submit blocks while the pool is at
//     Capacity. It returns nil once the job is accepted, or ctx's error if ctx
//     ends first.
//   - [run-processes-everything] Every submitted job is processed and its
//     Result delivered on Results, with real goroutines doing the work.
type Runner struct {
	in      chan Job
	out     chan Result
	stopped chan struct{}
}

// Start runs a pool with cfg.Workers goroutines running process, until ctx
// ends. Results must be read: undelivered results count against Capacity,
// so a consumer that stops reading eventually blocks producers too.
func Start(ctx context.Context, cfg Config, process func(Job) ([]byte, error), tick time.Duration) *Runner {
	exec := NewGoExecutor(cfg.Workers, process)
	p := New(cfg, exec)
	r := &Runner{in: make(chan Job), out: make(chan Result), stopped: make(chan struct{})}
	go r.loop(ctx, p, exec, tick)
	return r
}

// Submit hands j to the pool, blocking while it is full.
func (r *Runner) Submit(ctx context.Context, j Job) error {
	select {
	case r.in <- j:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.stopped:
		return ErrClosed
	}
}

// Results delivers each job's final Result.
func (r *Runner) Results() <-chan Result { return r.out }

func (r *Runner) loop(ctx context.Context, p *Pool, exec *GoExecutor, tick time.Duration) {
	defer close(r.stopped)
	defer exec.Close()
	t := time.NewTicker(tick)
	defer t.Stop()
	var pending []Result // taken from the pool, not yet delivered
	for {
		// The ordinary Go idiom for backpressure: a nil channel disables
		// its case, so Submit callers block while the pool is full.
		in := r.in
		if !p.CanAccept() {
			in = nil
		}
		var out chan<- Result
		var next Result
		if len(pending) > 0 {
			out, next = r.out, pending[0]
		}
		select {
		case <-ctx.Done():
			return
		case j := <-in:
			p.Submit(j)
		case c := <-exec.Done():
			p.Complete(c.ID, c.Value, c.Err, time.Now())
		case now := <-t.C:
			p.Tick(now)
		case out <- next:
			pending = pending[1:]
		}
		// Take more results only once these are delivered, so untaken
		// results keep counting against Capacity.
		if len(pending) == 0 {
			pending = p.TakeResults()
		}
	}
}
