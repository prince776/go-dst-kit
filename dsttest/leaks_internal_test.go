package dsttest

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/sim"
)

// lockDisk is a user-written disk with advisory locks: the yielding user
// disk of the differential test, plus a dst.FileLocker. Nothing in it
// knows of tracking.
type lockDisk struct {
	*yieldDisk
	mu    sync.Mutex
	locks map[string]bool
}

func (d *lockDisk) LockFile(name string) (func() error, error) {
	d.enter()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.locks[name] {
		return nil, errors.New("lock held: " + name)
	}
	if d.locks == nil {
		d.locks = map[string]bool{}
	}
	d.locks[name] = true
	return func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.locks, name)
		return nil
	}, nil
}

// The leak scenarios. Each is a function of the process's World that
// opens one handle and returns, with `bug` deciding whether the handle
// is dropped open (the planted leak) or closed (its safe twin). They are
// noinline so the handle's last reference dies with the frame.

var errBoom = errors.New("boom")

//go:noinline
func scenFile(w *dst.World, bug bool) {
	f, err := w.FS().OpenFile("wal.log", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	if _, err := f.Write([]byte("entry")); err != nil {
		f.Close()
		return
	}
	// The error path: the safe twin closes before returning; the bug
	// forgets to.
	if err := errBoom; err != nil {
		if !bug {
			f.Close()
		}
		return
	}
	f.Close()
}

//go:noinline
func scenConn(w *dst.World, bug bool) {
	ln, err := w.Net().Listen("tcp", "localhost:7001")
	if err != nil {
		return
	}
	defer ln.Close()
	c, err := w.Net().Dial("tcp", "localhost:7001")
	if err != nil {
		return
	}
	acc, err := ln.Accept()
	if err != nil {
		return
	}
	acc.Close()
	if bug {
		return // the dialed conn is dropped open
	}
	c.Close()
}

//go:noinline
func scenListener(w *dst.World, bug bool) {
	ln, err := w.Net().Listen("tcp", "localhost:7002")
	if err != nil {
		return
	}
	if bug {
		return
	}
	ln.Close()
}

//go:noinline
func scenLock(w *dst.World, bug bool) {
	unlock, err := dst.LockFile(w.FS(), "LOCK")
	if err != nil {
		return
	}
	if bug {
		return // the unlock func is dropped
	}
	_ = unlock()
}

var leakScenarios = []struct {
	name string
	kind string // the finding's kind
	obj  string // its name
	fn   func(w *dst.World, bug bool)
}{
	{"file", "file", "wal.log", scenFile},
	{"conn", "conn", "localhost:7001", scenConn},
	{"listener", "listener", "localhost:7002", scenListener},
	{"lock", "lock", "LOCK", scenLock},
}

// leakRun runs one seed of a process that runs body, then waits, with
// the built-in devices or the user-written ones.
func leakRun(seed uint64, user, atExit bool, body func(h *Harness, w *dst.World)) (*Harness, Result) {
	opts := Options{Faults: fault.Mix{}, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true, LeaksAtExit: atExit}
	var hostOpts []HostOption
	if user {
		opts.Network = func(env sim.Env) device.Network { return newYieldNet(env) }
		hostOpts = append(hostOpts, RootDisk(func(env sim.Env) device.Disk { return &lockDisk{yieldDisk: newYieldDisk(env)} }))
	}
	var h *Harness
	res := runSeed(seed, opts, func(hh *Harness) {
		h = hh
		hh.Host("app", func(w *dst.World) {
			body(hh, w)
			w.Sleep(time.Hour)
		}, hostOpts...)
	}, nil)
	return h, res
}

func asLeak(err error) *LeakError {
	var le *LeakError
	if errors.As(err, &le) {
		return le
	}
	return nil
}

// Verifies: [leaks-unreachable-while-open]
// A handle a process drops while it is still open -- a file forgotten
// on an error path, a conn, a listener, a file lock whose unlock func is
// dropped -- fails its seed at the end with a *LeakError of Kind "leak"
// naming the kind, the name the program gave, the host, the incarnation
// and the open function; the same code with the handle closed passes.
// This holds on the built-in disk and network and on a user-written disk
// and network alike.
// Fails if: a planted leak's seed passes or its report misses the kind,
// name, host, incarnation or open function, or has another Kind; or a
// safe twin's seed fails; or the user devices' runs differ from the
// built-ins' in what they catch.
func TestLeaksPlanted(t *testing.T) {
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		for _, sc := range leakScenarios {
			t.Run(dev+"/"+sc.name, func(t *testing.T) {
				_, res := leakRun(1, user, false, func(h *Harness, w *dst.World) { sc.fn(w, true) })
				le := asLeak(res.Err)
				if le == nil {
					t.Fatalf("the planted %s leak was not caught: err %v", sc.name, res.Err)
				}
				if res.Kind != "leak" {
					t.Errorf("Kind %q, want leak", res.Kind)
				}
				want := []string{sc.kind + ` "` + sc.obj + `"`, "host app", "incarnation 0", "leaks_internal_test.go", "dsttest.scen"}
				for _, s := range want {
					if !strings.Contains(le.Message, s) {
						t.Errorf("the report lacks %q:\n%s", s, le.Message)
					}
				}
				if got := strings.Count(le.Message, "opened at"); got != 1 {
					t.Errorf("the report names %d findings, want 1:\n%s", got, le.Message)
				}
				_, twin := leakRun(1, user, false, func(h *Harness, w *dst.World) { sc.fn(w, false) })
				if twin.Err != nil {
					t.Errorf("the safe twin failed: %v", twin.Err)
				}
				if !twin.leaks.On || twin.leaks.Closed < 1 {
					t.Errorf("the twin's run recorded no close (%+v): the twin checks nothing", twin.leaks)
				}
			})
		}
	}
}

// Verifies: [leaks-unreachable-while-open]
// The liveness trap: a handle whose last use is before a long Sleep is
// unreachable during the Sleep (the compiler's liveness, not the source,
// decides), so a seed that ends in that Sleep reports it; the same
// function that uses the handle after the Sleep (runtime.KeepAlive)
// holds it, and passes -- and so does one that keeps it in a package
// variable, closed or not.
// Fails if: the dead-after-last-use handle is not reported, or the held
// one (after the Sleep) is, or the handle in a package variable is.
func TestLeaksLiveness(t *testing.T) {
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		t.Run(dev, func(t *testing.T) {
			// The process's start itself sleeps with the handle in a local.
			// Two functions, not one with a flag: liveness is per path, and
			// a use after the Sleep on any path (a KeepAlive under an if)
			// makes the handle live across it on every path.
			dead := func(h *Harness, w *dst.World) {
				f, err := w.FS().OpenFile("held.dat", os.O_CREATE|os.O_RDWR, 0o644)
				if err != nil {
					h.Failf("open: %v", err)
					return
				}
				_, _ = f.Write([]byte("x")) // the last use, before the Sleep
				w.Sleep(30 * time.Minute)
			}
			held := func(h *Harness, w *dst.World) {
				f, err := w.FS().OpenFile("held.dat", os.O_CREATE|os.O_RDWR, 0o644)
				if err != nil {
					h.Failf("open: %v", err)
					return
				}
				_, _ = f.Write([]byte("x"))
				w.Sleep(30 * time.Minute)
				runtime.KeepAlive(f) // a use after the Sleep: live across it
			}
			_, deadRes := leakRun(1, user, false, dead)
			if le := asLeak(deadRes.Err); le == nil || !strings.Contains(le.Message, `file "held.dat"`) {
				t.Errorf("a handle dead during the Sleep was not reported: %v", deadRes.Err)
			}
			_, live := leakRun(1, user, false, held)
			if live.Err != nil {
				t.Errorf("a handle used after the Sleep was reported: %v", live.Err)
			}
			// In a package variable: reachable until the test lets go.
			var open []string
			func() {
				leakGlobalMu.Lock()
				defer leakGlobalMu.Unlock()
				_, held := leakRun(1, user, false, func(h *Harness, w *dst.World) {
					f, err := w.FS().OpenFile("global.dat", os.O_CREATE|os.O_RDWR, 0o644)
					if err != nil {
						h.Failf("open: %v", err)
						return
					}
					leakGlobal = f
				})
				if held.Err != nil {
					open = append(open, held.Err.Error())
				}
				leakGlobal = nil
			}()
			if len(open) > 0 {
				t.Errorf("a handle held in a package variable was reported by Leaks: %v", open)
			}
		})
	}
}

var (
	leakGlobalMu sync.Mutex
	leakGlobal   dst.File
)

// holdThenSleep opens a file and a lock and keeps them live across a
// long Sleep (a use after it), as a process that is working with them.
//
//go:noinline
func holdThenSleep(w *dst.World) {
	f, err := w.FS().OpenFile("held.dat", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	unlock, err := dst.LockFile(w.FS(), "HELD")
	if err != nil {
		return
	}
	w.Sleep(time.Hour)
	_ = f.Close()
	_ = unlock()
}

// Verifies: [leaks-crash-quiet]
// Handles a process still held when it was killed (kill -9) are not
// leaks: killed goroutines run no defers, the handles died with the
// process. The same process with those handles leaked beforehand is
// reported ([leaks-judged-at-end]); and left alive with them held,
// nothing is.
// Fails if: the killed process's seed reports the handles it still held,
// or, the negative case, handles it dropped before the kill are not
// reported.
func TestLeaksCrashQuiet(t *testing.T) {
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		t.Run(dev, func(t *testing.T) {
			run := func(kill bool, body func(w *dst.World)) Result {
				opts := Options{Faults: fault.Mix{}, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true}
				var hostOpts []HostOption
				if user {
					opts.Network = func(env sim.Env) device.Network { return newYieldNet(env) }
					hostOpts = append(hostOpts, RootDisk(func(env sim.Env) device.Disk { return &lockDisk{yieldDisk: newYieldDisk(env)} }))
				}
				return runSeed(1, opts, func(h *Harness) {
					boots := 0
					host := h.Host("app", func(w *dst.World) {
						boots++
						if boots == 1 { // the first incarnation only
							body(w)
						}
						w.Sleep(time.Hour)
					}, hostOpts...)
					if kill {
						h.Go(func(w *dst.World) {
							w.Sleep(100 * time.Millisecond)
							host.Processes()[0].Kill()
						})
					}
				}, nil)
			}
			if res := run(true, holdThenSleep); res.Err != nil {
				t.Errorf("handles a crash dropped while held were reported: %v", res.Err)
			}
			if res := run(false, holdThenSleep); res.Err != nil {
				t.Errorf("handles held by a live process were reported: %v", res.Err)
			}
			leaky := func(w *dst.World) { scenFile(w, true); scenLock(w, true); scenConn(w, true) }
			if res := run(true, leaky); asLeak(res.Err) == nil {
				t.Errorf("handles leaked before the kill were not reported: %v", res.Err)
			}
		})
	}
}

// Verifies: [leak-judged-at-end]
// Handles that became unreachable while open are leaks whenever it
// happened: a file leaked on an error path in an incarnation that later
// exits with Exit(0), or is killed, or crashes with its host's power
// loss, is reported under plain Leaks (not LeaksAtExit); the twins that
// close it, or hold it until the end, are quiet; a handle reachable
// at the crash stays dropped-by-the-crash, quiet.
// Fails if: a handle leaked before the incarnation's end goes
// unreported for any of the three ends, a twin is reported, or the
// report differs between two runs of a seed or from a worker's.
func TestLeaksJudgedAtIncarnationEnd(t *testing.T) {
	ends := []struct {
		name string
		end  func(h *Harness, host *Host, w *dst.World)
	}{
		{"exit0", func(h *Harness, host *Host, w *dst.World) { w.Exit(0) }},
		{"kill", func(h *Harness, host *Host, w *dst.World) {
			h.Go(func(w *dst.World) { w.Sleep(time.Millisecond); host.Processes()[0].Kill() })
		}},
		{"powerloss", func(h *Harness, host *Host, w *dst.World) {
			h.Go(func(w *dst.World) { w.Sleep(time.Millisecond); host.PowerOff() })
		}},
	}
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		for _, e := range ends {
			t.Run(dev+"/"+e.name, func(t *testing.T) {
				run := func(body func(w *dst.World)) Result {
					opts := Options{Faults: fault.Mix{}, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true}
					var hostOpts []HostOption
					if user {
						opts.Network = func(env sim.Env) device.Network { return newYieldNet(env) }
						hostOpts = append(hostOpts, RootDisk(func(env sim.Env) device.Disk { return &lockDisk{yieldDisk: newYieldDisk(env)} }))
					}
					return runSeed(1, opts, func(h *Harness) {
						boots := 0
						var host *Host
						host = h.Host("app", func(w *dst.World) {
							boots++
							if boots == 1 {
								body(w)
								e.end(h, host, w)
							}
							w.Sleep(time.Hour)
						}, hostOpts...)
					}, nil)
				}
				bug := run(func(w *dst.World) { scenFile(w, true) })
				le := asLeak(bug.Err)
				if le == nil || !strings.Contains(le.Message, `file "wal.log", host app incarnation 0`) {
					t.Fatalf("the file leaked before the %s was not reported: %v", e.name, bug.Err)
				}
				if again := run(func(w *dst.World) { scenFile(w, true) }); again.Err == nil || again.Err.Error() != bug.Err.Error() {
					t.Errorf("one seed, two reports:\n%v\n---\n%v", bug.Err, again.Err)
				}
				if twin := run(func(w *dst.World) { scenFile(w, false) }); twin.Err != nil {
					t.Errorf("the closing twin was reported: %v", twin.Err)
				}
				if e.name != "exit0" { // an Exit(0) ends the goroutine: nothing is held across it
					held := run(func(w *dst.World) {
						f, err := w.FS().OpenFile("held.dat", os.O_CREATE|os.O_RDWR, 0o644)
						if err != nil {
							return
						}
						w.Go(func() { w.Sleep(time.Hour); _ = f.Close() }) // held until the end
					})
					if held.Err != nil {
						t.Errorf("a handle still held at the %s was reported: %v", e.name, held.Err)
					}
				}
			})
		}
	}
}

// Verifies: [leaks-at-exit-reports]
// With LeaksAtExit a handle still open when its process exits cleanly
// (w.Exit(0)) fails the seed, reachable or not -- here held in a package
// variable, which Leaks alone leaves quiet -- and so does one behind a
// pending "defer f.Close()", which Exit never runs; w.Exit with another
// code, and a kill, are not clean and stay quiet; closing before Exit(0)
// passes.
// Fails if: Leaks alone reports the held handle or the Exit(0)'s; or
// LeaksAtExit misses an Exit(0) with a handle open (held, or behind an
// unrun defer), or reports an Exit(1), a kill, or a closed-before-exit
// handle.
func TestLeaksAtExit(t *testing.T) {
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		t.Run(dev, func(t *testing.T) {
			leakGlobalMu.Lock()
			defer leakGlobalMu.Unlock()
			defer func() { leakGlobal = nil }()
			exit := func(atExit bool, code int, how string) Result {
				_, res := leakRun(1, user, atExit, func(h *Harness, w *dst.World) {
					f, err := w.FS().OpenFile("held.dat", os.O_CREATE|os.O_RDWR, 0o644)
					if err != nil {
						h.Failf("open: %v", err)
						return
					}
					switch how {
					case "global":
						leakGlobal = f
					case "defer":
						defer f.Close() // Exit runs no defers
					case "closed":
						f.Close()
					}
					w.Exit(code)
				})
				return res
			}
			for _, how := range []string{"global", "defer"} {
				if res := exit(false, 0, how); res.Err != nil {
					t.Errorf("%s: Leaks alone reported a handle open at Exit(0): %v", how, res.Err)
				}
				res := exit(true, 0, how)
				le := asLeak(res.Err)
				if le == nil || !strings.Contains(le.Message, `file "held.dat"`) || !strings.Contains(le.Message, "exited cleanly") {
					t.Errorf("%s: LeaksAtExit missed the handle open at Exit(0): %v", how, res.Err)
				}
				if exit(true, 1, how).Err != nil {
					t.Errorf("%s: a handle open at Exit(1) was reported: not a clean exit", how)
				}
			}
			if res := exit(true, 0, "closed"); res.Err != nil {
				t.Errorf("a handle closed before Exit(0) was reported: %v", res.Err)
			}
		})
	}
}

// Verifies: [leaks-at-exit-reports]
// A termination (SIGTERM) that drains is a clean exit: a process that
// returns from its goroutines while a handle is still open is reported
// by LeaksAtExit with that incarnation; one that closes first is not.
// Fails if: the drained process's open handle is not reported, or the
// one that closed is.
func TestLeaksAtExitTerminate(t *testing.T) {
	const grace, downtime, drain = 300 * time.Millisecond, 200 * time.Millisecond, 100 * time.Millisecond
	mix := fault.Enable("process.terminate").Set("process.terminate", fault.OffShare(0),
		fault.Every(700*time.Millisecond, 700*time.Millisecond),
		fault.Size(grace, grace).PerEvent(fault.Fixed()), fault.Lasting(downtime, downtime).PerEvent(fault.Fixed()))
	run := func(closeFirst bool) Result {
		opts := Options{Faults: mix, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second, Clock: ClockOptions{Synchronized: true}, Leaks: true, LeaksAtExit: true}
		return runSeed(3, opts, func(h *Harness) {
			h.Host("drains", func(w *dst.World) {
				f, err := w.FS().OpenFile("held.txt", os.O_CREATE|os.O_RDWR, 0o644)
				if err != nil {
					h.Failf("open: %v", err)
					return
				}
				ctx, stop := dst.NotifyContext(w, context.Background(), syscall.SIGTERM)
				w.Go(func() {
					dst.Done(ctx).Recv()
					w.Sleep(drain)
					stop()
					if closeFirst {
						f.Close()
					}
					// every goroutine returns: the process exits cleanly
				})
			})
		}, nil)
	}
	res := run(false)
	le := asLeak(res.Err)
	if le == nil || !strings.Contains(le.Message, `file "held.txt", host drains incarnation 0`) {
		t.Errorf("the drained process's open handle was not reported: %v", res.Err)
	}
	if res := run(true); res.Err != nil {
		t.Errorf("the process that closed before draining was reported: %v", res.Err)
	}
}

// Verifies: [leaks-deterministic]
// The same seed gives the same leak report -- the same text, the same
// Signature -- run twice in this process, and in a worker process: the
// findings are sorted by open site, name and kind, not by address or
// registration order, and merged when equal. The report is for several
// findings: a loop's leaks are one line with a count.
// Fails if: two runs of one seed differ in their report text or
// Signature, or the worker's seed differs from the in-process one's, or
// the report is not sorted by (site, name), or the loop's four leaks
// aren't one counted line (or the run has no worker to compare with and
// doesn't say so).
func TestLeaksDeterministic(t *testing.T) {
	body := func(h *Harness, w *dst.World) {
		scenLock(w, true)
		scenListener(w, true)
		for range 4 {
			scenFile(w, true) // one finding with a count
		}
		scenConn(w, true)
		scenFile(w, false)
	}
	for _, user := range []bool{false, true} {
		dev := map[bool]string{false: "builtin", true: "user"}[user]
		t.Run(dev, func(t *testing.T) {
			_, a := leakRun(1, user, false, body)
			_, b := leakRun(1, user, false, body)
			la, lb := asLeak(a.Err), asLeak(b.Err)
			if la == nil || lb == nil {
				t.Fatalf("no leak reports: %v / %v", a.Err, b.Err)
			}
			if la.Message != lb.Message || Signature(a.Err) != Signature(b.Err) {
				t.Errorf("one seed, two reports:\n%s\n---\n%s", la.Message, lb.Message)
			}
			if !strings.Contains(la.Message, "(x4)") || strings.Count(la.Message, "file \"wal.log\"") != 1 {
				t.Errorf("the loop's four leaks are not one counted line:\n%s", la.Message)
			}
			// Sorted by site (the scen functions' lines in the source
			// order of names: scenConn, scenFile, scenListener, scenLock).
			var order []string
			for _, line := range strings.Split(la.Message, "\n") {
				if i := strings.Index(line, "dsttest.scen"); i >= 0 && strings.HasPrefix(line, "  ") {
					order = append(order, strings.SplitN(line[i:], " ", 2)[0])
				}
			}
			want := []string{"dsttest.scenConn", "dsttest.scenFile", "dsttest.scenListener", "dsttest.scenLock"}
			if strings.Join(order, ",") != strings.Join(want, ",") {
				t.Errorf("findings in order %v, want sorted by site: %v", order, want)
			}
			if strings.Contains(strings.SplitN(la.Message, "\n", 2)[0], ".go:") {
				t.Errorf("the signature line holds a file position: %q", la.Message)
			}
			// The same seed in a worker process: the same text.
			if !execution.Supported() {
				t.Skip("no worker processes here: the in-process half only")
			}
			opts := Options{Parallel: 1, Faults: fault.Mix{}, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true}
			var hostOpts []HostOption
			if user {
				opts.Network = func(env sim.Env) device.Network { return newYieldNet(env) }
				hostOpts = append(hostOpts, RootDisk(func(env sim.Env) device.Disk { return &lockDisk{yieldDisk: newYieldDisk(env)} }))
			}
			r := newRunner(t, opts, func(h *Harness) {
				h.Host("app", func(w *dst.World) { body(h, w); w.Sleep(time.Hour) }, hostOpts...)
			})
			res := r.Run([]Path{{Seed: 1}}, variant{})
			r.Close()
			wl := asLeak(res[0].Err)
			if wl == nil {
				t.Fatalf("the worker's seed made no leak report: %v", res[0].Err)
			}
			if res[0].Kind != "leak" {
				t.Errorf("worker Kind %q, want leak: the kind must cross the pipe", res[0].Kind)
			}
			if wl.Message != la.Message || Signature(res[0].Err) != Signature(a.Err) {
				t.Errorf("worker and in-process reports differ:\n%s\n---\n%s", wl.Message, la.Message)
			}
		})
	}
}

// Verifies: [leaks-joins-seed-failure]
// A seed that fails on its own and also leaks keeps its own failure
// first: errors.As finds both, the message shows the seed's own failure
// first, the Kind and the Signature are the seed's own -- in this process
// and across a worker's pipe -- and the replay line carries the flags the
// run had by flag.
// Fails if: the leak hides the seed's failure (its Kind, Signature, or
// errors.As to it), or the findings are lost, or the replay line drops a
// detection flag the run had.
func TestLeaksJoinSeedFailure(t *testing.T) {
	opts := Options{Faults: fault.Mix{}, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true}
	setup := func(h *Harness) {
		h.Host("app", func(w *dst.World) { scenFile(w, true); w.Sleep(time.Hour) })
		h.Go(func(w *dst.World) {
			w.Sleep(50 * time.Millisecond)
			h.FailCheck("own-check", errors.New("the seed's own failure"))
		})
	}
	res := RunSeed(1, opts, setup, nil) // through the encoding a worker's result takes
	var inv *InvariantError
	le := asLeak(res.Err)
	if le == nil || !errors.As(res.Err, &inv) || inv.Name != "own-check" {
		t.Fatalf("the joined error lost a part: %v", res.Err)
	}
	if res.Kind != "always" {
		t.Errorf("Kind %q, want the seed's own (always)", res.Kind)
	}
	msg := res.Err.Error()
	if i, j := strings.Index(msg, "the seed's own failure"), strings.Index(msg, "wal.log"); i < 0 || j < 0 || i > j {
		t.Errorf("the seed's own failure should come first:\n%s", msg)
	}
	if sig := Signature(res.Err); strings.Contains(sig, "leak") {
		t.Errorf("the findings hijacked the Signature: %q", sig)
	}
	// The replay line: the detection flags a run had by flag.
	got := replayLine("TestX", 1, Path{Seed: 7}, "", "", []string{"-dst.leaks", "-dst.leaksatexit"})
	if !strings.HasSuffix(got, "-dst.v -dst.leaks -dst.leaksatexit") {
		t.Errorf("the replay line drops the detection flags: %q", got)
	}
	if got := bazelReplayLine("//x:y", "TestX", 1, Path{Seed: 7}, []string{"-dst.leaks"}); !strings.Contains(got, "--test_arg=-dst.leaks") {
		t.Errorf("the Bazel replay line drops the detection flags: %q", got)
	}
}

// Verifies: [leaks-report-caps]
// A seed whose handle registry hit its cap records it (Result's leak
// numbers, which cross the worker pipe), the sweep's summary line says
// so, and the cap alone fails no seed.
// Fails if: a capped seed fails for the cap, or its record doesn't say
// capped, or the sweep's lines don't mention the cap; or, the negative
// case, an uncapped run's lines mention one.
func TestLeaksCapReported(t *testing.T) {
	old := resourcetrack.SetMaxOpenForTest(2)
	defer resourcetrack.SetMaxOpenForTest(old)
	_, res := leakRun(1, false, false, func(h *Harness, w *dst.World) {
		var fs []dst.File
		for i := range 4 {
			f, err := w.FS().OpenFile("f"+string(rune('a'+i)), os.O_CREATE|os.O_RDWR, 0o644)
			if err == nil {
				fs = append(fs, f)
			}
		}
		w.Sleep(time.Second)
		runtime.KeepAlive(fs)
	})
	if res.Err != nil {
		t.Fatalf("the cap alone failed the seed: %v", res.Err)
	}
	if !res.leaks.Capped {
		t.Errorf("the seed's record does not say the registry capped: %+v", res.leaks)
	}
	lines := strings.Join(leakLines(Report{Runs: 1, Results: []Result{res}}), "\n")
	if !strings.Contains(lines, "cap of 2") {
		t.Errorf("the sweep's summary doesn't mention the cap:\n%s", lines)
	}
	resourcetrack.SetMaxOpenForTest(old)
	_, plain := leakRun(1, false, false, func(h *Harness, w *dst.World) { scenFile(w, false) })
	if l := strings.Join(leakLines(Report{Runs: 1, Results: []Result{plain}}), "\n"); strings.Contains(l, "cap") || plain.leaks.Capped {
		t.Errorf("an uncapped run reports a cap: %s", l)
	}
}

// Verifies: [leak-judged-at-end]
// The report for a handle leaked before an incarnation's end is the same
// in a worker process as in this one.
// Fails if: the worker's seed isn't reported as a leak of the same text
// and Signature as the in-process run's.
func TestLeaksJudgedAtEndWorker(t *testing.T) {
	if !execution.Supported() {
		t.Skip("no worker processes here: seeds run in this process")
	}
	opts := Options{Parallel: 1, Faults: fault.Mix{}, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true}
	setup := func(h *Harness) {
		boots := 0
		var host *Host
		host = h.Host("app", func(w *dst.World) {
			boots++
			if boots == 1 {
				scenFile(w, true)
				scenLock(w, true)
				h.Go(func(w *dst.World) { w.Sleep(time.Millisecond); host.Processes()[0].Kill() })
			}
			w.Sleep(time.Hour)
		})
	}
	in := RunSeed(1, opts, setup, nil)
	r := newRunner(t, opts, setup)
	res := r.Run([]Path{{Seed: 1}}, variant{})
	r.Close()
	li, lw := asLeak(in.Err), asLeak(res[0].Err)
	if li == nil || lw == nil || res[0].Kind != "leak" {
		t.Fatalf("no leak report: in-process %v, worker %v (kind %q)", in.Err, res[0].Err, res[0].Kind)
	}
	if li.Message != lw.Message || Signature(in.Err) != Signature(res[0].Err) {
		t.Errorf("worker and in-process reports differ:\n%s\n---\n%s", lw.Message, li.Message)
	}
}
