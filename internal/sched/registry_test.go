package sched

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prince776/go-dst-kit/internal/goid"
)

// reuseTries counts the goroutines reuseAfter started before one reused
// the g, for TestRegistryForgetsFinished's log.
var reuseTries int

// reuseAfter registers a task on a goroutine that then exits (deleting
// its entry first if forget), and starts goroutines until one runs on the
// same g. It returns what that goroutine's CurrentTask was, and the task.
//
// It runs on one P, where a finished goroutine's g goes onto the free
// list a go statement takes from; and it keeps every probe alive until
// the search ends, so each go statement takes the next free g, the
// finished one among them. (With several Ps, and probes exiting at once,
// the next goroutine kept getting the last probe's g, and a busy machine
// went 100,000 tries without a reuse.)
func reuseAfter(t *testing.T, forget bool) (got, task *Task) {
	t.Helper()
	if !goid.Fast {
		t.Skip("goid.Cheap is the numeric ID here (purego, or not amd64/arm64), which the runtime never reuses: no g to be confused by")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	task = &Task{Name: "finished"}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		task.goid = goid.Cheap()
		register(task)
		if forget {
			unregister(task)
		} else {
			atomic.AddInt32(&active, -1) // keep the entry, as a missing Delete would
		}
	}()
	wg.Wait()
	defer registry.Delete(task.goid)
	atomic.AddInt32(&active, 1) // lookups happen while some simulation is active
	defer atomic.AddInt32(&active, -1)
	// Each probe stays alive (parked on release) until the search ends, so
	// every go statement pops the next free g instead of the last probe's.
	release := make(chan struct{})
	defer close(release)
	for i := range 10000 {
		var reused bool
		var cur *Task
		checked := make(chan struct{})
		go func() {
			if goid.Cheap() == task.goid {
				reused, cur = true, CurrentTask()
			}
			close(checked)
			<-release
		}()
		<-checked
		if reused {
			reuseTries = max(reuseTries, i+1)
			return cur, task
		}
	}
	t.Fatal("no goroutine reused the finished goroutine's g among 10,000 live ones on one P: this test can't show anything")
	return nil, nil
}

// Verifies: [registry-forgets-finished]
// Fails if: a goroutine running on a finished task's g (the runtime
// reuses them) is identified as that task. The negative case: with the
// task's entry left in the registry, as a skipped Delete would, the same
// goroutine is identified as it, so the reuse this test relies on really
// happens.
func TestRegistryForgetsFinished(t *testing.T) {
	if got, task := reuseAfter(t, true); got == task {
		t.Errorf("a goroutine reusing a finished task's g was identified as that task")
	}
	if got, task := reuseAfter(t, false); got != task {
		t.Errorf("negative case: with the entry kept, the reusing goroutine wasn't identified as the old task (got %v): the test doesn't reach reuse", got)
	}
	t.Logf("most goroutines started before a reuse: %d", reuseTries)
}
