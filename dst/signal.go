package dst

import (
	"context"
	"os"
	"os/signal"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// NotifyContext is signal.NotifyContext for a World: a copy of parent
// that is canceled when one of sigs (any signal if none) arrives, or when
// stop is called, whichever comes first; stop also stops the delivery.
// Call stop as soon as the context isn't needed.
//
// In the real World it is signal.NotifyContext(parent, sigs...). In a
// simulation, the signals are the ones a fault sends the process
// (process.terminate sends SIGTERM): the registration belongs to this
// incarnation of the process, and a crash or kill ends it. A process
// with no registration for the signal dies at once, as a Go process does
// on SIGTERM without signal.Notify ([notify-context]).
func NotifyContext(w *World, parent context.Context, sigs ...os.Signal) (ctx context.Context, stop context.CancelFunc) {
	if w.s == nil {
		ctx, stop := signal.NotifyContext(parent, sigs...)
		if sched.Active() {
			ctx = realClaim(w, parent, ctx, "NotifyContext")
		}
		return ctx, stop
	}
	c := newSimCtx(w, parent, "NotifyContext")
	unregister := w.m.Notify(sigs, func(os.Signal) { c.cancel(context.Canceled, nil) })
	return c, func() {
		unregister()
		c.cancel(context.Canceled, nil)
	}
}
