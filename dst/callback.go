package dst

import (
	"context"

	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Callback runs fn, a function of the program's that a fake calls back
// from inside an operation it runs for Call (a walk's visitor, an
// io.Writer it copies into, a watcher): for race detection, fn is the
// program's code, not the fake's. ctx is the operation's context.
//
// Race detection (dsttest's Options.Race) treats a fake's operation as
// device code, a device's internals, whose races with each other it
// drops. A program callback the operation calls would be judged the
// same, and a race between two of the program's callbacks, or a
// goroutine one starts, would go unreported. Callback marks fn as the
// program's again, as the World's own FS does for a callback the program
// passes to a device (WalkDir's visitor, the writer of a WriteTo):
// goroutines fn starts are the program's, and a Call fn makes is a fake's
// operation again.
//
//	func (f *fakeStore) Walk(ctx context.Context, fn func(key string)) {
//		for _, k := range f.keys() {
//			dst.Callback(ctx, func() { fn(k) })
//		}
//	}
//
// Use it in test code (a fake), never in production code. In the real
// World, and in a simulated one without race detection, it calls fn and
// does nothing else: no allocation, no yield, no random draw.
//
// Verified:
//   - [callback-program-code] With race detection on, a program callback
//     a fake's operation runs through Callback is the program's code: a
//     race between two such callbacks, or goroutines one started, is
//     reported as the same program's race through a device's World-layer
//     callback is (the corpus's fake twins of copy-fanin and walk-spawn
//     get their device twins' verdicts), with or without a service host.
//   - [callback-off-free] In the real World, and in a simulated one with
//     race detection off, Callback calls fn once and allocates nothing.
func Callback(ctx context.Context, fn func()) {
	if !sched.RaceSim() {
		fn()
		return
	}
	callbackRace(ctx, fn)
}

// callbackRace is Callback under race detection: fn inside the program's
// marker, the task's device-call depth reset around it.
func callbackRace(ctx context.Context, fn func()) {
	var s *sched.Scheduler
	if ctx != nil {
		if w, _ := ctx.Value(worldKey{}).(*World); w != nil {
			s = w.s
		}
	}
	if s == nil {
		if t := sched.CurrentTask(); t != nil {
			s = t.Sched()
		}
	}
	if s == nil { // the real World
		fn()
		return
	}
	defer s.ProgLeave(s.ProgEnter())
	devmark.Prog(fn)
}
