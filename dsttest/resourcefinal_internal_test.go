package dsttest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// The final review's probes (REVIEW-OPUS-FINAL.md), kept as tests.

func finalOpts() Options {
	return Options{Faults: fault.Mix{}, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
}

func finalErr(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// dirFSParity runs work on a host with tracking off and on, and fails
// if the program saw other bytes or the run another fingerprint or step
// count. work returns what the program observed.
func dirFSParity(t *testing.T, work func(w *dst.World, fail func(error)) string, opts ...HostOption) {
	t.Helper()
	run := func(on bool) (string, Result) {
		var got string
		o := finalOpts()
		o.UseAfterClose = on
		res := runSeed(1, o, func(h *Harness) {
			h.Host("app", func(w *dst.World) {
				got = work(w, func(err error) {
					if err != nil {
						h.Fail(err)
					}
				})
				w.Sleep(time.Hour)
			}, opts...)
		}, nil)
		return got, res
	}
	off, roff := run(false)
	on, ron := run(true)
	if off != on {
		t.Errorf("the program saw %q with tracking off, %q on", off, on)
	}
	if roff.Fingerprint != ron.Fingerprint || roff.Steps != ron.Steps {
		t.Errorf("fingerprint/steps moved: off %016x/%d, on %016x/%d", roff.Fingerprint, roff.Steps, ron.Fingerprint, ron.Steps)
	}
}

// Verifies: [leak-no-schedule-change]
// DirFS made before a Chdir resolves its directory once, at DirFS time,
// as without tracking: the program reads the same bytes.
// Fails if: trackFS.DirFS re-resolves the directory at each open (the
// on run reads sub/data/x, "sub", the off run "root").
func TestTrackedDirFSKeepsItsDirAcrossChdir(t *testing.T) {
	dirFSParity(t, func(w *dst.World, fail func(error)) string {
		fsys := w.FS()
		fail(fsys.MkdirAll("data", 0o755))
		fail(fsys.MkdirAll("sub/data", 0o755))
		fail(dst.WriteFile(fsys, "data/x", []byte("root"), 0o644))
		fail(dst.WriteFile(fsys, "sub/data/x", []byte("sub"), 0o644))
		d := dst.DirFS(fsys, "data")
		fail(dst.Chdir(fsys, "sub"))
		b, err := fs.ReadFile(d, "x")
		return string(b) + "|" + finalErr(err)
	})
}

// Verifies: [leak-no-schedule-change]
// DirFS with an empty or a root directory answers as without tracking.
// Fails if: trackFS.DirFS builds its own sub-filesystem (the empty root
// then fails with "DirFS with empty root" only with tracking on).
func TestTrackedDirFSEmptyAndRootDir(t *testing.T) {
	dirFSParity(t, func(w *dst.World, fail func(error)) string {
		fail(dst.WriteFile(w.FS(), "x", []byte("hi"), 0o644))
		b, err := fs.ReadFile(dst.DirFS(w.FS(), ""), "x")
		got := string(b) + "|" + finalErr(err)
		b, err = fs.ReadFile(dst.DirFS(w.FS(), "/"), "x")
		return got + " ; " + string(b) + "|" + finalErr(err)
	})
}

// A user disk with its own DirFS method, as the real World's has.
type dirFSDisk struct{ device.Disk }

type markFS struct{}

func (markFS) Open(name string) (fs.File, error) {
	return nil, errors.New("user DirFS served " + name)
}

func (d dirFSDisk) DirFS(dir string) fs.FS { return markFS{} }

// Verifies: [leak-no-schedule-change]
// A user disk's own DirFS method serves the opens with tracking on, as
// it does off.
// Fails if: trackFS.DirFS skips the device's method (the on run opens
// through OpenFile and reads the file instead of the device's answer).
func TestTrackedDirFSUsesTheDevicesOwn(t *testing.T) {
	dirFSParity(t, func(w *dst.World, fail func(error)) string {
		fail(dst.WriteFile(w.FS(), "x", []byte("hi"), 0o644))
		f, err := dst.DirFS(w.FS(), ".").Open("x")
		if f != nil {
			return finalErr(err) + " (opened)"
		}
		return finalErr(err)
	}, RootDisk(func(env sim.Env) device.Disk { return dirFSDisk{DefaultDisk(env)} }))
}

// A user-written disk: it delegates to the default one and nothing more.
type plainUserDisk struct{ device.Disk }

// Verifies: [leaks-unreachable-while-open]
// The idle-reaper idiom: a handle whose only reference is a pending
// timer callback (w.AfterFunc(idle, func() { f.Close() })) is still
// reachable at the seed's end, so it is not a leak, on the built-in
// disk and on a user-written one; the same program whose timer doesn't
// hold the handle is reported.
// Fails if: the seed's end is judged after the scheduler's pending
// timers are dropped (Release): the reaper's handle then reads
// unreachable; or the twin is not reported (the check can't fail).
func TestLeaksIdleReaperQuietAtSeedEnd(t *testing.T) {
	run := func(reaper bool, opts ...HostOption) Result {
		o := finalOpts()
		o.Leaks = true
		return runSeed(1, o, func(h *Harness) {
			h.Host("app", func(w *dst.World) {
				arm := func() { // the handle's last holder is the timer, or nothing
					f, err := w.FS().OpenFile("idle", os.O_CREATE|os.O_RDWR, 0o644)
					if err != nil {
						h.Fail(err)
						return
					}
					if reaper {
						w.AfterFunc(10*time.Hour, func() { _ = f.Close() })
					} else {
						w.AfterFunc(10*time.Hour, func() {})
					}
				}
				arm()
				w.Sleep(time.Hour)
			}, opts...)
		}, nil)
	}
	for _, c := range []struct {
		name string
		opts []HostOption
	}{
		{"built-in disk", nil},
		{"user disk", []HostOption{RootDisk(func(env sim.Env) device.Disk { return plainUserDisk{DefaultDisk(env)} })}},
	} {
		if res := run(true, c.opts...); res.Err != nil {
			t.Errorf("%s: a handle a pending timer will close was reported: %v", c.name, res.Err)
		}
		res := run(false, c.opts...)
		var le *LeakError
		if !errors.As(res.Err, &le) {
			t.Errorf("%s: the twin whose timer drops the handle was not reported: %v", c.name, res.Err)
		}
	}
}

//go:noinline
func uacUse(f dst.File) { _, _ = f.Stat() }

//go:noinline
func uacUseA(f dst.File) { uacUse(f) }

//go:noinline
func uacUseB(f dst.File) { uacUse(f) }

// Verifies: [uac-recorded]
// Two call paths that reach the same helper line make two groups with
// the same closing and using site, kind, operation and name; the
// record's order, text and -dst.json rows are the same on every run of
// the seed, whatever the order the groups were built in.
// Fails if: the groups' sort leaves ties (it ends at the symbolized
// first user frame): map order then decides which group comes first,
// and the 100 runs give two orders.
func TestUACRecordOrderIsTotal(t *testing.T) {
	texts := map[string]int{}
	for range 100 {
		o := finalOpts()
		o.UseAfterClose = true
		res := runSeed(1, o, func(h *Harness) {
			h.Host("app", func(w *dst.World) {
				f, err := w.FS().OpenFile("u", os.O_CREATE|os.O_RDWR, 0o644)
				if err != nil {
					h.Fail(err)
					return
				}
				_ = f.Close()
				uacUseA(f)
				for range 2 {
					uacUseB(f)
				}
				w.Sleep(time.Hour)
			})
		}, nil)
		if len(res.uac.Report.Groups) < 2 {
			t.Fatalf("want two tied groups, got %d", len(res.uac.Report.Groups))
		}
		var lines []string
		for _, g := range res.uac.Report.Groups {
			lines = append(lines, g.Line())
		}
		js, err := json.Marshal(jsonUAC(res))
		if err != nil {
			t.Fatal(err)
		}
		texts[strings.Join(lines, "\n")+"\n"+string(js)]++
	}
	if len(texts) != 1 {
		t.Errorf("the record differs between runs of one seed: %d distinct texts", len(texts))
		for k, n := range texts {
			t.Logf("%d runs:\n%s", n, k)
		}
	}
}

// logTB is a testing.TB that keeps what the runner logs.
type logTB struct {
	testing.TB
	mu    sync.Mutex
	lines []string
}

func (l *logTB) Logf(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *logTB) Log(args ...any) { l.Logf("%s", fmt.Sprint(args...)) }

func (l *logTB) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// Verifies: [uac-reports-not-fails]
// The use-after-close summary and its -dst.json groups reach the user
// through Sweep and Explore, with worker processes, as they do through
// Run: the sweep's lines count the events and name both sites, and the
// JSON seed records carry use_after_close; the seed still passes.
// Fails if: Sweep or Explore drops the lines or the JSON (they were
// printed only by Run), or recording fails the seed.
func TestSweepAndExploreSurfaceUseAfterClose(t *testing.T) {
	setup := func(h *Harness) {
		h.Host("app", func(w *dst.World) {
			f := uacOpen(h, w)
			uacClose(f)
			uacUseRead(f)
			w.Sleep(time.Hour)
		})
	}
	for _, c := range []struct {
		name string
		run  func(testing.TB, Options, func(*Harness)) Report
		opts Options
	}{
		{"Sweep", Sweep, Options{Seeds: 3}},
		{"Explore", Explore, Options{Seeds: 3, Explore: ExploreOptions{Runs: 3}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.json")
			old := *flagJSON
			*flagJSON = path
			defer func() { *flagJSON = old }()
			o := c.opts
			o.Parallel = 2
			o.Faults = fault.Mix{}
			o.FaultPhase = 200 * time.Millisecond
			o.RecoveryPhase = 100 * time.Millisecond
			o.UseAfterClose = true
			lt := &logTB{TB: t}
			rep := c.run(lt, o, setup)
			if !rep.OK() || rep.Runs == 0 {
				t.Fatalf("the report: ok %v, %d runs: use after close fails nothing", rep.OK(), rep.Runs)
			}
			for _, want := range []string{"use-after-close (reporting only", "use after close (same goroutine)", "uacUseRead", "uacClose"} {
				if !strings.Contains(lt.text(), want) {
					t.Errorf("%s's log lacks %q:\n%s", c.name, want, lt.text())
				}
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("-dst.json wrote nothing: %v", err)
			}
			if n := strings.Count(string(b), `"use_after_close":[{`); n != rep.Runs {
				t.Errorf("%d of %d seed records carry use_after_close:\n%s", n, rep.Runs, b)
			}
		})
	}
}
