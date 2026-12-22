package semaphore_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/integration/x/semaphore"
	"github.com/prince776/go-dst-kit/realworld"
)

// overSize: size 3, eight goroutines taking weights 1 to 3 several
// times. The weight held never passes 3, reaches 3 (or the check would
// be vacuous), everyone is served, TryAcquire refuses past the size, and
// releasing more than is held panics.
func overSize(w *dst.World, u time.Duration) error {
	s := semaphore.NewWeighted(w, 3)
	var mu dst.Mutex
	var wg dst.WaitGroup
	held, most, served := int64(0), int64(0), 0
	for i := range 8 {
		n := int64(i%3 + 1)
		wg.Go(w, func() {
			for range 3 {
				if err := s.Acquire(context.Background(), n); err != nil {
					return
				}
				mu.Lock()
				held += n
				most = max(most, held)
				mu.Unlock()
				w.Sleep(u)
				mu.Lock()
				held -= n
				served++
				mu.Unlock()
				s.Release(n)
			}
		})
	}
	wg.Wait()
	if most > 3 || most < 3 || served != 24 {
		return fmt.Errorf("held at most %d (want exactly 3), %d of 24 served", most, served)
	}
	if !s.TryAcquire(3) || s.TryAcquire(1) {
		return fmt.Errorf("TryAcquire: 3 of 3 free then 1 more: want true then false")
	}
	s.Release(3)
	panicked := func() (p any) {
		defer func() { p = recover() }()
		s.Release(1)
		return nil
	}()
	if panicked == nil || !strings.Contains(fmt.Sprint(panicked), "released more than held") {
		return fmt.Errorf("releasing more than held: panic %v, want \"released more than held\"", panicked)
	}
	return nil
}

// fifo: size 2, both held. A waits for 2, then B for 1. Releasing 1
// frees enough for B but not A: B must not barge (nor TryAcquire(1)).
// Releasing the second serves A first, then B once A releases.
func fifo(w *dst.World, u time.Duration) error {
	s := semaphore.NewWeighted(w, 2)
	if err := s.Acquire(context.Background(), 2); err != nil {
		return err
	}
	var mu dst.Mutex
	var order []string
	var wg dst.WaitGroup
	wait := func(name string, n int64, after time.Duration) {
		wg.Go(w, func() {
			w.Sleep(after)
			if err := s.Acquire(context.Background(), n); err != nil {
				return
			}
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			w.Sleep(u)
			s.Release(n)
		})
	}
	wait("A", 2, u)
	wait("B", 1, 2*u)
	w.Sleep(3 * u)
	s.Release(1)
	w.Sleep(u)
	mu.Lock()
	early := len(order)
	mu.Unlock()
	tried := s.TryAcquire(1)
	if tried {
		s.Release(1)
	}
	late, cancel := dst.WithTimeout(w, context.Background(), u) // arrives after A and B
	lateErr := s.Acquire(late, 1)
	cancel()
	if lateErr == nil {
		s.Release(1)
	}
	s.Release(1)
	wg.Wait()
	if early != 0 || tried || lateErr == nil || strings.Join(order, "") != "AB" {
		return fmt.Errorf("served before A could be: %d, TryAcquire(1) barged: %v, a later Acquire(1) barged: %v, order %q (want AB)", early, tried, lateErr == nil, strings.Join(order, ""))
	}
	return nil
}

// ctxs: a done context fails Acquire though weight is free, leaving it
// free; a waiter whose context ends returns its error and doesn't block
// the waiter behind it; a request larger than the size waits for its
// context only.
func ctxs(w *dst.World, u time.Duration) error {
	s := semaphore.NewWeighted(w, 2)
	done, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Acquire(done, 1); !errors.Is(err, context.Canceled) {
		return fmt.Errorf("Acquire with a done context: %v, want canceled", err)
	}
	if !s.TryAcquire(2) {
		return fmt.Errorf("a failed Acquire left weight taken")
	}
	s.Release(1) // held: 1 of 2
	var wg dst.WaitGroup
	var errA, errB error
	var servedB dst.Bool
	wg.Go(w, func() { // A: waits for 2, gives up at 2u
		ctx, cancel := dst.WithTimeout(w, context.Background(), 2*u)
		defer cancel()
		errA = s.Acquire(ctx, 2)
	})
	wg.Go(w, func() { // B: behind A, waits for 1, which is free
		w.Sleep(u)
		ctx, cancel := dst.WithTimeout(w, context.Background(), 10*u)
		defer cancel()
		if errB = s.Acquire(ctx, 1); errB == nil {
			servedB.Store(true)
			w.Sleep(2 * u)
			s.Release(1)
		}
	})
	w.Sleep(3 * u) // A has given up: B must be served without another Release
	early := servedB.Load()
	wg.Wait()
	s.Release(1)
	if !errors.Is(errA, context.DeadlineExceeded) || errB != nil || !early {
		return fmt.Errorf("A (timed out): %v, want deadline exceeded; B (served when A left): %v, want nil, served before any release: %v", errA, errB, early)
	}
	var big dst.WaitGroup
	var tryWhileBig bool
	big.Go(w, func() { // a later small request isn't held up by an impossible one
		w.Sleep(u)
		if tryWhileBig = s.TryAcquire(1); tryWhileBig {
			s.Release(1)
		}
	})
	defer big.Wait()
	start := w.Now()
	ctx, cancel2 := dst.WithTimeout(w, context.Background(), 4*u)
	defer cancel2()
	if err := s.Acquire(ctx, 3); !errors.Is(err, context.DeadlineExceeded) || w.Since(start) < 4*u {
		return fmt.Errorf("Acquire(3) of 2: %v after %v, want deadline exceeded after %v", err, w.Since(start), 4*u)
	}
	big.Wait()
	if !tryWhileBig || !s.TryAcquire(2) {
		return fmt.Errorf("TryAcquire(1) while Acquire(3) of 2 waits: %v, want true; whole after the failures: want true", tryWhileBig)
	}
	return nil
}

func both(t *testing.T, scenario func(*dst.World, time.Duration) error) {
	t.Helper()
	if err := scenario(realworld.New(realworld.Options{}), 10*time.Millisecond); err != nil {
		t.Fatalf("real: %v", err)
	}
	// ExactTime: the scenario is a timetable, its steps a few ms apart.
	dsttest.Run(t, dsttest.Options{ExactTime: true, Seeds: 30, Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var err error
		h.Go(func(w *dst.World) { err = scenario(w, 10*time.Millisecond) })
		h.Final("the scenario", func(*dst.World) error { return err })
	})
}

// Verifies: [never-over-size] [real-is-x-sync]
// Fails if: in either World, more weight is held at once than the size,
// the size is never reached, a request isn't served, TryAcquire takes
// weight past the size, or releasing more than held doesn't panic.
func TestNeverOverSize(t *testing.T) { both(t, overSize) }

// Verifies: [fifo-no-barging] [real-is-x-sync]
// Fails if: in either World, a later smaller request (Acquire or
// TryAcquire) is served while an earlier larger one waits, or waiters
// aren't served in the order they began to wait.
func TestFIFONoBarging(t *testing.T) { both(t, fifo) }

// Verifies: [acquire-honours-ctx] [real-is-x-sync]
// Fails if: in either World, Acquire with a done context succeeds or
// takes weight, a waiter whose context ends doesn't return its error or
// leaves the free weight unserved to the waiter behind it, or a request
// larger than the size returns before its context ends or holds up a
// later one.
func TestAcquireHonoursCtx(t *testing.T) { both(t, ctxs) }
