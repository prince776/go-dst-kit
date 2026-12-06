package dst

import (
	"context"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// worldKey is the context key WithWorld stores a World under; a
// simulated context (WithCancel, WithTimeout, ...) answers it with its
// own World.
type worldKey struct{}

// WithWorld returns a copy of ctx that carries w, for code that is
// handed a context.Context everywhere and no World: such code takes its
// World with FromContext instead of a new parameter on every function.
// A test puts the World in the context it hands the code under test:
//
//	h.Host("cli", func(w *dst.World) {
//		ctx := dst.WithWorld(context.Background(), w)
//		run(ctx, args)
//	})
//
// Production code whose main uses the default real World needs no
// WithWorld: a context carrying no World gives FromContext the World
// the code runs on (dst.Or(nil)), the default real one. A main that
// builds its own real World (realworld.New, with custom devices) puts
// it in the root context with WithWorld: a World put in a context
// rides it to every child context, real or simulated. Otherwise code
// using FromContext silently gets the default real World instead.
// WithWorld(ctx, nil) is ctx.
//
// A context the kit makes with a World (WithCancel, WithTimeout,
// WithDeadline and their Cause variants, NotifyContext, and through them
// dsthttp's and dstgrpc's request contexts and errgroup.WithContext)
// carries that World in a simulation, so code handed one needs no
// WithWorld. In the real World those are the context package's own
// contexts and carry none ([ctx-carries-world]).
//
// The explicit World wins: code that holds a World (a field, a
// parameter) uses it, and FromContext is for code that holds none.
// WithWorld, like the kit's context constructors, is given its World
// explicitly; in a simulation, a parent context carrying another World is
// a misuse that fails the run, and the new context carries w
// ([ctx-helper-world-wins]).
func WithWorld(ctx context.Context, w *World) context.Context {
	if w == nil {
		return ctx
	}
	if sched.Active() { // no Value walk in production
		claimCheck(w, ctx, "WithWorld")
	}
	return context.WithValue(ctx, worldKey{}, w)
}

// FromContext is the World ctx carries (WithWorld, or a simulated
// context of the kit's): the World of code that is handed a
// context.Context everywhere instead of a World. A function that has a
// context but no World takes it once, at its top, and uses it:
//
//	func upload(ctx context.Context, path string) error {
//		w := dst.FromContext(ctx)
//		data, err := dst.ReadFile(w.FS(), path)
//		...
//	}
//
// A context carrying no World (nil included) falls back as a nil World
// does, through Or(nil): outside a simulation to the default real
// World — unless main builds its own real World (realworld.New, with
// custom devices) and puts it in the root context with WithWorld;
// without that, code using FromContext silently gets the default real
// World instead — and on a simulated goroutine to its process's
// World, where the run records the site (Result.NilWorlds, marked
// Context, and a warning: the context was most likely made with
// context.Background() or TODO() instead of derived from the one the
// code was given) ([from-context-falls-back]).
//
// In production FromContext is a ctx.Value lookup plus one atomic load
// (is a simulation running?), and allocates nothing: the lookup walks
// the context's chain, about 1.5 ns per context in it past the first
// (BenchmarkFromContext on an Apple M1: 5 ns through a context made with
// WithWorld, 9 ns through a typical 4-deep chain of WithValue and
// WithCancel contexts, 6 ns through one carrying no World, against 2 ns
// for a World held in a field). A loop that runs millions of times
// takes the World once, before it ([from-context-real-cost]).
//
// The explicit World wins: code with a World in reach (a receiver's
// field, a parameter) uses it, not FromContext (dstlint's from-context
// rule reports the smell).
//
// A context carries its World to the code of that World only. In a
// simulation, FromContext fails the run (a MisuseError) when the World it
// finds isn't the calling goroutine's own: another process's or
// host's, another run's (a context kept in a
// package-level variable across seeds), or the real World on a
// simulated goroutine (a production context reaching a test). A
// goroutine the World didn't start that finds a simulated World fails
// its run, as any World operation from it does
// ([ctx-world-is-the-callers]).
func FromContext(ctx context.Context) *World {
	if ctx != nil {
		if w, _ := ctx.Value(worldKey{}).(*World); w != nil {
			if sched.Active() {
				callersWorld(w)
			}
			return w
		}
	}
	if t := sched.CurrentTask(); t != nil {
		if sw, ok := t.Machine.World.(*World); ok {
			t.Sched().NoteNilWorld(true)
			return sw
		}
	}
	return currentReal
}

// callersWorld fails the run when w, found in a context, isn't the
// calling goroutine's World ([ctx-world-is-the-callers]).
func callersWorld(w *World) {
	t := sched.CurrentTask()
	if t == nil {
		if w.s != nil {
			w.s.Reads() // a goroutine of no run fails a live one ([foreign-reads-fail])
		}
		return
	}
	own, ok := t.Machine.World.(*World)
	if !ok || own == w {
		return
	}
	var why string
	switch {
	case w.s == nil:
		why = "the real World: a context made in production code (or by realworld) reached a simulation; make the test's context with dst.WithWorld(ctx, w)"
	case w.s != t.Sched():
		why = "the World of another run: a context kept across runs in a package-level variable or a sync.Once cache? Make it per run (in the run's setup or start function)"
	default:
		why = "the World of " + w.m.Name + ": a context handed from one process to another? Each process's code takes its own World (make its context with dst.WithWorld(ctx, w) where it starts)"
	}
	t.Sched().Misuse("dst.FromContext was called by " + t.Name + " (of " + t.Machine.Name + ") with a context carrying " + why)
}

// claimCheck fails the run when parent carries a World other than w, the
// World the kit's context constructor api was given
// ([ctx-helper-world-wins]). It runs only in a simulation, or in the
// real World while one runs (sched.Active).
func claimCheck(w *World, parent context.Context, api string) bool {
	if parent == nil {
		return false
	}
	pw, _ := parent.Value(worldKey{}).(*World)
	if pw == nil || pw == w {
		return false
	}
	msg := "dst." + api + " was given " + worldName(w) + " and a context carrying " + worldName(pw) +
		": the explicit World wins (the new context carries it), but a context of one World is being used in another; derive the context from one made with this World"
	switch t := sched.CurrentTask(); {
	case t != nil:
		t.Sched().Misuse(msg)
	case w.s != nil && w.s.Live():
		w.s.Misuse(msg)
	case pw.s != nil && pw.s.Live():
		pw.s.Misuse(msg)
	}
	return true
}

// worldName describes w for a report.
func worldName(w *World) string {
	if w.s == nil {
		return "the real World"
	}
	return "the World of " + w.m.Name
}

// realClaim is a real-World context constructor's check, while a
// simulation runs: a parent carrying another World is reported, and ctx
// then carries w ([ctx-helper-world-wins]).
func realClaim(w *World, parent, ctx context.Context, api string) context.Context {
	if claimCheck(w, parent, api) {
		return context.WithValue(ctx, worldKey{}, w)
	}
	return ctx
}
