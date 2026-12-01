//dst:simulated

package ctxwatch

import (
	"context"
	"time"

	"golang.org/x/time/rate"
)

func cancel() {}

func watchers(ctx context.Context, n int) {
	//dst:ok excused, yet it waits on a context
	go func() { // want `go statement escapes the World; use w.Go: it waits on a context`
		<-ctx.Done() //dst:ok
		cancel()
	}()
	done := ctx.Done()
	//dst:ok excused, yet it waits on a Done channel
	go func() { // want `it waits on a context`
		<-done //dst:ok
	}()
	go watch(ctx) // want `it waits on a context`
	go func() {   //dst:ok an excused goroutine that waits on no context
		_ = n
	}()
	go func() { // want `go statement escapes the World; use w.Go$`
		_ = n
	}()
}

func watch(ctx context.Context) {}

func limits(ctx context.Context, now time.Time) {
	l := rate.NewLimiter(1, 1)
	l.Wait(ctx)      // want `rate.Limiter.Wait reads the real clock; use contrib/rate's Limiter`
	l.WaitN(ctx, 2)  // want `rate.Limiter.WaitN reads the real clock`
	l.Allow()        // want `rate.Limiter.Allow reads the real clock`
	r := l.Reserve() // want `rate.Limiter.Reserve reads the real clock`
	r.Delay()        // want `rate.Reservation.Delay reads the real clock; use DelayFrom`
	l.AllowN(now, 1) // the time-taking forms are fine
	l.ReserveN(now, 1).DelayFrom(now)
	_ = l.Burst()
}
