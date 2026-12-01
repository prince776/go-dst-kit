// Package rate is a stub of golang.org/x/time/rate's API for the tests.
package rate

import (
	"context"
	"time"
)

type Limit float64

type Limiter struct{}

func NewLimiter(r Limit, b int) *Limiter                    { return &Limiter{} }
func (l *Limiter) Wait(ctx context.Context) error           { return nil }
func (l *Limiter) WaitN(ctx context.Context, n int) error   { return nil }
func (l *Limiter) Allow() bool                              { return true }
func (l *Limiter) AllowN(t time.Time, n int) bool           { return true }
func (l *Limiter) Reserve() *Reservation                    { return nil }
func (l *Limiter) ReserveN(t time.Time, n int) *Reservation { return nil }
func (l *Limiter) Burst() int                               { return 1 }
func (l *Limiter) Tokens() float64                          { return 0 }
func (l *Limiter) TokensAt(t time.Time) float64             { return 0 }
func (l *Limiter) SetLimit(r Limit)                         {}
func (l *Limiter) SetLimitAt(t time.Time, r Limit)          {}
func (l *Limiter) SetBurst(b int)                           {}
func (l *Limiter) SetBurstAt(t time.Time, b int)            {}

type Reservation struct{}

func (r *Reservation) Delay() time.Duration                { return 0 }
func (r *Reservation) DelayFrom(t time.Time) time.Duration { return 0 }
func (r *Reservation) Cancel()                             {}
func (r *Reservation) CancelAt(t time.Time)                {}
