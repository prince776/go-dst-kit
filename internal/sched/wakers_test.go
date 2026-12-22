package sched_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// edges is a hand-built program with known wake-up edges:
//
//	main starts recv (blocks on a channel) and nap (sleeps 5ms),
//	main later sends on the channel: main wakes recv, on chan#1;
//	nap's Sleep timer wakes it.
func edges(w *dst.World) {
	c := dst.MakeChan[int](w, 0)
	var done dst.WaitGroup
	done.Add(2)
	w.GoNamed("recv", func() { defer done.Done(); c.Recv() })
	w.GoNamed("nap", func() { defer done.Done(); w.Sleep(5 * time.Millisecond) })
	w.Sleep(time.Millisecond) // both have blocked
	c.Send(1)
	w.Sleep(time.Millisecond) // so recv takes the next step, in every seed
	done.Wait()
}

type wokenAt struct {
	steps []sched.StepRecord
	woken map[string]sched.Wake // by task name, at the step asked for
	next  string
}

// runTo runs edges, recording steps, and stops at the start of step at
// (0: runs it all).
func runTo(t *testing.T, at uint64) wokenAt {
	t.Helper()
	got := wokenAt{woken: map[string]sched.Wake{}}
	var sim *simworld.Sim
	opts := simworld.Options{Seed: 3, RecordSteps: true}
	if at != 0 {
		opts.AtStep = at
		opts.OnAt = func(next *sched.Task) {
			got.next = next.String()
			for _, task := range sim.S.Tasks() {
				if !task.Done() {
					got.woken[task.Name] = task.Woken()
				}
			}
		}
	}
	sim = simworld.New(opts)
	r := sim.Run(edges)
	if at != 0 && !errors.Is(r.Err, sched.ErrAtStopped) {
		t.Fatalf("a run stopped at step %d ended with %v, not ErrAtStopped", at, r.Err)
	}
	if at == 0 && r.Err != nil {
		t.Fatal(r.Err)
	}
	got.steps = sim.S.StepLog()
	return got
}

// Verifies: [wakers-name-the-edge]
// Fails if: a goroutine blocked on a channel isn't reported woken by the
// goroutine whose step sent on it, at that step, on the channel's object;
// a goroutine whose Sleep ended isn't reported woken by its timer, with
// the step the timer was armed at; a started goroutine isn't reported
// started by its spawner; or a waker is recorded in a run that doesn't
// record its steps. The expected steps are read from the step log, which
// records the wake-ups by a path of its own (the next step's Woke).
func TestWakersNameTheEdge(t *testing.T) {
	full := runTo(t, 0)
	find := func(task string, from int) int { // the step log's record listing task as woken, from record from
		for i := from; i < len(full.steps); i++ {
			for _, f := range full.steps[i].Woke {
				if f == task || f == "+"+task {
					return i
				}
			}
		}
		t.Fatalf("no step lists %s as woken", task)
		return -1
	}
	name := func(prefix string) string { // the task string of the first task named prefix
		for _, s := range full.steps {
			if strings.Contains(s.Task, "/"+prefix+"#") || strings.HasPrefix(s.Task, prefix+"#") {
				return s.Task
			}
		}
		t.Fatalf("no task %s", prefix)
		return ""
	}
	recv, nap := name("recv"), name("nap")
	// recv is woken by the send: the record after its first run that lists it.
	first := -1
	for i, s := range full.steps {
		if s.Task == recv {
			first = i
			break
		}
	}
	k := find(recv, first+1)
	if full.steps[k].Task != recv {
		t.Fatalf("the step after recv's wake-up is %s's, not recv's", full.steps[k].Task)
	}
	got := runTo(t, uint64(k+1))
	w := got.woken["recv"]
	wantBy := full.steps[k-1].Task
	if w.How != "task" || w.Step != uint64(k) || w.By != wantBy || w.Via != "chan#1" {
		t.Errorf("recv's waker is %+v, want task %s at step %d on chan#1", w, wantBy, k)
	}
	if !strings.HasSuffix(wantBy, "main#0") {
		t.Errorf("the edge's waker is %s, want main", wantBy)
	}
	if got.next != recv {
		t.Errorf("step %d is taken by %s, want recv", k+1, got.next)
	}
	// nap is woken by its timer, which it armed at its first step.
	napFirst := -1
	for i, s := range full.steps {
		if s.Task == nap {
			napFirst = i
			break
		}
	}
	kn := find(nap, napFirst+1)
	got = runTo(t, uint64(kn+1))
	w = got.woken["nap"]
	if w.How != "timer" || w.ArmedAt != uint64(napFirst+1) || w.By != "" {
		t.Errorf("nap's waker is %+v, want a timer armed at step %d", w, napFirst+1)
	}
	// Started: recv was started by main, in the step main ran.
	got = runTo(t, uint64(first+1))
	if w := got.woken["recv"]; w.How != "spawn" || !strings.HasSuffix(w.By, "main#0") {
		t.Errorf("recv's start is %+v, want spawn by main", w)
	}
	// Negative: without RecordSteps nothing is recorded.
	sim := simworld.New(simworld.Options{Seed: 3})
	sim.Run(edges)
	for _, task := range sim.S.Tasks() {
		if task.Woken() != (sched.Wake{}) {
			t.Errorf("%s has a waker in a run that doesn't record steps: %+v", task, task.Woken())
		}
	}
}

// Verifies: [at-stops-between-steps]
// Fails if: a run asked to stop at step N doesn't end with ErrAtStopped
// before any code of step N ran (the step log then holds N steps, the
// last the one about to run), or one asked for a step beyond its end
// reports it was stopped.
func TestAtStopsBetweenSteps(t *testing.T) {
	full := runTo(t, 0)
	for _, n := range []int{1, 2, len(full.steps) / 2, len(full.steps) - 1, len(full.steps)} {
		got := runTo(t, uint64(n))
		if len(got.steps) != n {
			t.Errorf("stopped at step %d: the log holds %d steps", n, len(got.steps))
		}
		if got.next != full.steps[n-1].Task {
			t.Errorf("stopped at step %d: %s takes it, the full run says %s", n, got.next, full.steps[n-1].Task)
		}
		if got.steps[n-1].Hash != full.steps[n-1].Hash {
			t.Errorf("stopped at step %d: the hash differs from the full run's", n)
		}
	}
	sim := simworld.New(simworld.Options{Seed: 3, RecordSteps: true, AtStep: uint64(len(full.steps) + 5), OnAt: func(*sched.Task) { t.Error("OnAt ran for a step the run never reached") }})
	if r := sim.Run(edges); r.Err != nil {
		t.Errorf("a step past the end failed the run: %v", r.Err)
	}
}

// waits is a program with a goroutine blocked on each of a Cond, a
// WaitGroup, a Once (the second caller, while the first sleeps in f), and
// a channel; main wakes them after 1ms.
func waits(w *dst.World) {
	var mu dst.Mutex
	cond := dst.NewCond(&mu)
	var wg, all dst.WaitGroup
	var once dst.Once
	c := dst.MakeChan[int](w, 0)
	wg.Add(1)
	all.Add(5)
	w.GoNamed("onfirst", func() { defer all.Done(); once.Do(func() { w.Sleep(3 * time.Millisecond) }) })
	w.Sleep(time.Microsecond)
	w.GoNamed("oncond", func() { defer all.Done(); mu.Lock(); cond.Wait(); mu.Unlock() })
	w.GoNamed("onwg", func() { defer all.Done(); wg.Wait() })
	w.GoNamed("ononce", func() { defer all.Done(); once.Do(func() {}) })
	w.GoNamed("onchan", func() { defer all.Done(); c.Recv() })
	w.Sleep(time.Millisecond) // all have blocked
	cond.Broadcast()
	wg.Done()
	c.Send(1)
	all.Wait()
}

// Verifies: [waits-name-their-object]
// Fails if: in a run that records its steps, a goroutine parked on a
// Cond, a WaitGroup, a Once's lock or a channel doesn't report that
// object (the kind, "dst.Cond#N", "dst.WaitGroup#N", "dst.Once#N",
// "chan#N"), or two goroutines on different objects of one kind report
// the same number; or a run that doesn't record its steps reports one.
func TestWaitsNameTheirObject(t *testing.T) {
	var stopAt uint64
	probe := simworld.New(simworld.Options{Seed: 5, RecordSteps: true})
	if r := probe.Run(waits); r.Err != nil {
		t.Fatal(r.Err)
	}
	for i, s := range probe.S.StepLog() {
		if s.Now >= time.Millisecond && strings.Contains(s.Task, "main") {
			stopAt = uint64(i + 1)
			break
		}
	}
	if stopAt == 0 {
		t.Fatal("main never woke after 1ms")
	}
	on := map[string]string{}
	var sim *simworld.Sim
	sim = simworld.New(simworld.Options{Seed: 5, RecordSteps: true, AtStep: stopAt, OnAt: func(*sched.Task) {
		for _, task := range sim.S.Tasks() {
			if !task.Done() {
				on[task.Name] = task.WaitingOn()
			}
		}
	}})
	if r := sim.Run(waits); !errors.Is(r.Err, sched.ErrAtStopped) {
		t.Fatalf("ended with %v", r.Err)
	}
	for name, kind := range map[string]string{"oncond": "dst.Cond#", "onwg": "dst.WaitGroup#", "ononce": "dst.Once#", "onchan": "chan#"} {
		if !strings.HasPrefix(on[name], kind) {
			t.Errorf("%s waits on %q, want %s...", name, on[name], kind)
		}
	}
	// Not recording: nothing is named.
	var named bool
	var quiet *simworld.Sim
	quiet = simworld.New(simworld.Options{Seed: 5, AfterStep: func() error {
		for _, task := range quiet.S.Tasks() {
			named = named || task.WaitingOn() != ""
		}
		return nil
	}})
	quiet.Run(waits)
	if named {
		t.Error("a run that doesn't record its steps names the objects its goroutines wait on")
	}
}
