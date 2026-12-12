package dsttest

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/sim"
)

// uacRun runs one seed of a process running body, with use-after-close
// recording on (and nothing else), on the built-in devices or the
// user-written ones.
func uacRun(seed uint64, user bool, body func(h *Harness, w *dst.World)) Result {
	opts := Options{Faults: fault.Mix{}, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, UseAfterClose: true}
	var hostOpts []HostOption
	if user {
		opts.Network = func(env sim.Env) device.Network { return newYieldNet(env) }
		hostOpts = append(hostOpts, RootDisk(func(env sim.Env) device.Disk { return &lockDisk{yieldDisk: newYieldDisk(env)} }))
	}
	return runSeed(seed, opts, func(h *Harness) {
		h.Host("app", func(w *dst.World) { body(h, w); w.Sleep(time.Hour) }, hostOpts...)
	}, nil)
}

//go:noinline
func uacClose(c interface{ Close() error }) { _ = c.Close() }

//go:noinline
func uacUseRead(f dst.File) { _, _ = f.Read(make([]byte, 1)) }

func uacOpen(h *Harness, w *dst.World) dst.File {
	f, err := w.FS().OpenFile("u.dat", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		h.Failf("open: %v", err)
	}
	return f
}

func countOf(r Result, kind string) int { return r.uac.Report.Counts[kind] }

// Verifies: [uac-shutdown-quiet]
// The shutdown idioms record nothing: a listener closed to stop an Accept
// that is blocked in it, and a reader loop blocked in Read that ends when
// another goroutine closes its conn -- the operation was already in
// flight when Close ran. And the seed passes.
// Fails if: either idiom records an event, or, the negative case in the
// same seed, a Read the loop starts again after the Close is not
// recorded (a quiet that records nothing).
func TestUACShutdownQuiet(t *testing.T) {
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		t.Run(dev, func(t *testing.T) {
			idioms := func(h *Harness, w *dst.World) {
				ln, err := w.Net().Listen("tcp", "localhost:7101")
				if err != nil {
					h.Failf("listen: %v", err)
					return
				}
				w.Go(func() { _, _ = ln.Accept() }) // blocked in Accept: nobody dials it
				peer, err := w.Net().Listen("tcp", "localhost:7103")
				if err != nil {
					h.Failf("listen: %v", err)
					return
				}
				defer peer.Close()
				w.Go(func() { // the peer accepts and holds the conn, sending nothing
					if acc, err := peer.Accept(); err == nil {
						w.Sleep(time.Hour)
						_ = acc
					}
				})
				c, err := w.Net().Dial("tcp", "localhost:7103")
				if err != nil {
					h.Failf("dial: %v", err)
					return
				}
				w.Go(func() { // a reader loop that ends on its conn's close
					buf := make([]byte, 8)
					for {
						if _, err := c.Read(buf); err != nil {
							return
						}
					}
				})
				w.Sleep(10 * time.Millisecond) // both are blocked now
				_ = ln.Close()
				_ = c.Close()
				w.Sleep(10 * time.Millisecond)
			}
			res := uacRun(1, user, idioms)
			if res.Err != nil {
				t.Fatalf("the seed failed: %v", res.Err)
			}
			if !res.uac.On || res.uac.Report.Total() != 0 {
				t.Errorf("the shutdown idioms recorded events: %+v", res.uac.Report)
			}
			// Negative: the loop starts another Read after the Close.
			again := uacRun(1, user, func(h *Harness, w *dst.World) {
				idioms(h, w)
				f := uacOpen(h, w)
				uacClose(f)
				w.Go(func() { uacUseRead(f) })
				w.Sleep(time.Millisecond)
			})
			if countOf(again, resourcetrack.UACOther) != 1 {
				t.Errorf("a Read started after another goroutine's Close was not recorded: %+v", again.uac.Report.Counts)
			}
		})
	}
}

// Verifies: [uac-recorded]
// A Read started after another goroutine closed the file is recorded
// with both sites (the closing function and the using function, and the
// two tasks); a Close from a second goroutine after the first is a
// double close of its own kind; a use after the same goroutine's own
// Close, and a second Close in the same goroutine, are separate "same
// goroutine" kinds. None fails the seed or changes its Kind or Signature.
// Fails if: any of the four kinds is not recorded once, a kind is
// counted as another, a site lacks its function, or the seed fails.
func TestUACRecorded(t *testing.T) {
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		t.Run(dev, func(t *testing.T) {
			res := uacRun(1, user, uacMixed)
			if res.Err != nil || res.Kind != "" {
				t.Fatalf("a use-after-close failed the seed: %v (kind %q)", res.Err, res.Kind)
			}
			for _, k := range resourcetrack.Kinds() {
				if got := countOf(res, k); got != 1 {
					t.Errorf("%q recorded %d times, want 1 (counts %v)", k, got, res.uac.Report.Counts)
				}
			}
			for _, g := range res.uac.Report.Groups {
				if g.Kind == resourcetrack.UACOther {
					if !strings.Contains(g.CloseSite, "dsttest.uacClose") || !strings.Contains(g.UseSite, "dsttest.uacUseRead") || g.Op != "Read" || g.HandleKind != "file" {
						t.Errorf("the other-goroutine use's group: %+v", g)
					}
					if g.CloseTask == g.UseTask {
						t.Errorf("the closing and using tasks are the same (%q) for the other-goroutine kind", g.UseTask)
					}
				}
				if g.Kind == resourcetrack.UACDoubleOther && (g.Op != "Close" || !strings.Contains(g.CloseSite, "dsttest.uacClose")) {
					t.Errorf("the double close's group: %+v", g)
				}
			}
			// Determinism: the same seed, the same record, in a worker too.
			again := uacRun(1, user, uacMixed)
			if a, b := uacText(res), uacText(again); a != b {
				t.Errorf("one seed, two records:\n%s\n---\n%s", a, b)
			}
		})
	}
}

// uacMixed makes one event of each kind: another goroutine closes a file
// and a third uses and closes it again, then the same goroutine closes,
// uses and closes.
func uacMixed(h *Harness, w *dst.World) {
	f := uacOpen(h, w)
	w.Go(func() { uacClose(f) })
	w.Sleep(5 * time.Millisecond)
	w.Go(func() { uacUseRead(f); uacClose(f) })
	w.Sleep(5 * time.Millisecond)
	g := uacOpen(h, w)
	uacClose(g)
	uacUseRead(g)
	uacClose(g)
}

func uacText(r Result) string {
	var b strings.Builder
	for _, g := range r.uac.Report.Groups {
		b.WriteString(g.Line() + "|" + g.CloseTask + "|" + g.UseTask + "\n")
	}
	return b.String()
}

// Verifies: [uac-reports-not-fails]
// With use-after-close on, the seed's fingerprint, steps, Kind and
// Signature are what they are with it off even when it records events
// (here a seed that also fails on its own), the record crosses the worker
// pipe unchanged, the sweep's lines list counts per kind and the sites,
// and -dst.json carries the groups.
// Fails if: recording changes a seed's fingerprint, steps, Kind or
// Signature, the worker's record differs from the in-process one, the
// summary lacks a count or a site, or the JSON record lacks the groups.
func TestUACReportingOnly(t *testing.T) {
	body := func(h *Harness, w *dst.World) {
		f := uacOpen(h, w)
		uacClose(f)
		uacUseRead(f)
		h.FailCheck("own-check", os.ErrInvalid)
	}
	run := func(on bool) Result {
		opts := Options{Faults: fault.Mix{}, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, UseAfterClose: on}
		return runSeed(1, opts, func(h *Harness) {
			h.Host("app", func(w *dst.World) { body(h, w); w.Sleep(time.Hour) })
		}, nil)
	}
	off, on := run(false), run(true)
	if off.Fingerprint != on.Fingerprint || off.Steps != on.Steps || off.Kind != on.Kind || Signature(off.Err) != Signature(on.Err) {
		t.Errorf("recording changed the seed: off (%016x, %d, %q, %q), on (%016x, %d, %q, %q)",
			off.Fingerprint, off.Steps, off.Kind, Signature(off.Err), on.Fingerprint, on.Steps, on.Kind, Signature(on.Err))
	}
	if countOf(on, resourcetrack.UACSame) != 1 {
		t.Fatalf("the same-goroutine use was not recorded: %+v", on.uac.Report)
	}
	lines := strings.Join(uacLines(Report{Runs: 1, Results: []Result{on}}), "\n")
	for _, want := range []string{"1 use after close (same goroutine)", "uacUseRead", "uacClose", "reporting only"} {
		if !strings.Contains(lines, want) {
			t.Errorf("the sweep's lines lack %q:\n%s", want, lines)
		}
	}
	if js := jsonUAC(on); len(js) != 1 || js[0].Kind != resourcetrack.UACSame || js[0].Count != 1 {
		t.Errorf("the JSON groups: %+v", js)
	}
	if !execution.Supported() {
		return
	}
	opts := Options{Parallel: 1, Faults: fault.Mix{}, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, UseAfterClose: true}
	r := newRunner(t, opts, func(h *Harness) {
		h.Host("app", func(w *dst.World) { body(h, w); w.Sleep(time.Hour) })
	})
	res := r.Run([]Path{{Seed: 1}}, variant{})
	r.Close()
	if a, b := uacText(on), uacText(res[0]); a != b || a == "" {
		t.Errorf("the worker's record differs from the in-process one:\n%q\n%q", a, b)
	}
}
