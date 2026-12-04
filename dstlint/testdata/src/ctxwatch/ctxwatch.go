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
		<-ctx.Done() //dst:ok escape: the watcher itself is reported
		cancel()
	}()
	done := ctx.Done()
	//dst:ok excused, yet it waits on a Done channel
	go func() { // want `it waits on a context`
		<-done //dst:ok escape: the watcher itself is reported
	}()
	go watch(ctx)                // want `it waits on a context`
	f := func() { <-ctx.Done() } //dst:ok escape: the watcher is what's reported
	go f()                       //dst:ok not a watcher, it says; but it is // want `it waits on a context.*\[context-watcher\]$`
	g := func() { _ = n }
	go g()      //dst:ok a goroutine that waits on no context
	go func() { //dst:ok an excused goroutine that waits on no context
		_ = n
	}()
	go func() { // want `go statement escapes the World; use w.Go \[escape\]$`
		_ = n
	}()
}

func watch(ctx context.Context) {}

func limits(ctx context.Context, now time.Time) {
	l := rate.NewLimiter(1, 1)
	l.Wait(ctx)      // want `rate.Limiter.Wait reads the real clock; use integration/x/rate's Limiter`
	l.WaitN(ctx, 2)  // want `rate.Limiter.WaitN reads the real clock`
	l.Allow()        // want `rate.Limiter.Allow reads the real clock`
	r := l.Reserve() // want `rate.Limiter.Reserve reads the real clock`
	r.Delay()        // want `rate.Reservation.Delay reads the real clock; use DelayFrom`
	r.Cancel()       // want `rate.Reservation.Cancel reads the real clock; use CancelAt\(w.Now\(\)\) \[real-clock\]`
	_ = l.Tokens()   // want `rate.Limiter.Tokens reads the real clock`
	l.SetLimit(2)    // want `rate.Limiter.SetLimit reads the real clock`
	l.SetBurst(2)    // want `rate.Limiter.SetBurst reads the real clock`
	l.AllowN(now, 1) // the time-taking forms are fine
	r.CancelAt(now)
	_ = l.TokensAt(now)
	l.SetLimitAt(now, 2)
	l.SetBurstAt(now, 2)
	l.ReserveN(now, 1).DelayFrom(now)
	_ = l.Burst()
}
