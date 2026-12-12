//go:build !race

package dst

import (
	"context"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// Verifies: [callback-off-free]
// Fails if: in the real World (a context with no simulated World) or in
// a simulated one without race detection, Callback doesn't call fn
// exactly once, or allocates.
func TestCallbackOffFree(t *testing.T) {
	calls := 0
	fn := func() { calls++ }
	real := context.Background()
	if n := testing.AllocsPerRun(50, func() { Callback(real, fn) }); n != 0 {
		t.Errorf("real World: %v allocations, want 0", n)
	}
	if calls != 51 { // AllocsPerRun runs once more to warm up
		t.Errorf("real World: fn called %d times in 51 Callbacks", calls)
	}
	s := sched.New(sched.Options{Seed: 1, Watchdog: time.Hour})
	m := s.NewMachine("m")
	w := newWorld(worldhook.Spec{Sched: s, Machine: m})
	var got float64
	calls = 0
	task := s.Spawn(m, "main", func() {
		ctx := WithWorld(context.Background(), w)
		got = testing.AllocsPerRun(50, func() { Callback(ctx, fn) })
	})
	if err := s.Run(task.Done); err != nil {
		t.Fatal(err)
	}
	if got != 0 || calls != 51 {
		t.Errorf("simulated World, race detection off: %v allocations, %d calls; want 0, 51", got, calls)
	}
}
