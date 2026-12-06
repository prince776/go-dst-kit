package dst_test

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

type ctxKey struct{}

// Verifies: [ctx-carries-world]
// Fails if: FromContext of a context made with WithWorld (or a
// context.WithValue or WithCancel child of one) isn't its World, or
// WithWorld(ctx, nil) isn't ctx; or, in a simulation, a context made by
// WithCancel, WithCancelCause, WithTimeout, WithTimeoutCause,
// WithDeadline, WithDeadlineCause or NotifyContext (or a standard child
// of one) doesn't carry the World it was made with; or (negative) a
// context made on machine a reads as machine b's.
func TestCtxCarriesWorld(t *testing.T) {
	real := dst.Current()
	bg := context.Background()
	ctx := dst.WithWorld(bg, real)
	if dst.FromContext(ctx) != real || dst.FromContext(context.WithValue(ctx, ctxKey{}, 1)) != real {
		t.Fatal("a WithWorld context doesn't carry the real World")
	}
	if dst.WithWorld(bg, nil) != bg {
		t.Fatal("WithWorld(ctx, nil) isn't ctx")
	}

	sim := simworld.New(simworld.Options{Seed: 1})
	a := sim.AddMachine("a", simworld.MachineOptions{})
	b := sim.AddMachine("b", simworld.MachineOptions{})
	var bad []string
	check := func(m *simworld.Machine) {
		w := m.World
		w.Go(func() {
			made := map[string]context.Context{}
			var cancels []func()
			add := func(name string, c context.Context, cancel func()) {
				made[name], cancels = c, append(cancels, cancel)
			}
			c, cancel := dst.WithCancel(w, bg)
			add("WithCancel", c, cancel)
			cc, ccancel := dst.WithCancelCause(w, bg)
			add("WithCancelCause", cc, func() { ccancel(nil) })
			c, cancel = dst.WithTimeout(w, bg, time.Hour)
			add("WithTimeout", c, cancel)
			c, cancel = dst.WithTimeoutCause(w, bg, time.Hour, errors.New("x"))
			add("WithTimeoutCause", c, cancel)
			c, cancel = dst.WithDeadline(w, bg, w.Now().Add(time.Hour))
			add("WithDeadline", c, cancel)
			c, cancel = dst.WithDeadlineCause(w, bg, w.Now().Add(time.Hour), errors.New("x"))
			add("WithDeadlineCause", c, cancel)
			c, cancel = dst.NotifyContext(w, bg, syscall.SIGTERM)
			add("NotifyContext", c, cancel)
			std, stdCancel := context.WithCancel(context.WithValue(made["WithTimeout"], ctxKey{}, 1))
			add("a standard child", std, stdCancel)
			c, cancel = dst.WithCancel(w, dst.WithWorld(bg, w))
			add("WithCancel of a WithWorld", c, cancel)
			for name, c := range made {
				if got := dst.FromContext(c); got != w {
					bad = append(bad, name+" on "+m.Name+" doesn't carry its World")
				}
				if dst.FromContext(c) == other(a, b, m).World {
					bad = append(bad, name+" on "+m.Name+" carries the other machine's World")
				}
			}
			for _, cancel := range cancels {
				cancel()
			}
		})
	}
	res := sim.Run(func(w *dst.World) {
		check(a)
		check(b)
		w.Sleep(time.Millisecond)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if sites := sim.S.NilWorlds(); len(sites) > 0 {
		t.Fatalf("a kit-made context fell back instead of carrying its World: %+v", sites)
	}
	if len(bad) > 0 {
		t.Fatal(strings.Join(bad, "\n"))
	}
}

func other(a, b, m *simworld.Machine) *simworld.Machine {
	if m == a {
		return b
	}
	return a
}

// misuse runs main on machine a of a simulation with machines a and b,
// and returns the run's error.
func misuse(main func(a, b *simworld.Machine)) error {
	sim := simworld.New(simworld.Options{Seed: 1})
	a := sim.AddMachine("a", simworld.MachineOptions{})
	b := sim.AddMachine("b", simworld.MachineOptions{})
	return sim.Run(func(w *dst.World) {
		main(a, b)
		w.Sleep(time.Millisecond)
	}).Err
}

func wantMisuse(t *testing.T, what string, err error, words ...string) {
	t.Helper()
	var me *sched.MisuseError
	if !errors.As(err, &me) {
		t.Errorf("%s: got %v, want a MisuseError", what, err)
		return
	}
	for _, word := range words {
		if !strings.Contains(err.Error(), word) {
			t.Errorf("%s: %v doesn't say %q", what, err, word)
		}
	}
}

// Verifies: [ctx-world-is-the-callers]
// Fails if: FromContext, on a goroutine of machine b, of a context
// carrying machine a's World, of a context carrying the real World, or of
// a context kept from another run, doesn't fail the run with a
// MisuseError naming the cause; or a goroutine no World started that
// finds a simulated World of a live run doesn't fail it; or (negative)
// FromContext on the context's own machine (its main goroutine, one it
// started, after a sleep) fails the run.
func TestCtxWorldIsTheCallers(t *testing.T) {
	bg := context.Background()
	real := dst.Current() // the real World: no simulation runs here
	ok := misuse(func(a, _ *simworld.Machine) {
		ctx := dst.WithWorld(bg, a.World)
		a.World.Go(func() {
			a.World.Sleep(time.Microsecond)
			var wg dst.WaitGroup
			wg.Go(a.World, func() { _ = dst.FromContext(ctx).Now() })
			wg.Wait()
			_ = dst.FromContext(ctx)
		})
	})
	if ok != nil {
		t.Fatalf("FromContext on the context's own machine: %v", ok)
	}

	err := misuse(func(a, b *simworld.Machine) {
		ctx := dst.WithWorld(bg, a.World)
		b.World.Go(func() { _ = dst.FromContext(ctx) })
	})
	wantMisuse(t, "another machine's World", err, "dst.FromContext", "the World of a", "of b")

	err = misuse(func(a, _ *simworld.Machine) {
		ctx := dst.WithWorld(bg, real)
		a.World.Go(func() { _ = dst.FromContext(ctx) })
	})
	wantMisuse(t, "the real World", err, "the real World")

	var kept context.Context
	if err := misuse(func(a, _ *simworld.Machine) { kept = dst.WithWorld(bg, a.World) }); err != nil {
		t.Fatal(err)
	}
	err = misuse(func(a, _ *simworld.Machine) {
		a.World.Go(func() { _ = dst.FromContext(kept) })
	})
	wantMisuse(t, "another run's World", err, "another run")

	err = misuse(func(a, _ *simworld.Machine) {
		ctx := dst.WithWorld(bg, a.World)
		a.World.Go(func() {
			done := make(chan struct{})
			go func() { _ = dst.FromContext(ctx); close(done) }() //dst:ok the foreign goroutine under test
			<-done                                                //dst:ok
		})
	})
	wantMisuse(t, "a goroutine the World didn't start", err, "didn't start")
}

// Verifies: [ctx-helper-world-wins]
// Fails if: in a simulation, a kit context constructor (WithCancel,
// WithTimeout, WithWorld, NotifyContext, ...) given World a and a parent
// carrying machine b's World doesn't fail the run naming both; or, in
// the real World while a simulation runs, given the real World and a
// parent carrying a simulated World, it doesn't fail that run, or its
// context doesn't carry the real World; or (negative) a parent carrying
// the same World, or none, fails a run.
func TestCtxHelperWorldWins(t *testing.T) {
	bg := context.Background()
	makers := map[string]func(w *dst.World, parent context.Context){
		"WithCancel":    func(w *dst.World, p context.Context) { _, c := dst.WithCancel(w, p); c() },
		"WithTimeout":   func(w *dst.World, p context.Context) { _, c := dst.WithTimeout(w, p, time.Hour); c() },
		"WithDeadline":  func(w *dst.World, p context.Context) { _, c := dst.WithDeadline(w, p, w.Now().Add(time.Hour)); c() },
		"NotifyContext": func(w *dst.World, p context.Context) { _, c := dst.NotifyContext(w, p); c() },
		"WithWorld":     func(w *dst.World, p context.Context) { _ = dst.WithWorld(p, w) },
	}
	for name, mk := range makers {
		err := misuse(func(a, b *simworld.Machine) {
			a.World.Go(func() {
				mk(a.World, bg)
				mk(a.World, dst.WithWorld(bg, a.World))
			})
		})
		if err != nil {
			t.Errorf("%s with a parent carrying the same World, or none: %v", name, err)
		}
		err = misuse(func(a, b *simworld.Machine) {
			a.World.Go(func() { mk(a.World, dst.WithWorld(bg, b.World)) })
		})
		wantMisuse(t, name+" with another machine's context", err, "dst."+name, "the World of a", "the World of b")
	}

	var carried *dst.World
	err := misuse(func(a, _ *simworld.Machine) {
		ctx := dst.WithWorld(bg, a.World)
		a.World.Go(func() {
			done := make(chan struct{})
			go func() { //dst:ok the real World's code, beside a live run
				c, cancel := dst.WithCancel(dst.Current(), ctx)
				carried = dst.FromContext(c)
				cancel()
				close(done)
			}()
			<-done //dst:ok
		})
	})
	wantMisuse(t, "the real WithCancel with a simulated context", err, "the real World", "the World of a")
	if carried != dst.Current() {
		t.Errorf("the real WithCancel's context carries %v, want the real World", carried)
	}
}

// Verifies: [from-context-falls-back]
// Fails if: FromContext of a context carrying no World (context.Background(),
// or nil), on a simulated goroutine, is not that process
// World, or the run does not record the site marked Context; or FromContext
// outside a simulation is not the real World or records anything; or (negative)
// FromContext of a context carrying a World records something.
func TestFromContextFallsBack(t *testing.T) {
	bg := context.Background()
	real := dst.Current()
	if got := dst.FromContext(bg); got != real {
		t.Fatal("outside a simulation, FromContext of a context carrying no World is not the real World")
	}
	sim := simworld.New(simworld.Options{Seed: 1})
	a := sim.AddMachine("a", simworld.MachineOptions{})
	var got, viaNil *dst.World
	res := sim.Run(func(w *dst.World) {
		a.World.Go(func() {
			got = dst.FromContext(bg)     // the site the run records
			viaNil = dst.FromContext(nil) // and nil
			_ = dst.FromContext(dst.WithWorld(bg, a.World))
		})
		w.Sleep(time.Millisecond)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if got != a.World || viaNil != a.World {
		t.Errorf("on a simulated goroutine FromContext fell back to %v, %v, want the machine World", got, viaNil)
	}
	sites := sim.S.NilWorlds()
	if len(sites) != 2 {
		t.Fatalf("NilWorlds = %+v, want the two fallback sites", sites)
	}
	for _, s := range sites {
		if !s.Context {
			t.Errorf("site %s is not marked Context", s.Site)
		}
		if !strings.Contains(s.Site, "TestFromContextFallsBack") {
			t.Errorf("site %q does not name the test function", s.Site)
		}
	}
}

// countCtx counts its Value calls.
type countCtx struct {
	context.Context
	n *int
}

func (c countCtx) Value(k any) any { *c.n++; return c.Context.Value(k) }

// Verifies: [from-context-real-cost]
// Fails if: in the real World, with no simulation running, FromContext
// allocates, or asks its context for more than one Value lookup, or
// isn't the real World for a context carrying none.
func TestFromContextRealCost(t *testing.T) {
	n := 0
	var ctx context.Context = countCtx{context.Background(), &n} // boxed once: the interface argument, not FromContext, owns any copy
	if dst.FromContext(ctx) != dst.Current() {
		t.Fatal("FromContext of a context carrying no World isn't the real World")
	}
	if n != 1 {
		t.Fatalf("FromContext made %d Value lookups, want 1", n)
	}
	chain, cancel := context.WithCancel(context.WithValue(dst.WithWorld(context.Background(), dst.Current()), ctxKey{}, 1))
	defer cancel()
	if allocs := testing.AllocsPerRun(100, func() { _ = dst.FromContext(chain) }); allocs != 0 {
		t.Fatalf("FromContext allocates %v times", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = dst.FromContext(ctx) }); allocs != 0 {
		t.Fatalf("FromContext of a context carrying none allocates %v times", allocs)
	}
}

// BenchmarkFromContext is FromContext's production cost: a context
// chain of the usual depth (a World, a value, a cancel, a timeout), and
// one with no World (the fallback), against a World held in a field.
func BenchmarkFromContext(b *testing.B) {
	bg := context.Background()
	world := dst.WithWorld(bg, dst.Current())
	valued := context.WithValue(world, ctxKey{}, 1)
	canceled, cancel := context.WithCancel(valued)
	defer cancel()
	deep, cancel2 := context.WithTimeout(canceled, time.Hour)
	defer cancel2()
	none, cancel3 := context.WithTimeout(context.WithValue(bg, ctxKey{}, 1), time.Hour)
	defer cancel3()
	var sink *dst.World
	b.Run("depth=1", func(b *testing.B) {
		for b.Loop() {
			sink = dst.FromContext(world)
		}
	})
	b.Run("depth=4", func(b *testing.B) {
		for b.Loop() {
			sink = dst.FromContext(deep)
		}
	})
	b.Run("none,depth=3", func(b *testing.B) {
		for b.Loop() {
			sink = dst.FromContext(none)
		}
	})
	s := struct{ w *dst.World }{dst.Current()}
	b.Run("field", func(b *testing.B) {
		for b.Loop() {
			sink = s.w
		}
	})
	_ = sink
}

// Verifies: [ctx-carries-world]
// Fails if: a real World main built (realworld.New, not the default)
// put in a context with WithWorld is not what FromContext returns,
// with no simulation running, or is lost through a std
// context.WithCancel or context.WithTimeout child of it.
func TestWithWorldCarriesACustomRealWorld(t *testing.T) {
	w := realworld.New(realworld.Options{})
	ctx := dst.WithWorld(context.Background(), w)
	if got := dst.FromContext(ctx); got != w {
		t.Fatalf("FromContext of a WithWorld context = %v, want the World put in it", got)
	}
	cancelChild, cancel := context.WithCancel(ctx)
	defer cancel()
	if got := dst.FromContext(cancelChild); got != w {
		t.Fatalf("FromContext of a std WithCancel child = %v, want the World put in the root", got)
	}
	timeoutChild, stop := context.WithTimeout(cancelChild, time.Second)
	defer stop()
	if got := dst.FromContext(timeoutChild); got != w {
		t.Fatalf("FromContext of a std WithTimeout child of a WithCancel child = %v, want the World put in the root", got)
	}
	// The point of WithWorld in production: without it, FromContext
	// silently gets the default real World, not this one.
	if got := dst.FromContext(context.Background()); got == w {
		t.Fatal("FromContext of a plain context returned the custom World")
	}
}
