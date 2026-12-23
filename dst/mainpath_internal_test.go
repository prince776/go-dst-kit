//go:build !race

package dst

import (
	"context"
	"testing"
	"time"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// Verifies: [race-off-main-path]
// Fails if: without -race, a type race detection touches is bigger than
// on main (5091f3a), or a World operation it touches allocates more than
// on main: the numbers below were measured on main with this test
// (sched.Scheduler on d7b71c4, which added Resources and nMachines; 88
// bytes more with dst why's swaps and runnable lists, 80 with the state
// of the clock's moves, which added 16 to Task, as the name of its
// dst.Work did, and 24 with what OneIn and Mark need; Mutex 8 bytes and RWMutex 16
// with the step they were last held at, for TryLock and Cond: none of them
// race detection's). Race detection's state lives in build-tagged fields
// that are empty without -race (sched's taskRace, schedRace, chanRace; dst's timerRace,
// tickerRace), and its paths compile away. (Run on the tree before the
// review fix, 0a485c4: sched.Task 264 bytes, dst.Timer 72, AfterDone 3
// allocations.)
func TestRaceOffMainPath(t *testing.T) {
	sizes := map[string][2]uintptr{
		"sched.Task":      {unsafe.Sizeof(sched.Task{}), 264},
		"sched.Scheduler": {unsafe.Sizeof(sched.Scheduler{}), 1240},
		"sched.Machine":   {unsafe.Sizeof(sched.Machine{}), 272},
		"sched.Chan":      {unsafe.Sizeof(sched.Chan[int]{}), 120},
		"sched.Waiter":    {unsafe.Sizeof(sched.Waiter[int]{}), 40},
		"dst.Timer":       {unsafe.Sizeof(Timer{}), 56},
		"dst.Ticker":      {unsafe.Sizeof(Ticker{}), 56},
		"dst.simCtx":      {unsafe.Sizeof(simCtx{}), 152},
		"dst.Mutex":       {unsafe.Sizeof(Mutex{}), 56},
		"dst.RWMutex":     {unsafe.Sizeof(RWMutex{}), 88},
		"dst.WaitGroup":   {unsafe.Sizeof(WaitGroup{}), 40},
		"dst.Pool":        {unsafe.Sizeof(Pool{}), 48},
	}
	for name, s := range sizes {
		if s[0] != s[1] {
			t.Errorf("%s: %d bytes, main's is %d", name, s[0], s[1])
		}
	}
	want := map[string]float64{
		"AfterDone": 2, "AfterFunc+Stop": 2, "Chan send+recv": 1, "Mutex": 0,
		"NewTimer+Stop": 3, "Sleep": 1, "WithTimeout": 9,
	}
	got := map[string]float64{}
	s := sched.New(sched.Options{Seed: 1, Watchdog: time.Hour})
	m := s.NewMachine("m")
	w := newWorld(worldhook.Spec{Sched: s, Machine: m})
	task := s.Spawn(m, "main", func() {
		ctx, cancel := WithCancel(w, context.Background())
		defer cancel()
		ch := MakeChan[int](w, 1)
		var mu Mutex
		ops := map[string]func(){
			"AfterDone":      func() { AfterDone(ctx, func() {})() },
			"NewTimer+Stop":  func() { w.NewTimer(time.Hour).Stop() },
			"AfterFunc+Stop": func() { w.AfterFunc(time.Hour, func() {}).Stop() },
			"Sleep":          func() { w.Sleep(time.Microsecond) },
			"Chan send+recv": func() { ch.Send(1); ch.Recv() },
			"Mutex":          func() { mu.Lock(); mu.Unlock() },
			"WithTimeout":    func() { _, c := WithTimeout(w, ctx, time.Hour); c() },
		}
		for name, op := range ops {
			got[name] = testing.AllocsPerRun(50, op)
		}
	})
	if err := s.Run(task.Done); err != nil {
		t.Fatal(err)
	}
	for name, n := range want {
		if got[name] != n {
			t.Errorf("%s: %v allocations, main's is %v", name, got[name], n)
		}
	}
}
