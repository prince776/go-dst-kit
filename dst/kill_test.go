package dst_test

import (
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// within runs f on its own goroutine and fails the test if it hasn't
// returned after limit, so a hang fails instead of hanging CI (the stuck
// goroutine is left behind).
func within[T any](t *testing.T, limit time.Duration, what string, f func() T) T {
	t.Helper()
	done := make(chan T, 1)
	go func() { done <- f() }()
	select {
	case v := <-done:
		return v
	case <-time.After(limit):
		t.Fatalf("%s didn't return within %v", what, limit)
		panic("unreachable")
	}
}

// Verifies: [kill-cant-be-recovered]
// Fails if: a goroutine that recovers and retries a blocking World
// operation keeps Shutdown from returning (it caught the end-of-run kill
// and retried, forever), on a crashed machine or a live one; or its
// outer deferred function doesn't run; or it gets to retry at all.
func TestKillCantBeRecovered(t *testing.T) {
	for _, crash := range []bool{false, true} {
		var ended bool
		retries := 0
		res := within(t, 10*time.Second, fmt.Sprintf("Shutdown (crash %v)", crash), func() simworld.Result {
			s := simworld.New(simworld.Options{Seed: 1})
			a := s.Machine("a")
			return s.Run(func(w *dst.World) {
				aw := a.World
				c := dst.MakeChan[int](aw, 0)
				aw.GoNamed("retry", func() {
					defer func() { ended = true }()
					for {
						func() {
							defer func() { recover() }()
							c.Recv()
						}()
						retries++
					}
				})
				w.Sleep(time.Millisecond)
				if crash {
					a.Crash()
				}
			})
		})
		if res.Err != nil {
			t.Fatalf("crash %v: %v", crash, res.Err)
		}
		if !ended || retries != 0 {
			t.Fatalf("crash %v: outer defer ran %v, retries %d; want true, 0", crash, ended, retries)
		}
	}
}

// Verifies: [shutdown-watchdog]
// Fails if: Shutdown waits forever for a goroutine whose deferred
// function blocks outside the World at the end of the run; or the run
// doesn't fail with a ShutdownError naming the goroutine, with a stack
// through the blocked function; or, released, the goroutine doesn't end;
// or, the negative case, a defer that doesn't block fails the run.
func TestShutdownWatchdog(t *testing.T) {
	release := make(chan struct{})
	gone := make(chan struct{})
	res := within(t, 10*time.Second, "Shutdown", func() simworld.Result {
		return simworld.Run(simworld.Options{Seed: 1, Watchdog: 200 * time.Millisecond}, func(w *dst.World) {
			c := dst.MakeChan[int](w, 0)
			w.GoNamed("stuck", func() {
				defer close(gone)
				defer blockOutsideWorld(release)
				c.Recv()
			})
			w.GoNamed("fine", func() {
				defer w.Sleep(time.Second) // a World operation in a defer: ends it
				c.Recv()
			})
			w.Sleep(time.Millisecond)
		})
	})
	var se *sched.ShutdownError
	if !errors.As(res.Err, &se) {
		t.Fatalf("got %v, want a ShutdownError", res.Err)
	}
	if !strings.Contains(se.Task, "stuck") || !strings.Contains(se.Stack, "blockOutsideWorld") {
		t.Fatalf("the report doesn't name the goroutine and its stack:\n%v", se)
	}
	close(release)
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned goroutine, released, didn't end")
	}
	// Negative case: nothing blocks, so nothing fails.
	res = within(t, 10*time.Second, "Shutdown", func() simworld.Result {
		return simworld.Run(simworld.Options{Seed: 1, Watchdog: 200 * time.Millisecond}, func(w *dst.World) {
			c := dst.MakeChan[int](w, 0)
			w.Go(func() {
				defer w.Sleep(time.Second)
				c.Recv()
			})
			w.Sleep(time.Millisecond)
		})
	})
	if res.Err != nil {
		t.Fatalf("a defer that doesn't block failed the run: %v", res.Err)
	}
}

//go:noinline
func blockOutsideWorld(c chan struct{}) { <-c }

// Verifies: [kill-in-run-unchanged]
// Fails if: crashes, kills and a self-crash mid-run (goroutines blocked
// with deferred World operations and recovers) take different scheduling
// steps than when the end-of-run unwind was a panic. The want hash was
// main 95c7e6a's, before the change; re-pinned at stage 2, whose hosts
// have a devices machine (an ID of its own, crashed with its host); and
// re-pinned at fix/core, where a dead incarnation's timers no longer fire
// or enter the fingerprint ([dead-runs-nothing]): every seed's step
// count is what it was (checked by diffing them), only the hash moved.
func TestKillInRunUnchanged(t *testing.T) {
	h := fnv.New64a()
	for seed := uint64(1); seed <= 30; seed++ {
		s := simworld.New(simworld.Options{Seed: seed})
		a, b, c := s.Machine("a"), s.Machine("b"), s.Machine("c")
		res := s.Run(func(w *dst.World) {
			ch := dst.MakeChan[int](w, 0)
			for _, m := range []*simworld.Machine{a, b, c} {
				mw := m.World
				var mu dst.Mutex
				for i := range 3 {
					mw.Go(func() {
						defer func() { recover() }()
						for j := 0; ; j++ {
							mu.Lock()
							mw.Sleep(time.Millisecond)
							mu.Unlock()
							mw.Sleep(time.Duration(1+i) * time.Millisecond)
							if j%3 == i {
								ch.TrySend(j)
							}
						}
					})
				}
			}
			cw := c.World
			cw.Go(func() {
				cw.Sleep(7 * time.Millisecond)
				c.Crash() // a self-crash
			})
			w.Go(func() {
				for {
					ch.Recv()
				}
			})
			w.Sleep(3 * time.Millisecond)
			a.Crash()
			w.Sleep(2 * time.Millisecond)
			b.Kill()
			w.Sleep(10 * time.Millisecond)
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		fmt.Fprintf(h, "%d %x %d\n", seed, res.Fingerprint, res.Steps)
	}
	const want uint64 = 0xaa64f3ef9390523e
	if got := h.Sum64(); got != want {
		t.Fatalf("fingerprints hash %#x, want %#x", got, want)
	}
}
