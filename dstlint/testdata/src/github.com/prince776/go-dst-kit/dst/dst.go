// Package dst is a stub of the real one, for the analyzer's tests.
package dst

import (
	"context"
	"os"
	"time"
)

type World struct{}

func (w *World) Now() time.Time                  { return time.Time{} }
func (w *World) Since(t time.Time) time.Duration { return 0 }
func (w *World) Until(t time.Time) time.Duration { return 0 }

func Current() *World { return nil }

func Or(w *World) *World { return w }

func WithWorld(ctx context.Context, w *World) context.Context { return ctx }

func FromContext(ctx context.Context) *World { return nil }

func (w *World) Yield() {}

func (w *World) Sleep(d time.Duration)          {}
func (w *World) Go(fn func())                   {}
func Logf(w *World, format string, args ...any) {}

func Buggify(w *World, name string) bool { return false }

type Mutex struct{ s int }

func (m *Mutex) Lock()   {}
func (m *Mutex) Unlock() {}

type RWMutex struct{ s int }

type WaitGroup struct{ s int }

type Once struct{ m Mutex }

type Cond struct{ s int }

func NewCond(any) *Cond { return &Cond{} }

type Pool struct {
	New func() any
}

func (p *Pool) Get() any { return nil }

type Chan[T any] struct{ c chan T }

func MakeChan[T any](w *World, n int) Chan[T] { return Chan[T]{} }

type Timer struct{ C Chan[int] }

type Ticker struct{ C Chan[int] }

type Rand interface{ IntN(n int) int }

func (w *World) Rand() Rand { return nil }

// Step is a stop point inside a Call's operation.
func Step(w *World, name string) error { return nil }

// Errors are what a fault point's caller sees.
type Errors struct {
	Before func() error
	After  func() error
}

// Call runs op behind the fault point name, handing it the operation's
// context.
func Call[T any](w *World, ctx context.Context, name string, errs Errors, op func(ctx context.Context) (T, error)) (T, error) {
	return op(ctx)
}

type Int64 struct{ v int64 }

func (x *Int64) Add(d int64) int64 { return 0 }

func WithCancel(w *World, parent context.Context) (context.Context, context.CancelFunc) {
	return parent, func() {}
}

func WithTimeout(w *World, parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return parent, func() {}
}

func NotifyContext(w *World, parent context.Context, sigs ...os.Signal) (context.Context, context.CancelFunc) {
	return parent, func() {}
}
