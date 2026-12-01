package sched

import (
	"sync"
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
