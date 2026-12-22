package errgroup_test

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
	"github.com/prince776/go-dst-kit/integration/x/errgroup"
	"github.com/prince776/go-dst-kit/realworld"
)

var errA, errB = errors.New("a"), errors.New("b")

// firstError: five functions, the second failing at 2u, the fourth at
// 4u, the rest waiting for the context. Wait returns errA after all
// returned; the context ended at errA. With no failure, the context ends
// when Wait returns.
func firstError(w *dst.World, u time.Duration) error {
	g, ctx := errgroup.WithContext(w, context.Background())
	var mu dst.Mutex
	returned := 0
	var doneAtFirst bool
	for i := range 5 {
		g.Go(func() error {
			defer func() { mu.Lock(); returned++; mu.Unlock() }()
			switch i {
			case 1:
				w.Sleep(2 * u)
				return errA
			case 3:
				w.Sleep(4 * u)
				doneAtFirst = ctx.Err() != nil
				return errB
			}
			// bounded, so a context that never ends fails the check, not hangs
			dst.Select2(w, dst.OnDone(ctx, nil), dst.OnRecv(w.After(50*u), nil))
			return nil
		})
	}
	if err := g.Wait(); err != errA || returned != 5 {
		return fmt.Errorf("Wait: %v after %d returned, want a after 5", err, returned)
	}
	if !doneAtFirst || context.Cause(ctx) != errA {
		return fmt.Errorf("the context: ended by the second error %v, cause %v", doneAtFirst, context.Cause(ctx))
	}
	g, ctx = errgroup.WithContext(w, context.Background())
	g.Go(func() error { w.Sleep(u); return nil })
	if err := g.Wait(); err != nil || ctx.Err() == nil {
		return fmt.Errorf("no failure: Wait %v, context %v (want nil, ended)", err, ctx.Err())
	}
	return nil
}

// limit: SetLimit(2), six functions; never more than two at once, all
// six run; TryGo refuses at the limit and succeeds after Wait; SetLimit
// panics while functions run.
func limit(w *dst.World, u time.Duration) error {
	g := errgroup.New(w)
	g.SetLimit(2)
	var mu dst.Mutex
	running, most, ran := 0, 0, 0
	// The last two hold their slots until the checks at the limit are
	// made (not for a time the checks would have to beat).
	hold := dst.MakeChan[struct{}](w, 0)
	for i := range 6 {
		g.Go(func() error {
			mu.Lock()
			running++
			most = max(most, running)
			mu.Unlock()
			if i < 4 {
				w.Sleep(u)
			} else {
				hold.Recv()
			}
			mu.Lock()
			running--
			ran++
			mu.Unlock()
			return nil
		})
	}
	refused := !g.TryGo(func() error { return nil })
	panicked := func() (p any) {
		defer func() { p = recover() }()
		g.SetLimit(3)
		return nil
	}()
	hold.Close()
	g.Wait()
	if most > 2 || ran != 6 || !refused || panicked == nil || !strings.Contains(fmt.Sprint(panicked), "modify limit") {
		return fmt.Errorf("at most %d at once (want 2), %d ran (want 6), TryGo refused at the limit: %v, SetLimit while running panicked: %v", most, ran, refused, panicked)
	}
	if !g.TryGo(func() error { return nil }) {
		return fmt.Errorf("TryGo refused with no function running")
	}
	g.Wait()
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

// Verifies: [first-error-cancels] [real-is-errgroup]
// Fails if: in either World, Wait doesn't return the first error after
// every function returned, the context doesn't end at the first error
// with it as the cause, or (no failure) doesn't end when Wait returns.
func TestFirstErrorCancels(t *testing.T) { both(t, firstError) }

// Verifies: [limit-holds] [real-is-errgroup]
// Fails if: in either World, more than the limit run at once, a function
// doesn't run, TryGo doesn't refuse at the limit (or refuses below it),
// or SetLimit doesn't panic while functions run.
func TestLimitHolds(t *testing.T) { both(t, limit) }

// zero: a zero Group, as errgroup's zero Group is used; with a limit of
// one, a second TryGo is refused.
func zero(w *dst.World, u time.Duration) error {
	var g errgroup.Group
	var mu dst.Mutex
	ran := 0
	for i := range 3 {
		g.Go(func() error {
			w.Sleep(u)
			mu.Lock()
			ran++
			mu.Unlock()
			if i == 1 {
				return errA
			}
			return nil
		})
	}
	if err := g.Wait(); err != errA || ran != 3 {
		return fmt.Errorf("zero Group: Wait %v after %d ran, want a after 3", err, ran)
	}
	var lim errgroup.Group
	lim.SetLimit(1)
	hold := dst.MakeChan[struct{}](w, 0) // the first holds its slot until the second was tried
	first := lim.TryGo(func() error { hold.Recv(); return nil })
	second := lim.TryGo(func() error { return nil })
	hold.Close()
	lim.Wait()
	if !first || second {
		return fmt.Errorf("zero Group with limit 1: TryGo %v then %v, want true then false", first, second)
	}
	return nil
}

// Verifies: [zero-group-works]
// Fails if: in either World, a zero Group panics, doesn't run its
// functions, doesn't return the first error, or ignores its limit.
func TestZeroGroupWorks(t *testing.T) { both(t, zero) }

// Verifies: [ctx-carries-world]
// Fails if: in a simulation, the context WithContext returns does not
// carry the World of the group (dst.FromContext of it is not the
// World), or on the real World it does (it is errgroup's own there).
func TestWithContextCarriesWorld(t *testing.T) {
	err := func() error {
		w := realworld.New(realworld.Options{})
		_, ctx := errgroup.WithContext(w, context.Background())
		// On the real World the context is errgroup's own and carries
		// none: FromContext falls back to the default real World.
		if dst.FromContext(ctx) != dst.Current() {
			return fmt.Errorf("the real World: FromContext is not the default real World")
		}
		return nil
	}()
	if err != nil {
		t.Fatal(err)
	}
	dsttest.Run(t, dsttest.Options{Seeds: 3}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			_, ctx := errgroup.WithContext(w, context.Background())
			if dst.FromContext(ctx) != w {
				h.Note("wrong", "a WithContext context does not carry the World")
			}
		})
	})
}
