package workerpool

import (
	"context"
	"time"
)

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
// This is the only concurrent code in the package, and it holds no pool
// state: each goroutine computes and reports.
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

// Run is the production driver: the one goroutine that owns p. It submits
// jobs from in (holding one back while the queue is full), applies
// completions, ticks every tick, and sends results to out, until ctx is
// done.
//
// Verified:
//   - [run-processes-everything] Every job sent to in is processed and its
//     Result delivered on out, with real goroutines doing the work.
func Run(ctx context.Context, p *Pool, in <-chan Job, done <-chan Completion, tick time.Duration, out chan<- Result) {
	t := time.NewTicker(tick)
	defer t.Stop()
	var pending []Result
	var held *Job
	for {
		var outc chan<- Result
		var next Result
		if len(pending) > 0 {
			outc, next = out, pending[0]
		}
		inc := in
		if held != nil {
			inc = nil // don't take more until the held job fits
		}
		select {
		case <-ctx.Done():
			return
		case j, ok := <-inc:
			if !ok {
				in = nil
				continue
			}
			if err := p.Submit(j); err == ErrFull {
				held = &j
			}
		case c := <-done:
			p.Complete(c.ID, c.Value, c.Err, time.Now())
		case now := <-t.C:
			p.Tick(now)
		case outc <- next:
			pending = pending[1:]
		}
		if held != nil && p.Submit(*held) == nil {
			held = nil
		}
		pending = append(pending, p.TakeResults()...)
	}
}
