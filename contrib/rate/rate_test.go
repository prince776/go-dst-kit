package rate_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/contrib/rate"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/realworld"
)

// neverOverRate: four goroutines Wait (and now and then Allow) for 40
// intervals; over any stretch, at most burst + stretch/interval events,
// and (not vacuous) about that many in all. The real World's times are
// read after each grant, so scheduling jitter may fit one more event in
// a stretch there: it gets that slack; a simulation's are exact.
func neverOverRate(w *dst.World, u time.Duration) error {
	const burst = 3
	lim := rate.NewLimiter(w, rate.Every(u), burst)
	var mu dst.Mutex
	var at []time.Time
	var wg dst.WaitGroup
	start := w.Now()
	for i := range 4 {
		wg.Go(w, func() {
			for w.Now().Sub(start) < 40*u {
				got := false
				if i == 0 {
					got = lim.Allow()
					if !got {
						w.Sleep(u / 3)
					}
				} else {
					ctx, cancel := dst.WithTimeout(w, context.Background(), 10*u)
					got = lim.Wait(ctx) == nil
					cancel()
				}
				if got {
					mu.Lock()
					at = append(at, w.Now())
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	for i := range at {
		for j := i; j < len(at); j++ {
			slack := 0.0
			if !dst.Simulated(w) {
				slack = 1
			}
			if n, most := float64(j-i+1), burst+float64(at[j].Sub(at[i]))/float64(u); n > most+slack+1e-9 {
				return fmt.Errorf("%v events in %v: more than %v", n, at[j].Sub(at[i]), most)
			}
		}
	}
	if len(at) < 40 {
		return fmt.Errorf("only %d events in 40 intervals", len(at))
	}
	return nil
}

// honoursCtx: with the next token 10u away, a Wait whose deadline is 5u
// away fails at once, keeping the tokens; a Wait cancelled at 3u returns
// the context's error then, and gives its token back (Allow at 10u
// succeeds).
func honoursCtx(w *dst.World, u time.Duration) error {
	lim := rate.NewLimiter(w, rate.Every(10*u), 1)
	if !lim.Allow() {
		return fmt.Errorf("the first token")
	}
	before := lim.Tokens()
	t0 := w.Now()
	ctx, cancel := dst.WithTimeout(w, context.Background(), 5*u)
	err := lim.Wait(ctx)
	cancel()
	if err == nil || !strings.Contains(err.Error(), "would exceed context deadline") || w.Now().Sub(t0) > u || lim.Tokens() < before-0.2 {
		return fmt.Errorf("a wait past the deadline: %v after %v, tokens %v then %v", err, w.Now().Sub(t0), before, lim.Tokens())
	}
	ctx, cancel = dst.WithCancel(w, context.Background())
	w.Go(func() { w.Sleep(3 * u); cancel() })
	t0 = w.Now()
	err = lim.Wait(ctx)
	if err != context.Canceled || w.Now().Sub(t0) > 5*u {
		return fmt.Errorf("a cancelled wait: %v after %v", err, w.Now().Sub(t0))
	}
	w.Sleep(10*u - w.Now().Sub(t0) + u)
	if !lim.Allow() {
		return fmt.Errorf("the cancelled wait kept its token")
	}
	return nil
}

func both(t *testing.T, scenario func(*dst.World, time.Duration) error) {
	t.Helper()
	if err := scenario(realworld.New(realworld.Options{}), 20*time.Millisecond); err != nil {
		t.Fatalf("real: %v", err)
	}
	dsttest.Run(t, dsttest.Options{Seeds: 30, Faults: fault.Mix{}, FaultPhase: 5 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var err error
		h.Go(func(w *dst.World) { err = scenario(w, 50*time.Millisecond) })
		h.Final("the scenario", func(*dst.World) error { return err })
	})
}

// Verifies: [never-over-rate] [real-is-x-time]
// Fails if: in either World, over some stretch more events are granted
// than burst + stretch·rate, or far fewer than that in all (vacuous).
func TestNeverOverRate(t *testing.T) { both(t, neverOverRate) }

// Verifies: [wait-honours-ctx] [real-is-x-time]
// Fails if: in either World, a wait that would pass the deadline waits
// or takes the tokens, or a cancelled wait doesn't return the context's
// error when cancelled, or keeps its token.
func TestWaitHonoursCtx(t *testing.T) { both(t, honoursCtx) }
