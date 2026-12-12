package dsttest

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/internal/openedfake"
	"github.com/prince776/go-dst-kit/dsttest/internal/openedprog"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
)

// The tests of dst.Opened: a user-style fake store behind a dst.Call
// wrapper (the wrapper and, in layout A, the fake are test code), reached
// from a program in another package (openedprog). Layout A: fake in this
// test file; layout B: fake in a non-test package (openedfake). Each runs
// with and without a service host (h.Service), where the fake's work runs
// on the service's machine, not the caller's.

// aReader and aFake are layout A's fake: the same as openedfake's, in a
// test file.
type aReader struct{ track dst.Tracker }

func (r *aReader) Read(p []byte) (int, error) {
	r.track.Use("Read")
	return 0, openedprog.ErrRead
}

func (r *aReader) Close() error {
	r.track.Close()
	return nil
}

type aFake struct {
	latency time.Duration
	opens   int
}

func (f *aFake) Open(ctx context.Context, key string) (*aReader, error) {
	w := dst.FromContext(ctx)
	if f.latency > 0 {
		w.Sleep(f.latency)
	}
	f.opens++
	r := &aReader{}
	r.track = dst.Opened(w, "blob reader", key, r)
	return r, nil
}

// storeFunc is the fault wrapper: every Open is one dst.Call.
type storeFunc struct {
	w    *dst.World
	open func(ctx context.Context, key string) (openedprog.Reader, error)
}

func (s storeFunc) Open(ctx context.Context, key string) (openedprog.Reader, error) {
	return dst.Call(s.w, ctx, "blob.open", dst.Errors{}, func(ctx context.Context) (openedprog.Reader, error) {
		return s.open(ctx, key)
	})
}

// callReader is the reader as the fault wrapper hands it out when the
// reader's own methods are calls to the service too: each Read and Close
// is a dst.Call (so, with a service host, a task of the service's machine).
type callReader struct {
	w *dst.World
	r openedprog.Reader
}

func (c callReader) Read(p []byte) (int, error) {
	return dst.Call(c.w, bgCtx(c.w), "blob.read", dst.Errors{}, func(context.Context) (int, error) { return c.r.Read(p) })
}

func (c callReader) Close() error {
	_, err := dst.Call(c.w, bgCtx(c.w), "blob.close", dst.Errors{}, func(context.Context) (struct{}, error) { return struct{}{}, c.r.Close() })
	return err
}

// openedRig is one fake: its layout, whether it is a service host, and
// how many opens reached it.
type openedRig struct {
	name    string
	layout  byte // 'A' or 'B'
	svc     bool
	latency time.Duration
	a       *aFake
	b       *openedfake.Fake
	svcHost *Host
	wrap    bool // the reader's methods are calls too (callReader)
}

func (rg *openedRig) opens() int {
	if rg.layout == 'A' {
		return rg.a.opens
	}
	return rg.b.Opens
}

// store is the wrapped fake, for the process whose World is w.
func (rg *openedRig) store(w *dst.World) openedprog.Store {
	open := func(ctx context.Context, key string) (openedprog.Reader, error) {
		r, err := rg.b.Open(ctx, key)
		if err != nil {
			return nil, err
		}
		return r, nil
	}
	if rg.layout == 'A' {
		open = func(ctx context.Context, key string) (openedprog.Reader, error) {
			r, err := rg.a.Open(ctx, key)
			if err != nil {
				return nil, err
			}
			return r, nil
		}
	}
	if rg.wrap {
		inner := open
		open = func(ctx context.Context, key string) (openedprog.Reader, error) {
			r, err := inner(ctx, key)
			if err != nil {
				return nil, err
			}
			return callReader{w, r}, nil
		}
	}
	return storeFunc{w, open}
}

func newRig(layout byte, svc bool, latency time.Duration) *openedRig {
	rg := &openedRig{layout: layout, svc: svc, latency: latency, a: &aFake{latency: latency}, b: &openedfake.Fake{Latency: latency}}
	rg.name = string(layout) + map[bool]string{false: "/inline", true: "/service"}[svc]
	return rg
}

var openedRigNames = []struct {
	layout byte
	svc    bool
}{{'A', false}, {'A', true}, {'B', false}, {'B', true}}

func forRigs(t *testing.T, f func(t *testing.T, rg *openedRig)) {
	for _, r := range openedRigNames {
		rg := newRig(r.layout, r.svc, 0)
		t.Run(rg.name, func(t *testing.T) { f(t, rg) })
	}
}

func openedOpts() Options {
	return Options{Faults: fault.Mix{}, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true}
}

// openedRun runs one seed: the service host when the rig has one, then
// setup's hosts.
func openedRun(seed uint64, rg *openedRig, opts Options, setup func(h *Harness)) (*Harness, Result) {
	var h *Harness
	res := runSeed(seed, opts, func(hh *Harness) {
		h = hh
		if rg.svc {
			rg.svcHost = hh.Service("blob", func(w *dst.World) { w.Sleep(time.Hour) })
		}
		setup(hh)
	}, nil)
	return h, res
}

// oneApp is a host "app" whose process runs body in each incarnation
// (boot counts from 0), then sleeps.
func oneApp(rg *openedRig, body func(h *Harness, w *dst.World, st openedprog.Store, boot int)) func(h *Harness) {
	return func(h *Harness) {
		boots := 0
		h.Host("app", func(w *dst.World) {
			boot := boots
			boots++
			body(h, w, rg.store(w), boot)
			w.Sleep(time.Hour)
		})
	}
}

func bgCtx(w *dst.World) context.Context { return dst.WithWorld(context.Background(), w) }

// Verifies: [opened-leak-reported]
// Verifies: [opened-site]
// A reader a fake hands out that the program drops open on its error path
// fails the seed with a *LeakError naming the kind and name the fake gave,
// the host and incarnation of the program's process, and the program's
// line (the open function in openedprog, not the fake's or the wrapper's
// frame), in both layouts, with and without a service host; the twin that
// closes it passes, and so does one that holds it across a long Sleep.
// Fails if: a planted leak is not caught or lacks the kind, name, host,
// incarnation or a site in openedprog; or a twin (closed, or held) fails;
// or the closed twin recorded no close (it checks nothing).
func TestOpenedLeakAndSite(t *testing.T) {
	forRigs(t, func(t *testing.T, rg *openedRig) {
		_, bug := openedRun(1, rg, openedOpts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
			_ = openedprog.ReadFirst(bgCtx(w), st, "k1", true)
		}))
		le := asLeak(bug.Err)
		if le == nil {
			t.Fatalf("the planted leak was not caught: %v", bug.Err)
		}
		for _, want := range []string{`blob reader "k1"`, "host app", "incarnation 0", "openedprog.ReadFirst", "prog.go"} {
			if !strings.Contains(le.Message, want) {
				t.Errorf("the report lacks %q:\n%s", want, le.Message)
			}
		}
		if strings.Contains(le.Message, "host blob") || strings.Contains(le.Message, "opened_internal_test") || strings.Contains(le.Message, "fake.go") {
			t.Errorf("the report names the service host, a test wrapper or the fake:\n%s", le.Message)
		}
		if got := strings.Count(le.Message, "opened at"); got != 1 {
			t.Errorf("%d findings, want 1:\n%s", got, le.Message)
		}
		_, twin := openedRun(1, rg, openedOpts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
			_ = openedprog.ReadFirst(bgCtx(w), st, "k1", false)
		}))
		if twin.Err != nil {
			t.Errorf("the closing twin failed: %v", twin.Err)
		}
		if !twin.leaks.On || twin.leaks.Closed < 1 {
			t.Errorf("the twin recorded no close (%+v): it checks nothing", twin.leaks)
		}
		_, held := openedRun(1, rg, openedOpts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
			w.Go(func() { _ = openedprog.Hold(bgCtx(w), w, st, "k1") })
		}))
		if held.Err != nil {
			t.Errorf("a reader still held was reported: %v", held.Err)
		}
	})
}

// sameLayoutC is layout C: program, wrapper and fake all in this test
// file.
//
//go:noinline
func progInTest(ctx context.Context, s openedprog.Store) { _, _ = s.Open(ctx, "k1") }

// Verifies: [opened-site]
// When the program itself is in a test file with the fake (layout C) the
// open site is not empty: it falls back to the nearest frame that is not
// the kit's.
// Fails if: the report says only kit frames, or has no site.
func TestOpenedSiteLayoutC(t *testing.T) {
	for _, svc := range []bool{false, true} {
		rg := newRig('A', svc, 0)
		_, res := openedRun(1, rg, openedOpts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
			progInTest(bgCtx(w), st)
		}))
		le := asLeak(res.Err)
		if le == nil {
			t.Fatalf("svc=%v: not caught: %v", svc, res.Err)
		}
		if strings.Contains(le.Message, "only the kit") || !strings.Contains(le.Message, "opened at github.com/prince776/go-dst-kit/dsttest.") {
			t.Errorf("svc=%v: no usable site:\n%s", svc, le.Message)
		}
	}
}

// Verifies: [opened-owner]
// Verifies: [opened-crash-drops]
// A reader a service host's fake hands out belongs to the process that
// called, on whatever host it runs: the report names the caller's host and
// incarnation, not the service's. The service host losing power does not
// drop it; the caller's process being killed does (a reader held at the
// kill is not a leak, one dropped before it is), and the restarted
// incarnation's leak is reported at incarnation 1.
// Fails if: a leak from host "other" is reported at another host or at
// "blob"; the service's power loss makes the leak vanish; a reader held at
// the caller's kill is reported; the one dropped before the kill is not;
// or the restarted incarnation's is not at incarnation 1.
func TestOpenedOwnerAndCrash(t *testing.T) {
	for _, layout := range []byte{'A', 'B'} {
		rg := newRig(layout, true, 0)
		t.Run(rg.name, func(t *testing.T) {
			// another host than the service's and than "app"
			_, res := openedRun(1, rg, openedOpts(), func(h *Harness) {
				h.Host("other", func(w *dst.World) {
					_ = openedprog.ReadFirst(bgCtx(w), rg.store(w), "k1", true)
					w.Sleep(time.Hour)
				})
			})
			if le := asLeak(res.Err); le == nil || !strings.Contains(le.Message, `blob reader "k1", host other incarnation 0`) {
				t.Errorf("the leak of a caller on host other: %v", res.Err)
			}
			// the service host's power loss leaves the caller's reader
			_, res = openedRun(1, rg, openedOpts(), func(h *Harness) {
				h.Host("other", func(w *dst.World) {
					_ = openedprog.ReadFirst(bgCtx(w), rg.store(w), "k1", true)
					w.Sleep(time.Hour)
				})
				h.Go(func(w *dst.World) { w.Sleep(50 * time.Millisecond); rg.svcHost.PowerOff() })
			})
			if le := asLeak(res.Err); le == nil || !strings.Contains(le.Message, "host other") {
				t.Errorf("the service's power loss dropped the caller's leak: %v", res.Err)
			}
			// the caller's kill drops what it held; what it dropped before is reported
			run := func(body func(w *dst.World, st openedprog.Store, boot int)) Result {
				var host *Host
				_, r := openedRun(1, rg, openedOpts(), func(h *Harness) {
					boots := 0
					host = h.Host("app", func(w *dst.World) {
						boot := boots
						boots++
						body(w, rg.store(w), boot)
						w.Sleep(time.Hour)
					})
					h.Go(func(w *dst.World) { w.Sleep(100 * time.Millisecond); host.Processes()[0].Kill() })
				})
				return r
			}
			heldAtKill := run(func(w *dst.World, st openedprog.Store, boot int) {
				if boot == 0 {
					w.Go(func() { _ = openedprog.Hold(bgCtx(w), w, st, "k1") })
				}
			})
			if heldAtKill.Err != nil {
				t.Errorf("a reader held at the caller's kill was reported: %v", heldAtKill.Err)
			}
			dropped := run(func(w *dst.World, st openedprog.Store, boot int) {
				if boot == 0 {
					_ = openedprog.ReadFirst(bgCtx(w), st, "k0", true)
				}
			})
			if le := asLeak(dropped.Err); le == nil || !strings.Contains(le.Message, `blob reader "k0", host app incarnation 0`) {
				t.Errorf("a reader dropped before the kill was not reported: %v", dropped.Err)
			}
			second := run(func(w *dst.World, st openedprog.Store, boot int) {
				if boot == 1 {
					_ = openedprog.ReadFirst(bgCtx(w), st, "k2", true)
				}
			})
			if le := asLeak(second.Err); le == nil || !strings.Contains(le.Message, `blob reader "k2", host app incarnation 1`) {
				t.Errorf("the restarted incarnation's leak: %v", second.Err)
			}
		})
	}
}

// Verifies: [opened-delivery]
// A reader a fake opened in a Call whose result the caller never got
// leaks nothing in the program: FailAfter (the reply was lost), a caller
// whose context ended first, a caller killed during the call. The control,
// the same loop with no faults, drops a reader per call and is caught, so
// the quiet runs are not quiet because nothing was opened.
// Fails if: the fake was not reached in a quiet run (vacuous), a quiet
// run is reported, or the control is not caught.
func TestOpenedDelivery(t *testing.T) {
	for _, r := range openedRigNames {
		rg := newRig(r.layout, r.svc, 0)
		t.Run(rg.name+"/failafter", func(t *testing.T) {
			faulty := func(points map[string]Point) Result {
				rg := newRig(r.layout, r.svc, 0)
				opts := openedOpts()
				opts.Faults = fault.Enable(fault.Points)
				opts.Points = points
				opts.FaultPhase = 200 * time.Millisecond
				_, res := openedRun(1, rg, opts, oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
					for i := 0; i < 5; i++ {
						_ = openedprog.Drop(bgCtx(w), st, "k1")
						w.Sleep(time.Millisecond)
					}
					h.Note("opens", rg.opens())
				}))
				return res
			}
			res := faulty(map[string]Point{"blob.": {FailAfter: 1}})
			if res.Err != nil {
				t.Errorf("readers whose reply was lost were reported: %v", res.Err)
			}
			if asLeak(faulty(nil).Err) == nil {
				t.Error("control: the same loop with no faults, dropping each reader, was not caught")
			}
		})
		t.Run(rg.name+"/gaveup", func(t *testing.T) {
			if !r.svc {
				t.Skip("needs a service host: the op outlives a caller that gave up")
			}
			rg := newRig(r.layout, true, 20*time.Millisecond)
			_, res := openedRun(1, rg, openedOpts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
				ctx, cancel := dst.WithTimeout(w, bgCtx(w), time.Millisecond)
				defer cancel()
				if err := openedprog.Drop(ctx, st, "k1"); err == nil {
					h.Failf("the call did not time out")
				}
				w.Sleep(200 * time.Millisecond) // the service finishes the open after the caller left
				if rg.opens() != 1 {
					h.Failf("the fake opened %d readers, want 1 (vacuous)", rg.opens())
				}
			}))
			if res.Err != nil {
				t.Errorf("a reader opened for a caller that gave up was reported: %v", res.Err)
			}
		})
		t.Run(rg.name+"/callerkilled", func(t *testing.T) {
			if !r.svc {
				t.Skip("needs a service host: without one the op dies with the caller")
			}
			rg := newRig(r.layout, true, 50*time.Millisecond)
			var host *Host
			_, res := openedRun(1, rg, openedOpts(), func(h *Harness) {
				boots := 0
				host = h.Host("app", func(w *dst.World) {
					boots++
					if boots == 1 {
						_ = openedprog.Drop(bgCtx(w), rg.store(w), "k1")
					}
					w.Sleep(time.Hour)
				})
				h.Go(func(w *dst.World) { w.Sleep(10 * time.Millisecond); host.Processes()[0].Kill() })
			})
			if res.Err != nil {
				t.Errorf("a reader opened for a caller killed meanwhile was reported: %v", res.Err)
			}
			if rg.opens() != 1 {
				t.Errorf("the fake opened %d readers, want 1 (vacuous)", rg.opens())
			}
		})
	}
}

// Verifies: [opened-at-exit]
// With LeaksAtExit, a reader still open when its process exits with
// w.Exit(0) is reported under the exit heading with the kind, name and the
// program's site; the same process closing it, or exiting with code 1, is
// not.
// Fails if: the open reader at Exit(0) is not reported or lacks the kind,
// name or site; or a closed one, or one at Exit(1), is reported.
func TestOpenedAtExit(t *testing.T) {
	forRigs(t, func(t *testing.T, rg *openedRig) {
		run := func(code int, closeIt bool) Result {
			opts := openedOpts()
			opts.LeaksAtExit = true
			_, res := openedRun(1, rg, opts, oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
				if boot > 0 {
					return
				}
				r, err := st.Open(bgCtx(w), "k1")
				if err != nil {
					return
				}
				if closeIt {
					r.Close()
				} else {
					w.Go(func() { w.Sleep(time.Hour); r.Close() }) // held, so not a drop
				}
				w.Exit(code)
			}))
			return res
		}
		le := asLeak(run(0, false).Err)
		if le == nil || !strings.Contains(le.Message, "still open when their process exited cleanly") || !strings.Contains(le.Message, `blob reader "k1", host app incarnation 0`) {
			t.Fatalf("the reader open at Exit(0) was not reported: %v", le)
		}
		if run(0, true).Err != nil {
			t.Error("a closed reader was reported at exit")
		}
		if err := run(1, false).Err; err != nil {
			t.Errorf("a reader open at Exit(1) was reported: %v", err)
		}
	})
}

// uacOpts is openedOpts with use-after-close recording.
func uacOpts() Options {
	o := openedOpts()
	o.UseAfterClose = true
	return o
}

// Verifies: [opened-uac]
// A Read on a closed reader and a second Close are recorded as use-after-
// close events of the same kinds, ops and counts as for a file, naming the
// handle kind and name the fake gave and the program's close and use
// lines, with and without a service host, and whether the reader's own
// methods are plain calls or dst.Calls: both calls are the program's
// one goroutine, so they read "same goroutine", not "another goroutine
// closed it", though each Call's op may run in a separate serve task.
// Fails if: an event is missing or has another kind, op or count; the
// sites are not in openedprog; the events read "another goroutine" for a
// single-goroutine program; or a reader never closed records any.
func TestOpenedUseAfterClose(t *testing.T) {
	forRigs(t, func(t *testing.T, rg *openedRig) {
		for _, wrap := range []bool{false, true} {
			rg.wrap = wrap
			t.Run(map[bool]string{false: "direct", true: "calls"}[wrap], func(t *testing.T) { uacCase(t, rg) })
		}
		rg.wrap = false
	})
}

func uacCase(t *testing.T, rg *openedRig) {
	{
		_, res := openedRun(1, rg, uacOpts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
			_ = openedprog.ReadAfterClose(bgCtx(w), st, "k1")
			_ = openedprog.CloseTwice(bgCtx(w), st, "k2")
		}))
		if !res.uac.On {
			t.Fatal("no use-after-close record")
		}
		c := res.uac.Report.Counts
		if c[resourcetrack.UACSame] != 1 || c[resourcetrack.UACDoubleSame] != 1 || res.uac.Report.Total() != 2 {
			t.Fatalf("counts %v, want one same-goroutine use and one same-goroutine double close", c)
		}
		for _, g := range res.uac.Report.Groups {
			wantOp := map[string]string{resourcetrack.UACSame: "Read", resourcetrack.UACDoubleSame: "Close"}[g.Kind]
			if g.Op != wantOp || g.HandleKind != "blob reader" || g.Host != "app" || g.Inc != 0 ||
				!strings.Contains(g.CloseSite, "openedprog.") || !strings.Contains(g.UseSite, "openedprog.") {
				t.Errorf("group %+v", g)
			}
		}
		_, quiet := openedRun(1, rg, uacOpts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
			_ = openedprog.ReadFirst(bgCtx(w), st, "k1", false)
		}))
		if quiet.uac.Report.Total() != 0 {
			t.Errorf("a reader closed once and never used after recorded %v", quiet.uac.Report.Counts)
		}
	}
}

// fileStore opens files through the World's FS, as the program would use a
// store: the file side of the parity law.
type fileStore struct{ w *dst.World }

func (s fileStore) Open(ctx context.Context, key string) (openedprog.Reader, error) {
	f, err := s.w.FS().OpenFile(key, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	return fileReader{f}, nil
}

// fileReader's Read fails like the fakes' (a file just created reads EOF).
type fileReader struct{ dst.File }

func (r fileReader) Read(p []byte) (int, error) {
	if _, err := r.File.Read(p); err != nil {
		return 0, openedprog.ErrRead
	}
	return 0, openedprog.ErrRead
}

var (
	reHeadSite = regexp.MustCompile(`opened in [^\n]*`)
	reSite     = regexp.MustCompile(`opened at [^\n]*`)
	reKind     = regexp.MustCompile(`(file|blob reader)( "k)?`)
)

// shape is a leak report with what legitimately differs between a file and
// a fake's reader taken out: the kind's name, the open site's text, and
// the order of the finding lines (they sort by site).
func shape(msg string) string {
	msg = reHeadSite.ReplaceAllString(msg, "opened in SITE")
	msg = reSite.ReplaceAllString(msg, "opened at SITE")
	msg = reKind.ReplaceAllString(msg, `KIND$2`)
	lines := strings.Split(msg, "\n")
	slices.Sort(lines[1:])
	return strings.Join(lines, "\n")
}

// Verifies: [opened-parity]
// Fakes and devices are the same kind of thing: the same program scenario
// through a file of the World's FS and through a fake registering with
// dst.Opened gives reports of the same shape -- the heading, the
// finding's line (kind, name, host, incarnation, count), the exit
// section, and the use-after-close groups' kinds, ops, counts, hosts and
// incarnations -- with a service host or without.
// Fails if: any of the leak report, the exit report or the use-after-close
// record differs between the file and the fake beyond the kind's name and
// the site's text, or the scenario found nothing to compare (vacuous).
func TestOpenedParity(t *testing.T) {
	type scen struct {
		name   string
		opts   func() Options
		atExit bool
		fn     func(w *dst.World, s openedprog.Store)
	}
	scens := []scen{
		{"leak", openedOpts, false, func(w *dst.World, s openedprog.Store) { _ = openedprog.ReadFirst(bgCtx(w), s, "k1", true) }},
		{"leak x3", openedOpts, false, func(w *dst.World, s openedprog.Store) {
			for i := 0; i < 3; i++ {
				_ = openedprog.ReadFirst(bgCtx(w), s, "k1", true)
			}
		}},
		{"atexit", func() Options { o := openedOpts(); o.LeaksAtExit = true; return o }, true, func(w *dst.World, s openedprog.Store) {
			r, err := s.Open(bgCtx(w), "k1")
			if err != nil {
				return
			}
			w.Go(func() { w.Sleep(time.Hour); r.Close() })
			w.Exit(0)
		}},
		{"uac", uacOpts, false, func(w *dst.World, s openedprog.Store) {
			_ = openedprog.ReadAfterClose(bgCtx(w), s, "k1")
			_ = openedprog.CloseTwice(bgCtx(w), s, "k2")
		}},
	}
	for _, r := range openedRigNames {
		for _, sc := range scens {
			t.Run(string(r.layout)+map[bool]string{false: "/inline/", true: "/service/"}[r.svc]+sc.name, func(t *testing.T) {
				rg := newRig(r.layout, r.svc, 0)
				run := func(useFile bool) Result {
					_, res := openedRun(1, rg, sc.opts(), oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
						if boot > 0 {
							return
						}
						if useFile {
							st = fileStore{w}
						}
						sc.fn(w, st)
					}))
					return res
				}
				file, fake := run(true), run(false)
				if sc.name == "uac" {
					fg, kg := file.uac.Report.Groups, fake.uac.Report.Groups
					if len(fg) != 2 || len(kg) != 2 {
						t.Fatalf("vacuous or unequal: %d file groups, %d fake groups", len(fg), len(kg))
					}
					for i := range fg {
						a, b := fg[i], kg[i]
						if a.Kind != b.Kind || a.Op != b.Op || a.Host != b.Host || a.Inc != b.Inc || a.Count != b.Count || a.Name != b.Name {
							t.Errorf("group %d: file %+v, fake %+v", i, a, b)
						}
					}
					return
				}
				fe, ke := file.Err, fake.Err
				if fe == nil || ke == nil {
					t.Fatalf("vacuous: file err %v, fake err %v", fe, ke)
				}
				if sc.atExit && !strings.Contains(fe.Error(), "still open when their process exited cleanly") {
					t.Errorf("the file's report has no exit section:\n%v", fe)
				}
				if shape(fe.Error()) != shape(ke.Error()) {
					t.Errorf("the shapes differ.\nfile:\n%s\nfake:\n%s", shape(fe.Error()), shape(ke.Error()))
				}
			})
		}
	}
}

// Verifies: [opened-no-run-change]
// Tracking a fake's resources doesn't change the run: with Leaks,
// LeaksAtExit and UseAfterClose on, a workload using the fake through
// dst.Call -- under Fail and FailAfter faults, with and without a service
// host, in both layouts -- gives each seed the same fingerprint, steps and
// simulated time as with them off, and passes in both.
// Fails if: for any seed the fingerprint, step count or simulated time
// differs between off and on, or either run fails, or no seed reached the
// fake (vacuous) or none of the faults fired.
func TestOpenedNoRunChange(t *testing.T) {
	for _, r := range openedRigNames {
		rg0 := newRig(r.layout, r.svc, 0)
		t.Run(rg0.name, func(t *testing.T) {
			opens, failed := 0, 0
			for seed := uint64(1); seed <= 8; seed++ {
				run := func(on bool) Result {
					rg := newRig(r.layout, r.svc, time.Millisecond)
					opts := Options{Faults: fault.Enable(fault.Points), Points: map[string]Point{"blob.": {Fail: 0.2, FailAfter: 0.2}},
						FaultPhase: 100 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond,
						Leaks: on, LeaksAtExit: on, UseAfterClose: on}
					_, res := openedRun(seed, rg, opts, oneApp(rg, func(h *Harness, w *dst.World, st openedprog.Store, boot int) {
						for i := 0; i < 12; i++ {
							if err := openedprog.ReadFirst(bgCtx(w), st, "k1", false); errors.Is(err, dst.ErrInjected) {
								failed++
							}
							_ = openedprog.ReadAfterClose(bgCtx(w), st, "k2")
							w.Sleep(time.Millisecond)
						}
						opens += rg.opens()
					}))
					return res
				}
				off, on := run(false), run(true)
				if off.Err != nil || on.Err != nil {
					t.Fatalf("seed %d: off %v, on %v", seed, off.Err, on.Err)
				}
				if on.Fingerprint != off.Fingerprint || on.Steps != off.Steps || on.SimTime != off.SimTime {
					t.Errorf("seed %d: the run changed: off (%016x, %d steps, %v), on (%016x, %d steps, %v)",
						seed, off.Fingerprint, off.Steps, off.SimTime, on.Fingerprint, on.Steps, on.SimTime)
				}
			}
			if opens == 0 || failed == 0 {
				t.Errorf("vacuous: %d opens reached the fake, %d calls failed", opens, failed)
			}
		})
	}
}

// Verifies: [opened-off-free]
// With no detector on, and in the real World, Opened, Use and Close
// allocate nothing, and dst.Call allocates exactly what it did before
// leak tracking existed: 1 allocation inline, 23 with a service host (the
// minimum of eight measurements; see below), and no more when its
// operation calls Opened. The numbers are pinned, so one allocation added
// to Call's off path fails here. With a detector on the same Call
// allocates more (the control: the counter can see allocations).
// Fails if: any of those allocates or differs from its pinned count, or
// the on-run's Call allocates no more than the off-run's.
//
// The service-host count wobbles between 23 and 24 from one measurement to
// the next whatever the code: the scheduler appends each task it spawns to
// its task list (internal/sched, spawn: s.tasks = append(...)), whose
// growth is a fraction of an allocation per task that AllocsPerRun rounds
// either way. A bare w.Go plus a channel receive, with no Call, wobbles the
// same (7, 8). So the service-host pin is the minimum over eight runs: a
// Call that allocates one more raises that minimum to 24.
func TestOpenedOffAllocs(t *testing.T) {
	const (
		inlineCall  = 1  // dst.Call, no service host, tracking off
		serviceCall = 23 // dst.Call to a service host, tracking off (minimum of 8)
	)
	type blob struct{ p *int }
	v := &blob{}
	realW := dst.Current()
	if a := testing.AllocsPerRun(200, func() {
		tr := dst.Opened(realW, "k", "n", v)
		tr.Use("Read")
		tr.Close()
	}); a != 0 {
		t.Errorf("the real World: %v allocations per Opened+Use+Close, want 0", a)
	}
	measure := func(on, svc bool) (calls, callsOpened float64, tracker float64) {
		opts := Options{Faults: fault.Mix{}, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond, Leaks: on}
		point := "p"
		if svc {
			point = "blob.p"
		}
		runSeed(1, opts, func(h *Harness) {
			if svc {
				h.Service("blob", func(w *dst.World) { w.Sleep(time.Hour) })
			}
			h.Host("app", func(w *dst.World) {
				ctx := bgCtx(w)
				errs := dst.Errors{}
				plain := func(context.Context) (*blob, error) { return v, nil }
				opened := func(context.Context) (*blob, error) {
					tr := dst.Opened(w, "k", "n", v)
					tr.Use("Read")
					tr.Close()
					return v, nil
				}
				least := func(f func()) float64 {
					m := testing.AllocsPerRun(200, f)
					for i := 0; i < 7; i++ {
						m = min(m, testing.AllocsPerRun(200, f))
					}
					return m
				}
				calls = least(func() { _, _ = dst.Call(w, ctx, point, errs, plain) })
				callsOpened = least(func() { _, _ = dst.Call(w, ctx, point, errs, opened) })
				tracker = testing.AllocsPerRun(200, func() {
					tr := dst.Opened(w, "k", "n", v)
					tr.Use("Read")
					tr.Close()
				})
			})
		}, nil)
		return
	}
	for _, svc := range []bool{false, true} {
		pin := float64(inlineCall)
		if svc {
			pin = serviceCall
		}
		c0, o0, t0 := measure(false, svc)
		c1, o1, _ := measure(true, svc)
		t.Logf("service host %v; tracking off: Call %v allocs, Call with Opened/Use/Close %v, Opened/Use/Close alone %v; on: Call %v, with Opened %v", svc, c0, o0, t0, c1, o1)
		if t0 != 0 {
			t.Errorf("svc %v, off: Opened+Use+Close allocates %v, want 0", svc, t0)
		}
		if c0 != pin || o0 != pin {
			t.Errorf("svc %v, off: Call allocates %v (with Opened in its op %v), pinned at %v: something was added to the off path", svc, c0, o0, pin)
		}
		if c1 <= c0 {
			t.Errorf("control, svc %v: Call with tracking on allocates %v, not more than off's %v", svc, c1, c0)
		}
	}
}

// leaseDevice is a user-written device, not a fake behind a wrapper: the
// program calls Acquire directly, in its own goroutine, and the device
// registers each lease it hands out with dst.Opened. Nothing in it knows of
// a Call.
type leaseDevice struct{ w *dst.World }

type lease struct{ track dst.Tracker }

func (l *lease) Release() error {
	l.track.Close()
	return nil
}

func (d leaseDevice) Acquire(name string) (openedprog.Lease, error) {
	l := &lease{}
	l.track = dst.Opened(d.w, "lease", name, l)
	return l, nil
}

// Verifies: [opened-site]
// Verifies: [opened-owner]
// A user-written device the program calls directly (no dst.Call, no
// wrapper) registers what it hands out like a fake does: the open site is
// the program's line in openedprog, not the device's, and the owner is the
// calling process, on whichever host that runs; a lease released is not a
// leak.
// Fails if: a lease dropped by a program on host "other" is not reported
// with kind "lease", its name, host other, incarnation 0 and a site in
// openedprog.TakeLease; or it names the device's frame; or the released
// twin is reported.
func TestOpenedDirectDevice(t *testing.T) {
	run := func(leak bool) Result {
		var h *Harness
		res := runSeed(1, openedOpts(), func(hh *Harness) {
			h = hh
			hh.Host("other", func(w *dst.World) {
				_ = openedprog.TakeLease(leaseDevice{w}, "l1", leak)
				w.Sleep(time.Hour)
			})
		}, nil)
		if !res.leaks.On || (!leak && res.leaks.Closed < 1) {
			t.Errorf("leak=%v: nothing tracked (%+v)", leak, res.leaks)
		}
		_ = h
		return res
	}
	le := asLeak(run(true).Err)
	if le == nil {
		t.Fatal("the dropped lease was not reported")
	}
	for _, want := range []string{`lease "l1", host other incarnation 0`, "openedprog.TakeLease", "prog.go"} {
		if !strings.Contains(le.Message, want) {
			t.Errorf("the report lacks %q:\n%s", want, le.Message)
		}
	}
	if strings.Contains(le.Message, "Acquire") {
		t.Errorf("the site is the device's frame:\n%s", le.Message)
	}
	if err := run(false).Err; err != nil {
		t.Errorf("a released lease was reported: %v", err)
	}
}
