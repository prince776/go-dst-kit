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
		QueueLimit:  r.Range(0, 20),
		MaxAttempts: r.Range(1, 4),
		Backoff:     func(n int) time.Duration { return time.Duration(n) * 20 * time.Millisecond },
	}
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
	// The producer: bursts of jobs; ErrFull is counted, not retried.
	next := JobID(1)
	for b := range 30 {
		loop.At(time.Duration(b)*30*time.Millisecond, func() {
			for range r.Range(1, 15) {
				id := next
				next++
				if err := p.Submit(Job{ID: id}); errors.Is(err, ErrFull) {
					out.Coverage.Hit("submit.full")
				} else {
					accepted[id] = true
				}
				loop.Trace("submit", uint64(id))
				exec.onEvent()
			}
		})
	}
	// The driver's clock.
	var tick func()
	tick = func() {
		p.Tick(loop.Clock(epoch).Now())
		exec.onEvent()
		if !p.Idle() || loop.Now() < time.Second {
			loop.After(5*time.Millisecond, tick)
		}
	}
	loop.After(5*time.Millisecond, tick)
	loop.RunUntil(time.Hour, func() bool { return out.Err != nil })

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
				fail("a result for job %d, which was rejected", id)
			}
		}
	}
	out.Fingerprint, out.Checkpoints = loop.Fingerprint(), loop.Checkpoints()
	out.Steps, out.SimTime = loop.Steps(), loop.Now()
	return out
}

// Verifies: [never-over-limit], [work-conserving], [every-job-ends-once], [bounded-attempts], [stray-completions-ignored]
func TestSimulation(t *testing.T) {
	rep := dstkit.Sweep(simulate, dstkit.SweepOptions{Start: 1, Count: 500, CheckDeterminism: true})
	for _, o := range rep.Failed {
		t.Errorf("seed %d: %v", o.Seed, o.Err)
	}
	for _, d := range rep.Nondeterministic {
		t.Error(d)
	}
	for _, site := range []string{"job.gave_up", "job.succeeded_after_retry", "submit.full"} {
		if rep.Coverage.Count(site) == 0 {
			t.Errorf("no seed reached %s", site)
		}
	}
}

type countExec struct{ started []Job }

func (c *countExec) Start(j Job) { c.started = append(c.started, j) }

func TestLaw_FullIsExplicit(t *testing.T) {
	exec := &countExec{}
	p := New(Config{Workers: 1, QueueLimit: 2}, exec)
	for i := range 3 {
		if err := p.Submit(Job{ID: JobID(i + 1)}); err != nil {
			t.Fatalf("job %d: %v", i+1, err) // one running, two queued
		}
	}
	if err := p.Submit(Job{ID: 4}); !errors.Is(err, ErrFull) {
		t.Fatalf("fourth Submit = %v, want ErrFull", err)
	}
	if p.Queued() != 2 || p.Running() != 1 {
		t.Fatalf("queued %d running %d after a rejected submit", p.Queued(), p.Running())
	}
}

func TestLaw_StrayCompletionsIgnored(t *testing.T) {
	exec := &countExec{}
	p := New(Config{Workers: 1, MaxAttempts: 2}, exec)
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

func TestLaw_RunProcessesEverything(t *testing.T) {
	const workers, jobs = 8, 500
	var mu sync.Mutex
	tries := map[JobID]int{}
	e := NewGoExecutor(workers, func(j Job) ([]byte, error) {
		mu.Lock()
		tries[j.ID]++
		first := tries[j.ID] == 1
		mu.Unlock()
		if first && j.ID%3 == 0 {
			return nil, errors.New("flaky")
		}
		return []byte("done"), nil
	})
	defer e.Close()
	p := New(Config{Workers: workers, QueueLimit: 16, MaxAttempts: 3,
		Backoff: func(int) time.Duration { return time.Millisecond }}, e)
	in := make(chan Job)
	out := make(chan Result)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Run(ctx, p, in, e.Done(), time.Millisecond, out)
	go func() {
		for i := range jobs {
			in <- Job{ID: JobID(i + 1)}
		}
	}()
	seen := map[JobID]bool{}
	timeout := time.After(20 * time.Second)
	for len(seen) < jobs {
		select {
		case r := <-out:
			if seen[r.ID] || r.Err != nil {
				t.Fatalf("result %+v (seen before: %v)", r, seen[r.ID])
			}
			seen[r.ID] = true
		case <-timeout:
			t.Fatalf("only %d of %d results", len(seen), jobs)
		}
	}
}
