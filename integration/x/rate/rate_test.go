package rate_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/integration/x/rate"
	"github.com/prince776/go-dst-kit/realworld"
)

// neverOverRate: four goroutines Wait (and now and then Allow) for 40
// intervals; over any stretch, at most burst + stretch/interval events,
// and (not vacuous) about that many in all. The real World's times are
// read after each grant, at a moment the machine chooses, so there a
// stretch counts the grants asked for and seen wholly inside it; a
// simulation's times are exact.
func neverOverRate(w *dst.World, u time.Duration) error {
	const burst = 3
	lim := rate.NewLimiter(w, rate.Every(u), burst)
	var mu dst.Mutex
	var at, asked []time.Time // when each grant was seen, and when it was asked for
	var wg dst.WaitGroup
	start := w.Now()
	for i := range 4 {
		wg.Go(w, func() {
			for w.Now().Sub(start) < 40*u {
				got, before := false, w.Now()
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
					at, asked = append(at, w.Now()), append(asked, before)
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	if most := burst + 40 + 4*10; len(at) > 2*most { // 40 intervals, and each goroutine's last wait
		return fmt.Errorf("%d events in about 40 intervals: far more than %d", len(at), most)
	}
	if !dst.Simulated(w) {
		// A real machine reads the clock some time after the grant, and
		// may stall a goroutine anywhere. What holds whatever it does: a
		// grant was made between its asked and its at, so the grants
		// wholly inside a stretch are at most burst + stretch/interval.
		//
		// Plus what x/time/rate itself gives away under concurrency,
		// which is the real World's limiter ([real-is-x-time]): each
		// caller reads the clock, then takes the limiter's lock, and one
		// that gets the lock with an earlier reading than the last moves
		// the limiter's "last" back to it (advance, reserveN), so the
		// time between the two readings is credited twice. Four callers
		// on a loaded machine lose microseconds to milliseconds that way
		// (CI: 7 grants in 79.988ms, 12µs short of the 80ms a strict
		// bucket needs). slack is that, as tokens: two intervals' worth
		// in any stretch, far below what a limiter at the wrong rate
		// gives (at 1.5x, two tokens extra every four intervals).
		const slack = 2
		for i := range at {
			for j := range at {
				from, to := asked[i], at[j]
				if to.Before(from) {
					continue
				}
				n := 0
				for k := range at {
					if !asked[k].Before(from) && !at[k].After(to) {
						n++
					}
				}
				if most := burst + float64(to.Sub(from))/float64(u); float64(n) > most+slack {
					return fmt.Errorf("%d events asked for and granted within %v: more than %v, even with %d for x/time/rate's clock readings out of order", n, to.Sub(from), most, slack)
				}
			}
		}
		// Not vacuous: tokens come for 40 intervals, and a stall longer
		// than the burst loses some, so about half is the floor here.
		if len(at) < 20 {
			return fmt.Errorf("only %d events in 40 intervals", len(at))
		}
		return nil
	}
	for i := range at {
		for j := i; j < len(at); j++ {
			if n, most := float64(j-i+1), burst+float64(at[j].Sub(at[i]))/float64(u); n > most+1e-9 {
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
	// "At once" and "when cancelled" are exact in a simulation. On a real
	// machine they are: well before the deadline (5u) it would otherwise
	// wait for, and before the token (10u) it would otherwise get.
	atOnce, whenCancelled := u, 5*u
	if !dst.Simulated(w) {
		atOnce, whenCancelled = 4*u, 9*u
	}
	if err == nil || !strings.Contains(err.Error(), "would exceed context deadline") || w.Now().Sub(t0) > atOnce || lim.Tokens() < before-0.2 {
		return fmt.Errorf("a wait past the deadline: %v after %v, tokens %v then %v", err, w.Now().Sub(t0), before, lim.Tokens())
	}
	ctx, cancel = dst.WithCancel(w, context.Background())
	w.Go(func() { w.Sleep(3 * u); cancel() })
	t0 = w.Now()
	err = lim.Wait(ctx)
	if err != context.Canceled || w.Now().Sub(t0) > whenCancelled {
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
	// ExactTime: the scenario is a timetable, its steps a few ms apart.
	dsttest.Run(t, dsttest.Options{ExactTime: true, Seeds: 30, Faults: fault.Mix{}, FaultPhase: 5 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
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
