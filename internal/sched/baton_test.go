package sched

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Verifies: [stall-counts-from-the-baton]
// Fails if: the stall watcher samples a goroutine waiting in the
// scheduler's own wait for the baton (a goroutine handed the baton that
// the OS hasn't run yet) as the holder; or the watchdog times a step from
// the handoff, failing a goroutine that hasn't taken the baton; or, the
// negative cases, a goroutine that took the baton and blocks outside the
// World isn't sampled as blocked, or the watchdog doesn't fail one that
// holds the baton past it.
func TestStallCountsFromTheBaton(t *testing.T) {
	// A goroutine waiting for the baton: never the holder sampled.
	s := New(Options{Seed: 1, StallWarn: -1})
	m := s.NewMachine("m")
	waiting := s.Spawn(m, "waiting", func() {})
	time.Sleep(50 * time.Millisecond) // let it reach its wait
	if sm := s.sampleHolder(); sm.found {
		t.Fatalf("a goroutine waiting for the baton was sampled as the holder: %s at %s", sm.what, sm.site)
	}
	// The watchdog doesn't time a handoff not yet taken (odd), and does
	// time one taken (even).
	s.opts.Watchdog = 100 * time.Millisecond
	// Wall time alone, as where there's no CPU reading: this test is of
	// when the watchdog's clock starts ([watchdog-counts-cpu] has its own).
	cpuNow = func() (time.Duration, bool) { return 0, false }
	defer func() { cpuNow = processCPU }()
	stop := make(chan struct{})
	go s.watch(stop)
	s.running.Store(waiting)
	s.stepGen.Store(1)
	time.Sleep(4 * s.opts.Watchdog)
	if err := s.Err(); err != nil {
		close(stop)
		t.Fatalf("the watchdog failed a goroutine that hadn't taken the baton: %v", err)
	}
	s.stepGen.Store(2) // taken
	time.Sleep(4 * s.opts.Watchdog)
	close(stop)
	if s.Err() == nil {
		t.Fatal("the watchdog didn't fail a step holding the baton past it")
	}
	s.running.Store(nil)
	s.Shutdown()

	// Negative: a goroutine that took the baton and blocks outside the
	// World is sampled as blocked.
	s = New(Options{Seed: 1, StallWarn: -1, Watchdog: time.Minute})
	m = s.NewMachine("m")
	// (Its wait is a method of another package's: a function of this one,
	// the test's closure, would read as the scheduler's own code.)
	var block sync.WaitGroup
	block.Add(1)
	task := s.Spawn(m, "blocked", block.Wait)
	ran := make(chan error, 1)
	go func() { ran <- s.Run(task.Done) }()
	var sm sample
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if sm = s.sampleHolder(); sm.found {
			break
		}
	}
	block.Done()
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	s.Shutdown()
	if !sm.found || !sm.blocked || sm.what != "lock or WaitGroup" {
		t.Fatalf("a goroutine blocked on a raw WaitGroup while holding the baton: sampled %+v", sm)
	}
}

// Verifies: [stall-warns-blocked]
// Fails if: the watcher spends a step's one look on an empty first
// sample — the holder took the baton and the OS hasn't run it past the
// scheduler's own resume path yet (a loaded machine) — and never warns a
// holder blocked well past StallWarn once it does become visible.
func TestStallRetriesAnInvisibleHolder(t *testing.T) {
	calls := 0 // only the watcher samples: written before it starts, read after it ends
	holderHook = func() sample {
		calls++
		if calls == 1 {
			return sample{} // the OS hasn't run the holder past its resume path yet
		}
		return blockedSm // blocked outside the World once it runs
	}
	defer func() { holderHook = nil }()
	s := New(Options{Seed: 1, StallWarn: 40 * time.Millisecond, Watchdog: time.Hour})
	task := s.Spawn(s.NewMachine("m"), "holder", func() {})
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { s.watch(stop); close(done) }()
	s.running.Store(task)
	s.stepGen.Store(2) // taken
	var ws []Warning
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ws = s.Warnings(); len(ws) > 0 {
			break
		}
	}
	close(stop)
	<-done
	s.running.Store(nil)
	s.Shutdown()
	if len(ws) != 1 || ws[0].Kind != "blocked" || ws[0].What != "chan receive" {
		t.Fatalf("a holder blocked past StallWarn, invisible to its first sample: warned of %+v after %d samples", ws, calls)
	}
}

// Verifies: [sample-is-the-step]
// Fails if: a sample that ends after the stalled step did (a slow one: a
// process with many goroutines parked for good) is taken as that step's,
// so a warning names the earlier step's task with the later step's
// wait; or, against vacuity, the later step's own stall isn't warned of.
func TestSampleIsTheStep(t *testing.T) {
	sampleHook = func() { time.Sleep(300 * time.Millisecond) }
	defer func() { sampleHook = nil }()
	s := New(Options{Seed: 1, StallWarn: 100 * time.Millisecond, BusyAfter: 10 * time.Second})
	m := s.NewMachine("m")
	root := s.Spawn(m, "busy", func() {
		for end := time.Now().Add(150 * time.Millisecond); time.Now().Before(end); {
		} // step 1: sampled at 100ms; the sample ends at 400ms, in step 2
		// Step 2: blocked in a raw WaitGroup. Its function is std's, as
		// a function of package sched counts as the scheduler's own code.
		wg := &sync.WaitGroup{}
		wg.Add(1)
		time.AfterFunc(time.Second, wg.Done)
		s.Spawn(m, "sleeper", wg.Wait)
	})
	err := s.Run(func() bool { return root.Done() && len(s.runnable) == 0 && s.tasks[len(s.tasks)-1].Done() })
	s.Shutdown()
	if err != nil {
		t.Fatal(err)
	}
	sleeper := false
	for _, w := range s.Warnings() {
		if strings.Contains(w.Task, "busy") {
			t.Fatalf("a warning names step 1's task with what a later sample saw: %v", w)
		}
		sleeper = sleeper || strings.Contains(w.Task, "sleeper") && w.Kind == "blocked"
	}
	if !sleeper {
		t.Fatalf("step 2's own stall wasn't warned of: %v", s.Warnings())
	}
}

// Verifies: [run-outlives-watcher]
// Fails if: Run returns while its watcher goroutine is still at work (here
// inside a slow sample of a step that ended meanwhile), so the watcher may
// read a Task as the caller releases it; or, against vacuity, the
// watcher never sampled the step.
func TestRunOutlivesWatcher(t *testing.T) {
	var inSample atomic.Int32
	var sampled atomic.Bool
	sampleHook = func() {
		inSample.Add(1)
		sampled.Store(true)
		time.Sleep(200 * time.Millisecond)
		inSample.Add(-1)
	}
	defer func() { sampleHook = nil }()
	s := New(Options{Seed: 1, StallWarn: 20 * time.Millisecond, BusyAfter: 10 * time.Second})
	m := s.NewMachine("m")
	// Blocked outside the World past StallWarn: the watcher samples it,
	// and the step (and the run) ends while the sample is still going.
	root := s.Spawn(m, "sleeper", func() { time.Sleep(60 * time.Millisecond) })
	err := s.Run(root.Done)
	busy := inSample.Load()
	s.Shutdown()
	if err != nil {
		t.Fatal(err)
	}
	if !sampled.Load() {
		t.Fatal("the watcher never sampled the blocked step: the test proves nothing")
	}
	if busy != 0 {
		t.Fatal("Run returned while its watcher was still sampling: it may read the run's Tasks after Run, as Release clears them")
	}
}

// Verifies: [sample-is-the-step]
// Fails if: N runs stalled at once take N goroutine profiles (their
// watchers share one: the profile is process-wide, and one walk serves
// them all); a watcher reads a profile whose stop-the-world started
// before its request (it may predate the step, naming the wrong task);
// or the sampler goroutine is left running once no run's watcher wants
// samples.
func TestStallSamplesShared(t *testing.T) {
	var profiles atomic.Int32
	profileHook = func() { profiles.Add(1) }
	defer func() { profileHook = nil }()

	// N runs, each stalled past StallWarn in a raw wait that ends only once
	// it has been warned. Hold the sampler's profile until every watcher's
	// request is pending, then release it: exactly one profile must serve
	// them all, however the requests happen to be timed, and however slow
	// the profile (the waits outlast it). Every blocked warning lands.
	runs := 6
	holdProfiles = make(chan struct{})
	defer func() { holdProfiles = nil }()
	var all sync.WaitGroup
	warned := make(chan *Scheduler, runs)
	for range runs {
		all.Add(1)
		go func() {
			defer all.Done()
			s := New(Options{Seed: 1, StallWarn: 40 * time.Millisecond, BusyAfter: 10 * time.Second})
			var release sync.WaitGroup
			release.Add(1)
			root := s.Spawn(s.NewMachine("m"), "waiter", release.Wait)
			done := make(chan error, 1)
			go func() { done <- s.Run(root.Done) }()
			warned <- s // the watcher holds this run stalled until it warns
			for deadline := time.Now().Add(30 * time.Second); len(s.Warnings()) == 0; {
				if time.Now().After(deadline) {
					t.Error("a stalled run was never warned of")
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			release.Done()
			<-done
			s.Shutdown()
		}()
	}
	sampleRequests.Store(0)
	// Wait for all runs' watchers to be waiting on the held profile, then
	// take it once for them all.
	var runs2 []*Scheduler
	for range runs {
		runs2 = append(runs2, <-warned)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		sampler.mu.Lock()
		n := sampler.pending
		sampler.mu.Unlock()
		if n >= runs {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d runs' watchers reached the held profile", n, runs)
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(holdProfiles)
	all.Wait()
	for _, s := range runs2 {
		ws := s.Warnings()
		if len(ws) != 1 || ws[0].Kind != "blocked" || ws[0].What != "lock or WaitGroup" {
			t.Fatalf("a stalled run's watcher, sharing the profile: warned of %+v", ws)
		}
	}
	if n := profiles.Load(); n != 1 {
		t.Fatalf("%d stalled runs took %d goroutine profiles; one serves them all", runs, n)
	}

	// A profile whose stop-the-world started before the request is never
	// the step's: a stale latest isn't enough, a fresh one is taken.
	sampler.mu.Lock()
	stale := sampler.latest
	sampler.latest.start = time.Now().Add(-time.Hour)
	sampler.mu.Unlock()
	before := sampler.seq
	if got := samplerGet(time.Now()); got.seq == stale.seq || sampler.seq == before {
		t.Fatalf("a profile predating the request was used (seq %d, requested after %d)", got.seq, before)
	}

	// No run left: the sampler has stopped.
	for deadline := time.Now().Add(5 * time.Second); ; {
		sampler.mu.Lock()
		running := sampler.running
		sampler.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sampler goroutine outlives the last run's watcher")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Verifies: [watcher-reads-concurrent-state]
// Fails if: the stall watcher, which runs beside the baton, names the
// task in a warning by reading state the running task writes without
// synchronization (the machine count a new process changes), so the race
// detector reports it when a task stays outside the World past StallWarn
// and then makes a process; or the warning's text changes (it names the
// task by its short form while the run has one machine); or, against
// vacuity, the stall is never warned of.
func TestWatcherNamesTaskWithoutRacing(t *testing.T) {
	holderHook = func() sample { return blockedSm } // the sample is the stalled step's, without waiting for a profile
	defer func() { holderHook = nil }()
	s := New(Options{Seed: 1, StallWarn: 40 * time.Millisecond, BusyAfter: time.Hour, Watchdog: time.Hour})
	m := s.NewMachine("m")
	root := s.Spawn(m, "root", func() {
		time.Sleep(200 * time.Millisecond) // outside the World: the watcher warns of it meanwhile
		s.NewProcess(m.Host(), "p2")       // no synchronization with the watcher's naming of the task
	})
	if err := s.Run(root.Done); err != nil {
		t.Fatal(err)
	}
	ws := s.Warnings()
	s.Shutdown()
	if len(ws) != 1 || ws[0].Kind != "blocked" || !strings.HasPrefix(ws[0].Task, "root#") {
		t.Fatalf("a task blocked past StallWarn before it made a process: warnings %+v; want one blocked, naming root#N", ws)
	}
}
