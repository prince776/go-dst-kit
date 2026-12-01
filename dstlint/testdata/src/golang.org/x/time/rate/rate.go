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

type Reservation struct{}

func (r *Reservation) Delay() time.Duration                { return 0 }
func (r *Reservation) DelayFrom(t time.Time) time.Duration { return 0 }
