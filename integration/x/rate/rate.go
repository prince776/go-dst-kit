// Package rate is golang.org/x/time/rate for a World. The token bucket is
// x/time's own: every call is its time-taking form (AllowN, ReserveN,
// TokensAt) at the World's time, so the arithmetic is the library's, not
// a copy. Only the wait differs: in a simulated World, Wait sleeps on a
// World timer instead of a real one, which would stall the simulation
// (the stall watcher's example: examples/mistakes/escapes).
//
//	lim := rate.NewLimiter(w, rate.Every(time.Second), 5) // instead of rate.NewLimiter(...)
//
// Verified:
//   - [never-over-rate] Over any stretch of World time T, a Limiter grants
//     at most b + T·r events (Allow, Reserve and Wait together): exactly
//     in a simulation. In the real World the bound is x/time's own,
//     which concurrent callers can pass by a little: a caller that
//     reaches the limiter with an earlier clock reading than the last
//     one moves its clock back, and the time between the two readings
//     is credited twice.
//   - [wait-honours-ctx] Wait returns the context's error when it ends
//     first, at once (without waiting) when the wait would pass the
//     context's deadline, and in both cases gives back its tokens.
//   - [real-is-x-time] In the real World every method is x/time's
//     (WaitN its own WaitN).
//
// Depends on: dst, golang.org/x/time/rate
package rate

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/time/rate"

	"github.com/prince776/go-dst-kit/dst"
)

// Limit, Inf, Every and Reservation are x/time's.
type (
	Limit       = rate.Limit
	Reservation = rate.Reservation
)

// Inf is the infinite rate limit.
const Inf = rate.Inf

// Every converts a minimum time interval between events to a Limit.
func Every(interval time.Duration) Limit { return rate.Every(interval) }

// Limiter is rate.Limiter on the World's clock.
type Limiter struct {
	w *dst.World
	l *rate.Limiter
}

// NewLimiter returns a Limiter allowing events up to rate r, with bursts
// of at most b tokens.
func NewLimiter(w *dst.World, r Limit, b int) *Limiter {
	return &Limiter{w: w, l: rate.NewLimiter(r, b)}
}

// Limit, Burst and Tokens are rate.Limiter's.
func (l *Limiter) Limit() Limit    { return l.l.Limit() }
func (l *Limiter) Burst() int      { return l.l.Burst() }
func (l *Limiter) Tokens() float64 { return l.l.TokensAt(l.w.Now()) }

// SetLimit and SetBurst change the limiter, as of now.
func (l *Limiter) SetLimit(r Limit) { l.l.SetLimitAt(l.w.Now(), r) }
func (l *Limiter) SetBurst(b int)   { l.l.SetBurstAt(l.w.Now(), b) }

// Allow reports whether an event may happen now; AllowN, n events.
func (l *Limiter) Allow() bool       { return l.l.AllowN(l.w.Now(), 1) }
func (l *Limiter) AllowN(n int) bool { return l.l.AllowN(l.w.Now(), n) }

// Reserve reserves a token for later; ReserveN, n tokens. The
// Reservation's Delay and Cancel read the real clock: use DelayFrom and
// CancelAt with w.Now() in simulated code.
func (l *Limiter) Reserve() *Reservation       { return l.l.ReserveN(l.w.Now(), 1) }
func (l *Limiter) ReserveN(n int) *Reservation { return l.l.ReserveN(l.w.Now(), n) }

// Wait waits for a token; WaitN, for n.
func (l *Limiter) Wait(ctx context.Context) error { return l.WaitN(ctx, 1) }

// WaitN blocks until n events may happen, or ctx ends (its error), or the
// wait would pass ctx's deadline (an error, at once). It fails if n
// exceeds the burst. Tokens a failed wait reserved are given back.
func (l *Limiter) WaitN(ctx context.Context, n int) error {
	if !dst.Simulated(l.w) {
		return l.l.WaitN(ctx, n)
	}
	// x/time's wait, with the World's clock and timer.
	burst, limit := l.l.Burst(), l.l.Limit()
	if n > burst && limit != Inf {
		return fmt.Errorf("rate: Wait(n=%d) exceeds limiter's burst %d", n, burst)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	now := l.w.Now()
	r := l.l.ReserveN(now, n)
	if !r.OK() {
		return fmt.Errorf("rate: Wait(n=%d) exceeds limiter's burst %d", n, burst)
	}
	delay := r.DelayFrom(now)
	if deadline, ok := ctx.Deadline(); ok && now.Add(delay).After(deadline) {
		r.CancelAt(now)
		return fmt.Errorf("rate: Wait(n=%d) would exceed context deadline", n)
	}
	if delay == 0 {
		return nil
	}
	t := l.w.NewTimer(delay)
	defer t.Stop()
	var err error
	dst.Select2(l.w, dst.OnRecv(t.C, nil), dst.OnDone(ctx, func() {
		r.CancelAt(l.w.Now())
		err = ctx.Err()
	}))
	return err
}
