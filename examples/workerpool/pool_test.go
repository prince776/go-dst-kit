package workerpool

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit"
	"github.com/prince776/go-dst-kit/sim"
)

var epoch = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

// simExecutor is the simulated executor: starting a job schedules its
// completion at a seeded time, failing with a seeded probability.
type simExecutor struct {
	loop     *sim.Loop
	rng      *sim.Rand
	failProb float64
	pool     *Pool
	starts   map[JobID][]time.Duration // when each attempt started
	onEvent  func()                    // law checks after every event
}

func (e *simExecutor) Start(j Job) {
	e.starts[j.ID] = append(e.starts[j.ID], e.loop.Now())
	d := e.rng.Exp(time.Millisecond, 40*time.Millisecond)
	fail := e.rng.Chance(e.failProb)
	e.loop.After(d, func() {
		var err error
		if fail {
			err = fmt.Errorf("attempt %d of job %d failed", j.Attempt+1, j.ID)
		}
		e.pool.Complete(j.ID, []byte(fmt.Sprint(j.ID)), err, e.loop.Clock(epoch).Now())
		e.loop.Trace("complete", uint64(j.ID), uint64(j.Attempt))
		e.onEvent()
		// A stray duplicate report now and then.
		if e.rng.Chance(0.05) {
			e.loop.After(e.rng.Duration(0, 10*time.Millisecond), func() {
				e.pool.Complete(j.ID, []byte("dup"), nil, e.loop.Clock(epoch).Now())
				e.onEvent()
			})
		}
	})
}

// simulate runs one seed: a producer submitting bursts against a pool, a
// seeded executor, and the pool's laws checked after every event.
func simulate(seed uint64) dstkit.Outcome {
	r := sim.NewRand(seed)
	cfg := Config{
		Workers:     r.Range(1, 8),
		MaxAttempts: r.Range(1, 4),
		Backoff:     func(n int) time.Duration { return time.Duration(n) * 20 * time.Millisecond },
	}
	cfg.Capacity = cfg.Workers + r.Range(0, 20)
	slowConsumer := r.Bool() // results are collected only now and then
	loop := sim.NewLoop()
	exec := &simExecutor{loop: loop, rng: r.Fork(), failProb: float64(r.Range(0, 50)) / 100, starts: map[JobID][]time.Duration{}}
	p := New(cfg, exec)
	exec.pool = p
	out := dstkit.Outcome{Seed: seed}
	fail := func(format string, args ...any) {
		if out.Err == nil {
			out.Err = fmt.Errorf("t=%v: "+format, append([]any{loop.Now()}, args...)...)
		}
	}
	accepted := map[JobID]bool{}
	consumer := r.Fork()
	var backlog []JobID // the producer's jobs, blocked until the pool has room
	var pump func()
	results := map[JobID]Result{}
	exec.onEvent = func() {
		// [never-over-limit]
		if p.Running() > cfg.Workers {
			fail("%d running, limit %d", p.Running(), cfg.Workers)
		}
		// [work-conserving]
		if p.Running() < cfg.Workers && p.Queued() > 0 {
			fail("a free slot with %d jobs queued", p.Queued())
		}
		// [capacity-bounds-everything], counted by the harness, not the pool:
		// accepted minus collected.
		if n := len(accepted) - len(results); n > cfg.Capacity {
			fail("%d accepted and not collected, capacity %d", n, cfg.Capacity)
		}
		if slowConsumer && !p.Idle() && !consumer.Chance(0.2) {
			return
		}
		for _, res := range p.TakeResults() {
			// [every-job-ends-once]
			if _, dup := results[res.ID]; dup {
				fail("job %d ended twice", res.ID)
			}
			results[res.ID] = res
			if res.Err != nil {
				out.Coverage.Hit("job.gave_up")
			} else if res.Attempts > 1 {
				out.Coverage.Hit("job.succeeded_after_retry")
			}
		}
	}
	// The producer: bursts of jobs. Like a goroutine blocked in Submit, it
	// waits while the pool is full, and continues after any event frees room.
	next := JobID(1)
	pump = func() {
		for len(backlog) > 0 && p.CanAccept() {
			id := backlog[0]
			backlog = backlog[1:]
			p.Submit(Job{ID: id})
			accepted[id] = true
			loop.Trace("submit", uint64(id))
		}
		if len(backlog) > 0 {
			out.Coverage.Hit("producer.blocked")
		}
	}
	events := exec.onEvent
	exec.onEvent = func() { events(); pump() }
	for b := range 30 {
		loop.At(time.Duration(b)*30*time.Millisecond, func() {
			for range r.Range(1, 15) {
				backlog = append(backlog, next)
				next++
			}
			exec.onEvent()
		})
	}
	// The driver's clock.
	var tick func()
	tick = func() {
		p.Tick(loop.Clock(epoch).Now())
		exec.onEvent()
		if !p.Idle() || len(backlog) > 0 || loop.Now() < time.Second {
			loop.After(5*time.Millisecond, tick)
		}
	}
	loop.After(5*time.Millisecond, tick)
	loop.RunUntil(time.Hour, func() bool { return out.Err != nil })

	if out.Err == nil && len(backlog) > 0 {
		fail("%d jobs never accepted", len(backlog))
	}
	if out.Err == nil {
		for id := range accepted {
			res, ok := results[id]
			if !ok {
				fail("accepted job %d never ended", id)
				continue
			}
			starts := exec.starts[id]
			// [bounded-attempts]
			if len(starts) > cfg.MaxAttempts || res.Attempts != len(starts) {
				fail("job %d started %d times, result says %d, max %d", id, len(starts), res.Attempts, cfg.MaxAttempts)
			}
			for i := 1; i < len(starts); i++ {
				if starts[i]-starts[i-1] < cfg.Backoff(i) {
					fail("job %d attempt %d started %v after the previous one, backoff %v", id, i+1, starts[i]-starts[i-1], cfg.Backoff(i))
				}
			}
		}
		for id := range results {
			if !accepted[id] {
				fail("a result for job %d, which was never submitted", id)
			}
		}
	}
	out.Fingerprint, out.Checkpoints = loop.Fingerprint(), loop.Checkpoints()
	out.Steps, out.SimTime = loop.Steps(), loop.Now()
	return out
}

// Verifies: [never-over-limit], [work-conserving], [every-job-ends-once], [bounded-attempts], [capacity-bounds-everything], [stray-completions-ignored]
func TestSimulation(t *testing.T) {
	rep := dstkit.Sweep(simulate, dstkit.SweepOptions{Start: 1, Count: 500, CheckDeterminism: true})
	for _, o := range rep.Failed {
		t.Errorf("seed %d: %v", o.Seed, o.Err)
	}
	for _, d := range rep.Nondeterministic {
		t.Error(d)
	}
	for _, site := range []string{"job.gave_up", "job.succeeded_after_retry", "producer.blocked"} {
		if rep.Coverage.Count(site) == 0 {
			t.Errorf("no seed reached %s", site)
		}
	}
}

type countExec struct{ started []Job }

func (c *countExec) Start(j Job) { c.started = append(c.started, j) }

func TestLaw_SubmitNeedsRoom(t *testing.T) {
	exec := &countExec{}
	p := New(Config{Workers: 1, Capacity: 3}, exec)
	for i := range 3 {
		p.Submit(Job{ID: JobID(i + 1)}) // one running, two queued
	}
	if p.CanAccept() {
		t.Fatal("CanAccept with 3 of 3 in flight")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("Submit to a full pool didn't panic")
			}
		}()
		p.Submit(Job{ID: 4})
	}()
	if p.Queued() != 2 || p.Running() != 1 || len(exec.started) != 1 {
		t.Fatalf("queued %d running %d started %d after a refused submit", p.Queued(), p.Running(), len(exec.started))
	}
	// Collecting a result frees its capacity.
	p.Complete(1, nil, nil, epoch)
	if p.CanAccept() {
		t.Fatal("an untaken result should still count")
	}
	p.TakeResults()
	if !p.CanAccept() {
		t.Fatal("taking the result didn't free capacity")
	}
}

func TestLaw_StrayCompletionsIgnored(t *testing.T) {
	exec := &countExec{}
	p := New(Config{Workers: 1, Capacity: 1, MaxAttempts: 2}, exec)
	p.Submit(Job{ID: 1})
	p.Complete(99, nil, nil, epoch) // never submitted
	p.Complete(1, []byte("ok"), nil, epoch)
	p.Complete(1, []byte("again"), nil, epoch) // duplicate
	res := p.TakeResults()
	if len(res) != 1 || string(res[0].Value) != "ok" || !p.Idle() {
		t.Fatalf("results %+v, idle %v", res, p.Idle())
	}
}

func TestLaw_RealParallelism(t *testing.T) {
	const n = 8
	var inside, peak atomic.Int32
	release := make(chan struct{})
	e := NewGoExecutor(n, func(Job) ([]byte, error) {
		v := inside.Add(1)
		for {
			p := peak.Load()
			if v <= p || peak.CompareAndSwap(p, v) {
				break
			}
		}
		<-release
		inside.Add(-1)
		return nil, nil
	})
	defer e.Close()
	for i := range n {
		e.Start(Job{ID: JobID(i)})
	}
	deadline := time.After(5 * time.Second)
	for peak.Load() < n {
		select {
		case <-deadline:
			t.Fatalf("only %d of %d jobs ran at once", peak.Load(), n)
		case <-time.After(time.Millisecond):
		}
	}
	close(release)
	for range n {
		<-e.Done()
	}
}

func TestLaw_SubmitBlocksUntilAccepted(t *testing.T) {
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := Start(ctx, Config{Workers: 1, Capacity: 1}, func(Job) ([]byte, error) {
		<-release
		return nil, nil
	}, time.Millisecond)
	if err := r.Submit(ctx, Job{ID: 1}); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if err := r.Submit(short, Job{ID: 2}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Submit to a full pool = %v, want it to block until the deadline", err)
	}
	accepted := make(chan error, 1)
	go func() { accepted <- r.Submit(ctx, Job{ID: 2}) }()
	close(release)
	if res := <-r.Results(); res.ID != 1 {
		t.Fatalf("first result %+v", res)
	}
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Submit still blocked after the pool freed room")
	}
}

func TestLaw_RunProcessesEverything(t *testing.T) {
	const workers, jobs = 8, 500
	var mu sync.Mutex
	tries := map[JobID]int{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := Start(ctx, Config{Workers: workers, Capacity: 16, MaxAttempts: 3,
		Backoff: func(int) time.Duration { return time.Millisecond }},
		func(j Job) ([]byte, error) {
			mu.Lock()
			tries[j.ID]++
			first := tries[j.ID] == 1
			mu.Unlock()
			if first && j.ID%3 == 0 {
				return nil, errors.New("flaky")
			}
			return []byte("done"), nil
		}, time.Millisecond)
	go func() {
		for i := range jobs {
			if err := r.Submit(ctx, Job{ID: JobID(i + 1)}); err != nil {
				return
			}
		}
	}()
	seen := map[JobID]bool{}
	timeout := time.After(20 * time.Second)
	for len(seen) < jobs {
		select {
		case res := <-r.Results():
			if seen[res.ID] || res.Err != nil {
				t.Fatalf("result %+v (seen before: %v)", res, seen[res.ID])
			}
			seen[res.ID] = true
		case <-timeout:
			t.Fatalf("only %d of %d results", len(seen), jobs)
		}
	}
}
