package dsttest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/internal/openedprog"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// envLeaser is a real user-written device (dsttest.Device): it registers
// each lease with dst.Opened through the World its sim.Env gave it, not
// through a process's World.
type envLeaser struct{ env sim.Env }

func (d *envLeaser) Acquire(name string) (openedprog.Lease, error) {
	l := &lease{}
	l.track = dst.Opened(d.env.World(), "lease", name, l)
	return l, nil
}

// Verifies: [opened-device-world]
// A device made with dsttest.Device that registers what it hands out
// through its own World (sim.Env.World()), the natural code, is tracked like
// a process's: the program that drops a lease is reported (kind, name,
// host, program site), one that releases it is not.
// Fails if: the dropped lease passes the seed, or its report lacks the
// kind, name, host or openedprog.TakeLease, or the released twin fails or
// records no close.
func TestOpenedDeviceOwnWorld(t *testing.T) {
	run := func(leak bool) Result {
		return runSeed(1, openedOpts(), func(h *Harness) {
			h.Host("app", func(w *dst.World) {
				_ = openedprog.TakeLease(dst.Device[openedprog.Leaser](w, "leaser"), "l1", leak)
				w.Sleep(time.Hour)
			}, Device("leaser", func(env sim.Env) *envLeaser { return &envLeaser{env} }))
		}, nil)
	}
	le := asLeak(run(true).Err)
	if le == nil {
		t.Fatal("the lease a device handed out through its own World and the program dropped was not reported")
	}
	for _, want := range []string{`lease "l1", host app incarnation 0`, "openedprog.TakeLease"} {
		if !strings.Contains(le.Message, want) {
			t.Errorf("the report lacks %q:\n%s", want, le.Message)
		}
	}
	twin := run(false)
	if twin.Err != nil || twin.leaks.Closed < 1 {
		t.Errorf("the released twin: err %v, leaks %+v", twin.Err, twin.leaks)
	}
}

// timerLeaser opens a lease from a timer callback, where no program task
// runs.
type timerLeaser struct {
	env  sim.Env
	held *lease
}

func (d *timerLeaser) Start(drop bool) {
	d.env.After(10*time.Millisecond, func() {
		l := &lease{}
		l.track = dst.Opened(d.env.World(), "lease", "timer", l)
		if !drop {
			d.held = l
		}
	})
}

// Verifies: [opened-owner]
// Where no program task is running (a device's timer callback), the
// resource belongs to the device's own machine, reported under the device's
// host; a lease the device still holds is not a leak.
// Fails if: a dropped lease opened in a timer callback is not reported, or
// is reported under a host other than the device's, or a held one is.
func TestOpenedNoTaskOwner(t *testing.T) {
	run := func(drop bool) Result {
		return runSeed(1, openedOpts(), func(h *Harness) {
			h.Host("app", func(w *dst.World) {
				dst.Device[*timerLeaser](w, "timer").Start(drop)
				w.Sleep(time.Hour)
			}, Device("timer", func(env sim.Env) *timerLeaser { return &timerLeaser{env: env} }))
		}, nil)
	}
	le := asLeak(run(true).Err)
	if le == nil || !strings.Contains(le.Message, `lease "timer", host app incarnation 0`) {
		t.Fatalf("the lease dropped in a timer callback: %v", run(true).Err)
	}
	if err := run(false).Err; err != nil {
		t.Errorf("a lease the device still holds was reported: %v", err)
	}
}

// Verifies: [opened-owner]
// The owner is the goroutine that made the call, never the machine of the
// World the wrapper was built with: a wrapper built with host "first"'s
// World and used from host "app" reports "app"; app's kill drops what it
// held, though the wrapper is first's; a device bound to first's World
// and called from app reports app too.
// Fails if: a leak is reported under host first, or a reader held at app's
// kill is reported (it was not dropped by the kill), or the device's lease
// is reported under another host.
func TestOpenedOwnerIsTheCaller(t *testing.T) {
	for _, svc := range []bool{false, true} {
		rg := newRig('A', svc, 0)
		name := map[bool]string{false: "inline", true: "service"}[svc]
		t.Run(name, func(t *testing.T) {
			run := func(body func(w *dst.World, st openedprog.Store, boot int), kill bool) Result {
				var first *dst.World
				var host *Host
				_, res := openedRun(1, rg, openedOpts(), func(h *Harness) {
					h.Host("first", func(w *dst.World) { first = w; w.Sleep(time.Hour) })
					boots := 0
					host = h.Host("app", func(w *dst.World) {
						boot := boots
						boots++
						w.Sleep(time.Millisecond)      // first has started
						body(w, rg.store(first), boot) // the wrapper is first's
						w.Sleep(time.Hour)
					})
					if kill {
						h.Go(func(w *dst.World) { w.Sleep(100 * time.Millisecond); host.Processes()[0].Kill() })
					}
				})
				return res
			}
			le := asLeak(run(func(w *dst.World, st openedprog.Store, boot int) {
				_ = openedprog.ReadFirst(bgCtx(w), st, "k1", true)
			}, false).Err)
			if le == nil || !strings.Contains(le.Message, `blob reader "k1", host app incarnation 0`) || strings.Contains(le.Message, "host first") {
				t.Errorf("a wrapper built with first's World, called from app:\n%v", le)
			}
			held := run(func(w *dst.World, st openedprog.Store, boot int) {
				if boot == 0 {
					w.Go(func() { _ = openedprog.Hold(bgCtx(w), w, st, "k1") })
				}
			}, true)
			if held.Err != nil {
				t.Errorf("a reader held by app at its kill was reported: %v", held.Err)
			}
		})
	}
	var first *dst.World
	res := runSeed(1, openedOpts(), func(h *Harness) {
		h.Host("first", func(w *dst.World) { first = w; w.Sleep(time.Hour) })
		h.Host("app", func(w *dst.World) {
			w.Sleep(time.Millisecond) // first has started
			_ = openedprog.TakeLease(leaseDevice{first}, "l1", true)
			w.Sleep(time.Hour)
		})
	}, nil)
	if le := asLeak(res.Err); le == nil || !strings.Contains(le.Message, `lease "l1", host app`) {
		t.Errorf("a device bound to first's World, called from app: %v", res.Err)
	}
}

// nestedStore opens through two Calls: an outer "blob.outer" around an
// inner "inner.open", as a fake built from a client of a client is.
type nestedStore struct {
	w    *dst.World
	open func(ctx context.Context, key string) (openedprog.Reader, error)
}

func (s nestedStore) Open(ctx context.Context, key string) (openedprog.Reader, error) {
	return dst.Call(s.w, ctx, "blob.outer", dst.Errors{}, func(ctx context.Context) (openedprog.Reader, error) {
		return dst.Call(dst.FromContext(ctx), ctx, "inner.open", dst.Errors{}, func(ctx context.Context) (openedprog.Reader, error) {
			return s.open(ctx, key)
		})
	})
}

func (rg *openedRig) nested(w *dst.World) openedprog.Store {
	return nestedStore{w, rg.store(w).(storeFunc).open}
}

func failAfterOpts(prefix string) Options {
	opts := openedOpts()
	opts.Faults = fault.Enable(fault.Points)
	if prefix != "" {
		opts.Points = map[string]Point{prefix: {FailAfter: 1}}
	}
	opts.FaultPhase = 200 * time.Millisecond
	return opts
}

// Verifies: [opened-delivery]
// An inner Call inside an outer Call's operation hands what it opened up to
// the outer Call: when the outer result is discarded (FailAfter on the outer
// point) the program never got the reader, so nothing is reported; when the
// outer result is delivered, a dropped reader is a leak of the program's,
// with and without a service host.
// Fails if: a reader behind a discarded outer Call is reported, the fake
// was not reached (vacuous), or the delivered control is not reported.
func TestOpenedNestedCalls(t *testing.T) {
	for _, r := range openedRigNames {
		rg0 := newRig(r.layout, r.svc, 0)
		t.Run(rg0.name, func(t *testing.T) {
			run := func(prefix string) (Result, int) {
				rg := newRig(r.layout, r.svc, 0)
				_, res := openedRun(1, rg, failAfterOpts(prefix), oneApp(rg, func(h *Harness, w *dst.World, _ openedprog.Store, boot int) {
					for i := 0; i < 3; i++ {
						_ = openedprog.Drop(bgCtx(w), rg.nested(w), "k1")
						w.Sleep(time.Millisecond)
					}
				}))
				return res, rg.opens()
			}
			res, opens := run("blob.outer")
			if opens != 3 {
				t.Errorf("vacuous: the fake opened %d readers, want 3", opens)
			}
			if res.Err != nil {
				t.Errorf("readers behind a discarded outer Call were reported: %v", res.Err)
			}
			if ctl, _ := run(""); asLeak(ctl.Err) == nil || !strings.Contains(ctl.Err.Error(), "host app") {
				t.Errorf("control: dropped readers of delivered nested calls: %v", ctl.Err)
			}
		})
	}
}

// goStore's fake opens its reader on a goroutine the op starts (w.Go) and
// waits for it, as an async client does.
type goStore struct{ w *dst.World }

func (s goStore) Open(ctx context.Context, key string) (openedprog.Reader, error) {
	return dst.Call(s.w, ctx, "blob.open", dst.Errors{}, func(ctx context.Context) (openedprog.Reader, error) {
		w := dst.FromContext(ctx)
		ch := dst.MakeChan[*aReader](w, 1)
		w.Go(func() {
			r := &aReader{}
			r.track = dst.Opened(w, "blob reader", key, r)
			ch.Send(r)
		})
		r, _ := ch.Recv()
		return r, nil
	})
}

// Verifies: [opened-delivery]
// Verifies: [opened-owner]
// A goroutine an op starts with w.Go hands out what the op hands out: the
// same owner (the caller, not the service host) and the same delivery (a
// discarded result registers nothing).
// Fails if: a reader opened on such a goroutine behind a FailAfter is
// reported, the one behind a delivered result is not reported, or it is
// reported under the service host.
func TestOpenedOnOpGoroutine(t *testing.T) {
	for _, svc := range []bool{false, true} {
		rg0 := newRig('A', svc, 0)
		t.Run(rg0.name, func(t *testing.T) {
			run := func(prefix string) Result {
				rg := newRig('A', svc, 0)
				_, res := openedRun(1, rg, failAfterOpts(prefix), oneApp(rg, func(h *Harness, w *dst.World, _ openedprog.Store, boot int) {
					for i := 0; i < 3; i++ {
						_ = openedprog.Drop(bgCtx(w), goStore{w}, "k1")
						w.Sleep(time.Millisecond)
					}
				}))
				return res
			}
			if res := run("blob."); res.Err != nil {
				t.Errorf("readers opened on an op's goroutine behind FailAfter were reported: %v", res.Err)
			}
			ctl := run("")
			if le := asLeak(ctl.Err); le == nil || !strings.Contains(le.Message, `blob reader "k1", host app incarnation 0`) || strings.Contains(le.Message, "host blob") {
				t.Errorf("control: delivered readers opened on an op's goroutine: %v", ctl.Err)
			}
		})
	}
}

// lazyFake starts its server loop lazily, inside its first op ("start on
// first use"), and serves every later request from that loop.
type lazyFake struct {
	started bool
	req     dst.Chan[dst.Chan[*aReader]]
}

func (f *lazyFake) Open(ctx context.Context, key string) (openedprog.Reader, error) {
	w := dst.FromContext(ctx)
	if !f.started {
		f.started = true
		f.req = dst.MakeChan[dst.Chan[*aReader]](w, 0)
		w.Go(func() { // the server loop, started inside the first op
			for {
				rep, ok := f.req.Recv()
				if !ok {
					return
				}
				r := &aReader{}
				r.track = dst.Opened(w, "blob reader", "srv", r)
				rep.Send(r)
			}
		})
	}
	rep := dst.MakeChan[*aReader](w, 1)
	f.req.Send(rep)
	r, _ := rep.Recv()
	return r, nil
}

// Verifies: [opened-delivery]
// A goroutine an op started shares that op's Call only while the Call is
// open. A fake's server loop started lazily inside its first op outlives
// that Call: whether the first call was discarded (FailAfter) or delivered,
// what the loop opens for later calls is registered at once under the
// loop's own owner, so the readers the program drops on later calls are
// reported (3 more), not lost with the first Call's state.
// Fails if: the three later readers are not reported after a discarded
// first call, or the delivered first call's reader plus the three are not
// all reported (4).
func TestOpenedLazyServerGoroutine(t *testing.T) {
	for _, firstFails := range []bool{true, false} {
		fk := &lazyFake{}
		rg := newRig('A', false, 0)
		opts := openedOpts()
		opts.Faults = fault.Enable(fault.Points)
		if firstFails {
			opts.Points = map[string]Point{"first.": {FailAfter: 1}}
		}
		_, res := openedRun(1, rg, opts, func(h *Harness) {
			h.Host("app", func(w *dst.World) {
				_, _ = dst.Call(w, bgCtx(w), "first.open", dst.Errors{}, func(ctx context.Context) (openedprog.Reader, error) { return fk.Open(ctx, "k0") })
				later := storeFunc{w, fk.Open}
				for i := 0; i < 3; i++ {
					_ = openedprog.ReadFirst(bgCtx(w), later, "k1", true) // drops each reader
				}
				w.Sleep(time.Hour)
			})
		})
		want := map[bool]string{true: "3 handles dropped", false: "4 handles dropped"}[firstFails]
		if le := asLeak(res.Err); le == nil || !strings.Contains(le.Message, want) || !strings.Contains(le.Message, "host app incarnation 0") {
			t.Errorf("first call discarded=%v: want %q at host app, got %v", firstFails, want, res.Err)
		}
	}
}

// Verifies: [opened-site]
// Two Call layers in one goroutine (an outer wrapper around an inner one)
// still report the program's line as the open site: the stack the fake sees
// is longer than the capture, so the caller's stack, captured at the Call,
// follows it.
// Fails if: the site is a wrapper's frame, not openedprog.ReadFirst.
func TestOpenedTwoLayerSite(t *testing.T) {
	for _, r := range openedRigNames {
		rg := newRig(r.layout, r.svc, 0)
		t.Run(rg.name, func(t *testing.T) {
			_, res := openedRun(1, rg, openedOpts(), func(h *Harness) {
				h.Host("app", func(w *dst.World) {
					inner := rg.store(w)
					outer := storeFunc{w, func(ctx context.Context, key string) (openedprog.Reader, error) {
						return dst.Call(w, ctx, "outer.open", dst.Errors{}, func(ctx context.Context) (openedprog.Reader, error) {
							return inner.Open(ctx, key)
						})
					}}
					_ = openedprog.ReadFirst(bgCtx(w), outer, "k1", true)
					w.Sleep(time.Hour)
				})
			})
			if le := asLeak(res.Err); le == nil || !strings.Contains(le.Message, "openedprog.ReadFirst") {
				t.Errorf("the site of a reader behind two Call layers: %v", res.Err)
			}
		})
	}
}

// Verifies: [opened-tiny]
// With tracking on, Opened fails the run with a misuse error naming the
// type when the value is zero-size, or pointer-free and under 16 bytes
// (Go's allocator puts such values beside others, so one dropped never
// reads as unreachable); a value with a pointer, or of 16 bytes or more,
// is accepted, and with tracking off nothing is checked.
// Fails if: a tiny or zero-size value is accepted with tracking on, a
// value with a pointer or a big one is refused, or tracking off refuses.
func TestOpenedTinyValues(t *testing.T) {
	type tinyID struct{ id int64 }
	type withPtr struct{ p *int }
	type big struct{ a, b int64 }
	try := func(on bool, open func(w *dst.World)) error {
		opts := openedOpts()
		opts.Leaks = on
		return runSeed(1, opts, func(h *Harness) {
			h.Host("app", func(w *dst.World) { open(w); w.Sleep(time.Hour) })
		}, nil).Err
	}
	keep := func(vs ...any) { _ = vs }
	var tiny, empty, ptr, bg = &tinyID{}, &struct{}{}, &withPtr{}, &big{}
	for name, open := range map[string]func(w *dst.World){
		"tiny":  func(w *dst.World) { keep(dst.Opened(w, "k", "n", tiny)) },
		"empty": func(w *dst.World) { keep(dst.Opened(w, "k", "n", empty)) },
	} {
		err := try(true, open)
		if err == nil || !strings.Contains(err.Error(), "too small to be tracked") {
			t.Errorf("%s, tracking on: %v, want a misuse error", name, err)
		}
		if err := try(false, open); err != nil {
			t.Errorf("%s, tracking off: %v", name, err)
		}
	}
	for name, open := range map[string]func(w *dst.World){
		"with a pointer": func(w *dst.World) { keep(dst.Opened(w, "k", "n", ptr)) },
		"16 bytes":       func(w *dst.World) { keep(dst.Opened(w, "k", "n", bg)) },
	} {
		if err := try(true, open); err != nil && asLeak(err) == nil { // a leak report is fine: the tracker is dropped
			t.Errorf("%s was refused: %v", name, err)
		}
	}
}
