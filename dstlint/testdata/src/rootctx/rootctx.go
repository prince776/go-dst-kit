//dst:simulated
package rootctx

import (
	"context"
	"os/signal"

	"github.com/prince776/go-dst-kit/dst"
)

type Store struct {
	w    *dst.World
	name string
}

// A context at hand: Background and TODO are reported.
func withCtx(ctx context.Context, path string) error {
	_ = context.Background()   // want `a fresh Background\(\) where the context the code was given \(ctx\) is at hand`
	_ = context.TODO()         // want `a fresh TODO\(\) where the context the code was given \(ctx\) is at hand`
	c2 := context.Background() // want `a fresh Background\(\) where the context the code was given \(ctx\) is at hand`
	_ = c2
	return nil
}

// A World at hand (a receiver field) and no context: reported, the fix
// names the World.
func (s *Store) save(path string) error {
	_ = context.Background() // want `a fresh Background\(\) where a World \(s.w\) is at hand`
	return nil
}

// A World through a parameter: reported; FromContext is not (no World in
// reach of the caller, so FromContext is the pattern).
func free(ctx context.Context) {
	w := dst.FromContext(ctx)
	_ = w
	_ = context.Background() // want `a fresh Background\(\) where the context the code was given \(ctx\) is at hand`
}

// FromContext where a World is at hand: reported.
func (s *Store) load(ctx context.Context) {
	w := dst.FromContext(ctx) // want `dst.FromContext where a World \(s.w\) is at hand`
	_ = w
}

func worldParam(w *dst.World, ctx context.Context) {
	w2 := dst.FromContext(ctx) // want `dst.FromContext where a World \(w\) is at hand`
	_ = w2
}

// Neither a context nor a World in reach: not reported.
func none() {
	_ = context.Background()
}

// A context is in reach but FromContext is the pattern: not reported.
func fromCtxOnly(ctx context.Context) *dst.World {
	return dst.FromContext(ctx)
}

// Excused with //dst:ok naming the rule.
func excused(ctx context.Context) {
	_ = context.Background() //dst:ok root-context: a detached probe context, by design
	_ = dst.FromContext(ctx) //dst:ok the function holds no World
}

// A root context handed to a kit constructor (or signal.NotifyContext,
// which the escape rule owns) is the constructor pattern: not reported.
func (s *Store) refresh(ctx context.Context) {
	c, cancel := dst.WithTimeout(s.w, context.Background(), 0)
	_ = c
	cancel()
	c2 := dst.WithWorld(context.Background(), s.w)
	_ = c2
	n, stop := dst.NotifyContext(s.w, context.Background())
	_ = n
	stop()
	_, stop2 := signal.NotifyContext(context.Background()) // want `os/signal.NotifyContext escapes the World; use dst.NotifyContext`
	stop2()
}
