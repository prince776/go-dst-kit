package sched_test

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// wakeKinds: main starts recv (a channel, sent by main), nap (its own
// Sleep), tick (a timer channel: the loop's callback sends) and spin (a
// Yield loop that first waited on a Mutex main held).
func wakeKinds(w *dst.World) {
	c := dst.MakeChan[int](w, 0)
	var mu dst.Mutex
	var flag atomic.Int32
	mu.Lock()
	w.GoNamed("recv", func() { c.Recv() })
	w.GoNamed("nap", func() { w.Sleep(2 * time.Millisecond) })
	w.GoNamed("tick", func() { w.After(3 * time.Millisecond).Recv() })
	w.GoNamed("spin", func() {
		mu.Lock() // parks on the Mutex
		mu.Unlock()
		for flag.Load() == 0 {
			w.Yield()
		}
	})
	w.Sleep(time.Millisecond)
	mu.Unlock()
	c.Send(1)
	w.Sleep(5 * time.Millisecond)
	flag.Store(1)
	w.Sleep(time.Millisecond)
}

// recordWoken runs prog (seed 3, recording steps) and returns its step
// log, or, with at, each live task's Woken() at the start of step at.
func recordWoken(t *testing.T, prog func(*dst.World), setup func(s *simworld.Sim), at uint64) ([]sched.StepRecord, map[string]sched.Wake) {
	t.Helper()
	woken := map[string]sched.Wake{}
	var sim *simworld.Sim
	opts := simworld.Options{Seed: 3, RecordSteps: true}
	if at != 0 {
		opts.AtStep = at
		opts.OnAt = func(*sched.Task) {
			for _, task := range sim.S.Tasks() {
				if !task.Done() {
					woken[task.Name] = task.Woken()
				}
			}
		}
	}
	sim = simworld.New(opts)
	if setup != nil {
		setup(sim)
	}
	r := sim.Run(prog)
	if at != 0 && !errors.Is(r.Err, sched.ErrAtStopped) {
		t.Fatalf("stopping at %d: %v", at, r.Err)
	}
	return sim.S.StepLog(), woken
}

// letterOf is the WokeHow letter a record gives the task named name, and
// whether it lists it.
func letterOf(r sched.StepRecord, name string) (byte, bool) {
	for i, n := range r.Woke {
		if strings.Contains(n, "/"+name+"#") || strings.HasPrefix(strings.TrimPrefix(n, "+"), name+"#") {
			if i < len(r.WokeHow) {
				return r.WokeHow[i], true
			}
			return 0, true
		}
	}
	return 0, false
}

// Verifies: [woke-how-recorded]
// Fails if a step record's WokeHow isn't one letter per Woke name, or the
// letters don't say how each was woken: recv by main's send ('t'), nap by
// its own Sleep ('z'), tick by a timer channel's callback ('c'), spin by a
// Yield's release ('y'), each started ('+'); or (vacuous) any of these
// never shows.
func TestWokeHowRecorded(t *testing.T) {
	log, _ := recordWoken(t, wakeKinds, nil, 0)
	seen := map[string]map[byte]bool{}
	for i, r := range log {
		if len(r.WokeHow) != len(r.Woke) {
			t.Fatalf("record %d: %d letters for %d woken (%q, %q)", i+1, len(r.WokeHow), len(r.Woke), r.WokeHow, r.Woke)
		}
		for _, name := range []string{"recv", "nap", "tick", "spin"} {
			if l, ok := letterOf(r, name); ok {
				if seen[name] == nil {
					seen[name] = map[byte]bool{}
				}
				seen[name][l] = true
			}
		}
	}
	for name, want := range map[string]string{"recv": "+t", "nap": "+z", "tick": "+c", "spin": "+y"} {
		for _, l := range []byte(want) {
			if !seen[name][l] {
				t.Errorf("%s: woken as %q, want %q among them", name, keys(seen[name]), want)
			}
		}
	}
	if l, _ := letterOf(log[len(log)-1], "nobody"); l != 0 {
		t.Fatal("letterOf found a task that isn't there")
	}
}

func keys(m map[byte]bool) string {
	var s []byte
	for k := range m {
		s = append(s, k)
	}
	return string(s)
}

// Verifies: [wake-names-its-object]
// Fails if a goroutine that waited on a Mutex and later spins in Yield is
// reported, at a spin's wake, as having waited on the Mutex (its last
// Park's object) instead of none; or if a wake-up a kill hands on (the
// Unlock woke a waiter on a machine then killed, by another goroutine) is
// reported as the killer's step instead of the Unlock's (its step, by the
// unlocker, on the Mutex); or (negative) the first waiter wasn't woken by
// the Unlock at all.
func TestWakeNamesItsObject(t *testing.T) {
	log, _ := recordWoken(t, wakeKinds, nil, 0)
	last := -1
	for i, r := range log {
		if l, ok := letterOf(r, "spin"); ok && l != '+' {
			last = i
		}
	}
	if last < 0 {
		t.Fatal("spin is never woken")
	}
	_, woken := recordWoken(t, wakeKinds, nil, uint64(last+1))
	if w := woken["spin"]; w.Via != "" || w.How == "" {
		t.Errorf("spin's last wake (a Yield's) is %+v: it names an object it isn't waiting on", w)
	}

	// The hand-on: the Unlock (main's step) wakes first, on machine a; the
	// killer, at a later step of its own, kills a before first runs.
	var a *simworld.Machine
	var sim *simworld.Sim
	var unlockStep uint64
	setup := func(s *simworld.Sim) { sim, a = s, s.Machine("a") }
	passOn := func(w *dst.World) {
		var mu dst.Mutex
		mu.Lock()
		a.World.GoNamed("first", func() { mu.Lock(); mu.Unlock() })
		w.Sleep(time.Millisecond)
		w.GoNamed("second", func() { mu.Lock(); mu.Unlock() })
		w.GoNamed("killer", func() { w.Sleep(1500 * time.Microsecond); sim.S.Kill(a.M) })
		w.Sleep(time.Millisecond)
		sim.S.Pause(a.M) // first can't take the wake-up before the killer's step
		unlockStep = sim.S.Steps()
		mu.Unlock() // wakes first only (Unlock doesn't yield)
		w.Sleep(time.Second)
	}
	steps, _ := recordWoken(t, passOn, setup, 0)
	k, firstWoken := -1, false
	for i, r := range steps {
		if l, ok := letterOf(r, "first"); ok && l != '+' {
			firstWoken = true
		}
		if l, ok := letterOf(r, "second"); ok && l != '+' && k < 0 {
			k = i
		}
	}
	if k < 0 || !firstWoken {
		for i, r := range steps {
			t.Logf("%d %s %q %q", i+1, r.Task, r.Woke, r.WokeHow)
		}
		t.Fatalf("first woken %v, second woken at record %d: the Unlock's wake-up wasn't handed on", firstWoken, k)
	}
	_, woken = recordWoken(t, passOn, setup, uint64(k+1))
	w := woken["second"]
	if w.How != "task" || w.Step != unlockStep || !strings.HasSuffix(w.By, "main#0") || !strings.HasPrefix(w.Via, "dst.Mutex#") {
		t.Errorf("second, woken by the wake-up the kill handed on: %+v; want the Unlock's: task at step %d by main, on the Mutex", w, unlockStep)
	}
}
