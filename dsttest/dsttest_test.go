package dsttest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/realworld"
)

// ---- a tiny durable log, with a planted bug ----

// logServer appends records to a log file, acking each one. With fsync it
// acks only after Sync; without, before (the bug: acked data can be lost).
func logServer(fsync bool, acked *[]string) func(w *dst.World) {
	return func(w *dst.World) {
		fsys := w.FS()
		f, err := fsys.OpenFile("log", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			panic(err)
		}
		if err := dst.SyncDir(fsys, "."); err != nil {
			panic(err)
		}
		for i := 0; ; i++ {
			rec := fmt.Sprintf("%d-%d\n", w.Now().UnixNano(), i)
			if _, err := f.Write([]byte(rec)); err != nil {
				panic(err)
			}
			if fsync {
				if err := f.Sync(); err != nil {
					panic(err)
				}
			}
			*acked = append(*acked, rec)
			w.Sleep(time.Duration(1+w.Rand().IntN(20)) * time.Millisecond)
		}
	}
}

func logSetup(fsync bool) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var acked []string
		db := h.Host("db", logServer(fsync, &acked))
		h.Final("acked records survive", func(w *dst.World) error {
			b, err := dst.ReadFile(db.World().FS(), "log")
			if err != nil {
				return err
			}
			for _, rec := range acked {
				if !bytes.Contains(b, []byte(rec)) {
					return fmt.Errorf("acked record %q is gone", strings.TrimSpace(rec))
				}
			}
			return nil
		})
	}
}

var crashes = dsttest.Options{Seeds: 100, Faults: fault.Enable("host.power-loss", "points.latency"), FaultPhase: 2 * time.Second, RecoveryPhase: time.Second}

// Verifies: [finds-planted-bugs], [failures-replay]
// Fails if: the runner misses a log that acks before fsync, flags the
// correct log, or a failing seed doesn't replay identically.
func TestFindsLostWrites(t *testing.T) {
	// Both sweeps first, then the checks (see dsttest's "Worker processes").
	correct := dsttest.Sweep(t, crashes, logSetup(true))
	rep := dsttest.Sweep(t, crashes, logSetup(false))
	if !correct.OK() {
		t.Fatalf("the correct log failed: %+v", correct.Failed)
	}
	if len(rep.Failed) == 0 {
		t.Fatal("100 seeds never caught a log that acks before fsync")
	}
	f := rep.Failed[0]
	var fe *dsttest.FinalError
	if !errors.As(f.Err, &fe) {
		t.Fatalf("seed %d failed with %v, want a failed final check", f.Seed, f.Err)
	}
	again := dsttest.RunSeed(f.Seed, crashes, logSetup(false), nil)
	if again.Err == nil || again.Err.Error() != f.Err.Error() || again.Fingerprint != f.Fingerprint {
		t.Fatalf("seed %d didn't replay: %v vs %v", f.Seed, f.Err, again.Err)
	}
	if len(rep.Nondeterministic) > 0 {
		t.Fatal(rep.Nondeterministic[0])
	}
}

// Verifies: [finds-planted-bugs]
// Fails if: a goroutine pool that can deadlock passes 100 seeds.
func TestFindsDeadlock(t *testing.T) {
	pool := func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			jobs := dst.MakeChan[int](w, 2)
			results := dst.MakeChan[int](w, 2)
			for range 3 {
				w.Go(func() {
					for j := range jobs.All() {
						w.Sleep(time.Duration(w.Rand().IntN(5)) * time.Millisecond)
						if w.Rand().IntN(3) == 0 {
							jobs.Send(j) // retry by re-enqueueing: can deadlock
							continue
						}
						results.Send(j)
					}
				})
			}
			w.Go(func() {
				for i := range 20 {
					jobs.Send(i)
				}
			})
			for range 20 {
				results.Recv()
			}
		})
	}
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 100, FaultPhase: time.Second, RecoveryPhase: time.Second}, pool)
	if len(rep.Failed) == 0 || !dsttest.IsDeadlock(rep.Failed[0].Err) {
		t.Fatalf("want a deadlock, got %+v", rep.Failed)
	}
}

// Verifies: [nondeterminism-reported]
// Fails if: behaviour decided by map order isn't reported, or the report
// doesn't name the first differing step and the code that ran before it
// (the map-ranging goroutine and its Sleep's line).
func TestNondeterminismReported(t *testing.T) {
	_, _, line, _ := runtime.Caller(0)
	sleepLine := fmt.Sprintf("%d", line+5) // the w.Sleep below
	leaky := func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			for k := range map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true} {
				w.Sleep(time.Duration(k) * time.Millisecond)
			}
		})
	}
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 10, DeterminismChecks: 10, FaultPhase: time.Second, RecoveryPhase: time.Second}, leaky)
	if len(rep.Nondeterministic) == 0 {
		t.Fatal("map-order nondeterminism wasn't reported")
	}
	located := 0
	for _, d := range rep.Nondeterministic {
		// Every pinpoint rerun may iterate the map in the same order (12
		// reruns, about once in a thousand sweeps): the report then says so
		// instead of locating, which is right, so that seed isn't counted.
		if d.At == "" || strings.Contains(d.At, "the pinpoint reruns all played the same") {
			continue
		}
		located++
		if !strings.Contains(d.At, "first difference at step") || !strings.Contains(d.At, "TestNondeterminismReported.func1.1:"+sleepLine) {
			t.Errorf("the report doesn't name the step and the Sleep at line %s:\n%v", sleepLine, d)
		}
	}
	if located == 0 {
		t.Errorf("no divergence was located to a step: %v", rep.Nondeterministic[0])
	}
	t.Logf("%v", rep.Nondeterministic[0])
}

// Verifies: [nondeterminism-reported] (draws)
// Draws that differ before any decision does: the report must locate
// them at the step the draws happen, not later where the decisions first
// differ. Fails if it doesn't.
func TestNondeterministicDrawsLocated(t *testing.T) {
	draws := func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			for k := range map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true} {
				if k == 3 {
					break
				}
				w.Rand().Uint64()
			}
			w.Sleep(time.Millisecond)
			w.Sleep(time.Duration(w.Rand().IntN(1000)) * time.Microsecond)
		})
	}
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 10, DeterminismChecks: 10, FaultPhase: time.Second, RecoveryPhase: time.Second}, draws)
	if len(rep.Nondeterministic) == 0 {
		t.Fatal("draw-count nondeterminism wasn't reported")
	}
	drawsLocated := 0
	for _, d := range rep.Nondeterministic {
		// Unlocated: no step, or every pinpoint rerun iterated the map
		// the same way in this process (Go's small-map order can repeat),
		// which the report says instead of guessing a step.
		if d.At == "" || !strings.Contains(d.At, "first difference") {
			continue
		}
		if !strings.Contains(d.At, "in the random draws") {
			t.Errorf("draws that differed before any decision weren't located as draws:\n%v", d)
		}
		drawsLocated++
	}
	if drawsLocated == 0 {
		t.Errorf("no draw divergence was located to a step: %v", rep.Nondeterministic[0])
	}
}

// Verifies: [nondeterminism-reported] (the negative)
// Fails if deterministic code is reported as nondeterministic.
func TestDeterministicNotReported(t *testing.T) {
	det := func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) { w.Sleep(time.Millisecond) })
	}
	if rep := dsttest.Sweep(t, dsttest.Options{Seeds: 10, DeterminismChecks: 10}, det); len(rep.Nondeterministic) > 0 {
		t.Fatal(rep.Nondeterministic[0])
	}
}

// Verifies: [always-checked]
// Fails if: a broken invariant isn't caught at the step it breaks.
func TestAlwaysChecked(t *testing.T) {
	r := dsttest.RunSeed(1, dsttest.Options{ExactTime: true}, func(h *dsttest.Harness) {
		n := 0
		h.Go(func(w *dst.World) {
			for {
				n++
				w.Sleep(time.Millisecond)
			}
		})
		h.Always("n stays under 50", func() error {
			if n >= 50 {
				return fmt.Errorf("n = %d", n)
			}
			return nil
		})
	}, nil)
	var ie *dsttest.InvariantError
	if !errors.As(r.Err, &ie) || !strings.Contains(r.Err.Error(), "n = 50") || r.SimTime > 60*time.Millisecond {
		t.Fatalf("got %v at %v", r.Err, r.SimTime)
	}
}

// Verifies: [recovery-phase]
// Fails if: a machine is down or the network cut during recovery, or no
// faults happened before it.
func TestRecoveryPhase(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 30, Faults: dsttest.DefaultFaults(), FaultPhase: 5 * time.Second, RecoveryPhase: 2 * time.Second}, func(h *dsttest.Harness) {
		for _, n := range []string{"a", "b", "c"} {
			// Synced writes in a loop: power loss inside I/O must also stop
			// for the recovery phase (it once didn't).
			h.Host(n, func(w *dst.World) {
				// It restarts after a power loss inside I/O during the fault
				// phase, when the disk may be failing: retry the open.
				f, err := w.FS().OpenFile("f", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
				for err != nil {
					w.Sleep(time.Millisecond)
					f, err = w.FS().OpenFile("f", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
				}
				for {
					f.Write([]byte("x"))
					f.Sync()
					w.Sleep(time.Millisecond)
				}
			})
		}
		h.Always("everything is up during recovery", func() error {
			if h.Phase() < dsttest.Recovery {
				return nil
			}
			for _, m := range h.Hosts() {
				if m.Dead() {
					return fmt.Errorf("%s is down in phase %v", m.Name(), h.Phase())
				}
			}
			return nil
		})
		h.Sometimes("host powered off")
		h.Sometimes("fault: link.cut")
	})
	if !rep.OK() {
		t.Fatalf("%+v %v %v", rep.Failed, rep.Nondeterministic, rep.NeverHappened)
	}
}

// recorder captures what Run reports instead of failing the real test.
type recorder struct {
	testing.TB
	errs, logs []string
}

func (r *recorder) Helper()                      {}
func (r *recorder) Name() string                 { return "TestStore/sub" }
func (r *recorder) Errorf(f string, args ...any) { r.errs = append(r.errs, fmt.Sprintf(f, args...)) }
func (r *recorder) Error(args ...any)            { r.errs = append(r.errs, fmt.Sprint(args...)) }
func (r *recorder) Logf(f string, args ...any)   { r.logs = append(r.logs, fmt.Sprintf(f, args...)) }
func (r *recorder) Fatalf(f string, args ...any) { panic(fmt.Sprintf(f, args...)) }

// Run reports a failing seed with its fault mix and the replay command.
func TestRunReportsReplay(t *testing.T) {
	rec := &recorder{TB: t}
	dsttest.Run(rec, dsttest.InProcessForTest(crashes), logSetup(false))
	if len(rec.errs) == 0 {
		t.Fatal("no failure reported")
	}
	msg := rec.errs[0]
	for _, want := range []string{"failed: final check", "faults: host.power-loss (every ~", "replay: go test ", "-run '^TestStore$/^sub$' -v github.com/prince776/go-dst-kit/dsttest -dst.seed="} {
		if !strings.Contains(msg, want) {
			t.Fatalf("report lacks %q:\n%s", want, msg)
		}
	}
	rec = &recorder{TB: t}
	dsttest.Run(rec, dsttest.InProcessForTest(crashes), logSetup(true))
	if len(rec.errs) > 0 || !strings.Contains(strings.Join(rec.logs, "\n"), "host powered off") {
		t.Fatalf("errors %v, logs %v", rec.errs, rec.logs)
	}
}

// Verifies: [workload-finishes]
// Fails if: a goroutine leaked by a workload goroutine goes unreported, or
// a background goroutine started from setup is.
func TestLeakedGoroutineReported(t *testing.T) {
	leak := func(h *dsttest.Harness) {
		h.World().Go(func() { // background: allowed to run forever
			for {
				h.World().Sleep(time.Millisecond)
			}
		})
		h.Go(func(w *dst.World) {
			ch := dst.MakeChan[int](w, 0)
			w.GoNamed("leaker", func() { ch.Send(1) }) // nobody receives
		})
	}
	r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, leak, nil)
	var se *dsttest.StuckError
	if !errors.As(r.Err, &se) || len(se.Stuck) != 1 || len(se.Slow) != 0 || !strings.Contains(se.Stuck[0], "leaker (started by workload1)") {
		t.Fatalf("got %v", r.Err)
	}
}

// Verifies: [workload-finishes]
// Fails if: a goroutine a workload goroutine started on another machine
// counts as unfinished after that machine's crash or kill ended it, or one
// on a machine that stays up and blocks forever goes unreported.
func TestCrashEndsWorkloadGoroutines(t *testing.T) {
	for _, end := range []string{"crash", "kill", "none"} {
		r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
			m := h.Host("db", func(w *dst.World) {})
			h.Go(func(w *dst.World) {
				mw := m.World()
				mw.GoNamed("flusher", func() { dst.MakeChan[int](mw, 0).Recv() }) // never
				switch end {
				case "crash":
					m.PowerOff()
					m.PowerOn()
				case "kill":
					m.Kill()
					m.PowerOn()
				}
			})
		}, nil)
		var se *dsttest.StuckError
		switch {
		case end != "none" && r.Err != nil:
			t.Errorf("%s: %v", end, r.Err)
		case end == "none" && (!errors.As(r.Err, &se) || len(se.Stuck) != 1 || !strings.Contains(se.Stuck[0], "flusher (started by workload1)")):
			t.Errorf("none: got %v", r.Err)
		}
	}
}

// Verifies: [slow-is-not-stuck]
// Fails if: a goroutine that finishes late is called stuck, one blocked
// forever is called slow, or the lateness isn't reported.
func TestSlowIsNotStuck(t *testing.T) {
	r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) { w.Sleep(2495 * time.Millisecond) }) // ends 0.5s after recovery
		h.Go(func(w *dst.World) {
			dst.MakeChan[int](w, 0).Recv() // never
		})
		h.Go(func(w *dst.World) { w.Sleep(time.Millisecond) }) // finishes in time
	}, nil)
	var se *dsttest.StuckError
	if !errors.As(r.Err, &se) {
		t.Fatalf("got %v", r.Err)
	}
	if len(se.Slow) != 1 || !strings.Contains(se.Slow[0], "workload1: finished ~500ms after") {
		t.Fatalf("slow = %q", se.Slow)
	}
	if len(se.Stuck) != 1 || !strings.Contains(se.Stuck[0], "workload2") {
		t.Fatalf("stuck = %q", se.Stuck)
	}
	if !dsttest.IsDeadlock(r.Err) {
		t.Fatal("a stuck goroutine isn't reported as a deadlock")
	}
	// Only slow: not a deadlock.
	r = dsttest.RunSeed(1, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) { w.Sleep(2500 * time.Millisecond) })
	}, nil)
	if !errors.As(r.Err, &se) || len(se.Stuck) != 0 || len(se.Slow) != 1 || dsttest.IsDeadlock(r.Err) {
		t.Fatalf("got %v", r.Err)
	}
}

// Verifies: [never-crash]
// Fails if: the runner crashes a NeverCrash machine, or stops crashing the
// others.
func TestNeverCrash(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 50, Faults: fault.Enable("host.power-loss", "points.latency").Enable(faults.PowerLossEffects()...), FaultPhase: 5 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		boots := map[string]int{}
		for _, n := range []string{"safe", "a", "b"} {
			var opts []dsttest.HostOption
			if n == "safe" {
				opts = append(opts, dsttest.NeverCrash())
			}
			h.Host(n, func(w *dst.World) {
				boots[n]++
				f, _ := w.FS().OpenFile("f", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
				for {
					f.Write([]byte("x"))
					f.Sync()
					w.Sleep(10 * time.Millisecond)
				}
			}, opts...)
		}
		h.Final("count", func(*dst.World) error {
			for _, n := range []string{"safe", "a", "b"} {
				h.Note("restarts "+n, boots[n]-1)
			}
			return nil
		})
	})
	if !rep.OK() {
		t.Fatalf("%+v", rep.Failed)
	}
	crashes := map[string]int{}
	for _, n := range []string{"safe", "a", "b"} {
		crashes[n] = dsttest.SumNotes[int](rep, "restarts "+n)
	}
	if crashes["safe"] != 0 || crashes["a"] == 0 || crashes["b"] == 0 {
		t.Fatalf("restarts per machine: %v", crashes)
	}
}

// firstSeedHelper reports the sweep's first seed when run as a subprocess.
func TestFirstSeedHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "1" {
		t.Skip("subprocess helper for TestFirstSeedFlag")
	}
	rep := dsttest.Run(t, dsttest.Options{Seeds: 1}, func(h *dsttest.Harness) {}) // the flag shapes Run
	fmt.Printf("first=%d\n", rep.FirstSeed)
}

// Verifies: [fresh-seeds]
// Fails if: -dst.first=random repeats the same seed, or -dst.first=N is
// ignored.
func TestFirstSeedFlag(t *testing.T) {
	first := func(arg string) string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFirstSeedHelper$", "-dst.first="+arg)
		cmd.Env = append(os.Environ(), "DSTTEST_HELPER=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		for _, l := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(l, "first="); ok {
				return v
			}
		}
		t.Fatalf("no first seed in %s", out)
		return ""
	}
	if got := first("77"); got != "77" {
		t.Fatalf("-dst.first=77 started at %s", got)
	}
	a, b := first("random"), first("random")
	if a == b || a == "1" {
		t.Fatalf("random first seeds %s and %s", a, b)
	}
}

// TestKeepGoingHelper runs a sweep whose every seed fails, when run as a
// subprocess.
func TestKeepGoingHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "1" {
		t.Skip("subprocess helper for TestKeepGoingFlag")
	}
	dsttest.Run(t, dsttest.Options{Seeds: 6, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1},
		func(h *dsttest.Harness) { h.Go(func(w *dst.World) { h.Failf("every seed fails") }) })
}

// Verifies: [keepgoing-lists-all]
// (-dst.parallel=3: the sweep stops after the failures of the seeds in
// flight, so fewer than three at once would list fewer.)
// Fails if: -dst.keepgoing lists fewer than all six failing seeds, or
// without it more than three are listed.
func TestKeepGoingFlag(t *testing.T) {
	listed := func(args ...string) int {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestKeepGoingHelper$", "-dst.bundle=off", "-dst.parallel=3"}, args...)...)
		cmd.Env = append(os.Environ(), "DSTTEST_HELPER=1")
		out, _ := cmd.CombinedOutput() // it fails, by design
		return len(regexp.MustCompile(`seed \d+ failed`).FindAllIndex(out, -1))
	}
	if n := listed("-dst.keepgoing"); n != 6 {
		t.Errorf("-dst.keepgoing listed %d failing seeds, want all 6", n)
	}
	if n := listed(); n != 3 {
		t.Errorf("without KeepGoing, %d failing seeds listed, want the first 3", n)
	}
}

// TestJSONHelper runs a sweep whose even seeds fail a Final check, when
// run as a subprocess.
func TestJSONHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "1" {
		t.Skip("subprocess helper for TestJSONFlag")
	}
	dsttest.Run(t, dsttest.Options{Seeds: 6, FirstSeed: 10, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1},
		func(h *dsttest.Harness) {
			h.Go(func(w *dst.World) {})
			h.Final("odd seeds", func(w *dst.World) error {
				if h.Seed()%2 == 0 {
					return errors.New("an even seed")
				}
				return nil
			})
		})
}

// Verifies: [json-records]
// Fails if: -dst.json misses a seed's record or the summary, or a record
// doesn't name its failure's kind and check, its replay command, or the
// bundle the report printed; or "-" doesn't write to stdout.
func TestJSONFlag(t *testing.T) {
	sweep := func(args ...string) []byte {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestJSONHelper$", "-dst.keepgoing", "-dst.bundle=" + t.TempDir()}, args...)...)
		cmd.Env = append(os.Environ(), "DSTTEST_HELPER=1")
		out, _ := cmd.CombinedOutput() // it fails, by design
		return out
	}
	file := t.TempDir() + "/runs.jsonl"
	out := sweep("-dst.json=" + file)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	check := func(where string, lines []string) {
		if len(lines) != 7 {
			t.Fatalf("%s: %d records, want 6 seeds and a summary:\n%s", where, len(lines), strings.Join(lines, "\n"))
		}
		for i, line := range lines[:6] {
			var rec dsttest.SeedRecord
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatal(err)
			}
			seed := uint64(10 + i)
			if rec.Kind != "seed" || rec.Schema != dsttest.JSONSchema || rec.Seed != seed || rec.Index != i || rec.Test != "TestJSONHelper" ||
				!strings.Contains(rec.Replay, "-run '^TestJSONHelper$'") || !strings.Contains(rec.Replay, fmt.Sprintf("-dst.seed=%d ", seed)) {
				t.Fatalf("%s: record %d: %s", where, i, line)
			}
			fails := seed%2 == 0
			if fails != (rec.Outcome == "fail") || fails != (rec.Failure != nil) || (fails && (rec.Failure.Kind != "final" || rec.Failure.Check != "odd seeds" || !strings.Contains(rec.Failure.Message, "an even seed"))) {
				t.Fatalf("%s: seed %d: %s", where, seed, line)
			}
			// The first failing seed's bundle, as the report printed it.
			if want := seed == 10; want != (rec.Bundle != "") || (want && !bytes.Contains(out, []byte("bundle: "+rec.Bundle+" "))) {
				t.Fatalf("%s: seed %d: bundle %q; the report:\n%s", where, seed, rec.Bundle, out)
			}
		}
		var sum dsttest.SummaryRecord
		if err := json.Unmarshal([]byte(lines[6]), &sum); err != nil {
			t.Fatal(err)
		}
		if sum.Kind != "summary" || sum.Schema != dsttest.JSONSchema || sum.Runs != 6 || sum.Failures != 3 || sum.OK || sum.FirstSeed != 10 {
			t.Fatalf("%s: summary %s", where, lines[6])
		}
	}
	check("file", strings.Split(strings.TrimSpace(string(data)), "\n"))
	out = sweep("-dst.json=-")
	check("stdout", regexp.MustCompile(`(?m)^\{"kind":.*$`).FindAllString(string(out), -1))
}

// Verifies: [misuse-reported] (from an invariant)
// Fails if: an Always invariant that uses the World isn't reported as such.
func TestAlwaysMisuse(t *testing.T) {
	r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) { w.Sleep(time.Millisecond) })
		h.Always("sleeps", func() error {
			h.World().Sleep(time.Millisecond) // wrong: invariants only read state
			return nil
		})
	}, nil)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "an invariant (Always)") || !strings.Contains(r.Err.Error(), "dsttest_test.go") {
		t.Fatalf("got %v", r.Err)
	}
}

// Verifies: [skew-explores]
// Fails if: a clock leaves its bounds, fast, slow or at-bound clocks never
// occur, or Synchronized leaves any skew.
func TestSkewExplores(t *testing.T) {
	type clk struct {
		off  time.Duration
		rate float64
	}
	collect := func(c dsttest.ClockOptions) []clk {
		rep := dsttest.Sweep(t, dsttest.Options{Seeds: 40, Clock: c, FaultPhase: time.Millisecond, RecoveryPhase: time.Millisecond}, func(h *dsttest.Harness) {
			for _, n := range []string{"a", "b", "c"} {
				m := h.Host(n, func(w *dst.World) {})
				off, rate := m.Clock()
				h.Note("off", off)
				h.Note("rate", rate)
			}
		})
		var all []clk
		offs, rates := dsttest.NotesOf[time.Duration](rep, "off"), dsttest.NotesOf[float64](rep, "rate")
		for i := range offs {
			all = append(all, clk{offs[i], rates[i]})
		}
		return all
	}
	const maxOff, maxDrift = 5 * time.Millisecond, 0.01
	// Both sweeps first, then the checks (see dsttest's "Worker processes").
	skewed, synced := collect(dsttest.ClockOptions{MaxOffset: maxOff, MaxDrift: maxDrift}), collect(dsttest.ClockOptions{Synchronized: true})
	var fast, slow, atBound bool
	for _, c := range skewed {
		if c.off < -maxOff || c.off > maxOff || c.rate < 1-maxDrift || c.rate > 1+maxDrift {
			t.Fatalf("clock %+v outside the bounds", c)
		}
		fast = fast || c.rate > 1
		slow = slow || c.rate < 1
		atBound = atBound || c.rate == 1+maxDrift || c.rate == 1-maxDrift || c.off == maxOff || c.off == -maxOff
	}
	if !fast || !slow || !atBound {
		t.Fatalf("fast %v, slow %v, at a bound %v", fast, slow, atBound)
	}
	for _, c := range synced {
		if c.off != 0 || c.rate != 1 {
			t.Fatalf("Synchronized gave clock %+v", c)
		}
	}
}

// Verifies: [faults-in-phase] (host.pause)
// Fails if: host.pause never pauses a machine, or one is still paused in
// the recovery phase.
func TestPausesExplore(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 30, Faults: fault.Enable("host.pause"), FaultPhase: 5 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		for _, n := range []string{"a", "b"} {
			h.Host(n, func(w *dst.World) {
				for {
					w.Sleep(10 * time.Millisecond)
				}
			})
		}
		h.Always("nothing paused during recovery", func() error {
			if h.Phase() < dsttest.Recovery {
				return nil
			}
			for _, m := range h.Hosts() {
				if m.Paused() {
					return fmt.Errorf("%s is paused in phase %v", m.Name(), h.Phase())
				}
			}
			return nil
		})
		h.Sometimes("fault: host.pause")
	})
	if !rep.OK() {
		t.Fatalf("%+v %v %v", rep.Failed, rep.Nondeterministic, rep.NeverHappened)
	}
}

// pointHarness calls svc.op, other.op and the Buggify point svc.knob every
// millisecond from a machine, recording the phase of each injection (in
// seen, shared across seeds: sweep with Parallel 1).
func pointHarness(h *dsttest.Harness) {
	{
		note := func(what string) { h.Note("point", fmt.Sprintf("%s|%d", what, h.Phase())) }
		h.Host("m", func(w *dst.World) {
			for {
				for _, p := range []string{"svc.op", "other.op"} {
					if f := dst.Inject(w, p); f != dst.None {
						note(p + " " + f.String())
					}
				}
				if dst.Buggify(w, "svc.knob") {
					note("svc.knob")
				}
				w.Sleep(time.Millisecond)
			}
		}, dsttest.NeverCrash())
	}
}

// pointsSeen is what pointHarness's runs noted: each point's events by
// phase.
func pointsSeen(rep dsttest.Report) map[string]map[dsttest.Phase]int {
	seen := map[string]map[dsttest.Phase]int{}
	for _, n := range dsttest.NotesOf[string](rep, "point") {
		what, ph, _ := strings.Cut(n, "|")
		k, _ := strconv.Atoi(ph)
		if seen[what] == nil {
			seen[what] = map[dsttest.Phase]int{}
		}
		seen[what][dsttest.Phase(k)]++
	}
	return seen
}

// Verifies: [points-only-in-fault-phase]
// Fails if: a fault point fails or a Buggify point fires outside the fault
// phase, or with fault.Points and service.outage off; or (negative) they
// never do in the fault phase.
func TestPointsOnlyInFaultPhase(t *testing.T) {
	points := map[string]dsttest.Point{"svc.": {Fail: 0.3, FailAfter: 0.3}, "svc.knob": {Fire: 0.5}}
	for _, on := range []bool{true, false} {
		if !on {
			points = nil // with no points on, they would fail the seed
		}
		// In-process: a phase statistic over the seeds, as toFirstFailure's
		// sweeps are. [exec-same] covers the workers.
		rep := dsttest.Sweep(t, dsttest.InProcessForTest(dsttest.Options{Seeds: 5, Parallel: 1, Faults: map[bool]fault.Mix{true: fault.Enable(fault.Points, "service.outage")}[on], Points: points,
			FaultPhase: time.Second, RecoveryPhase: time.Second}), pointHarness)
		seen := pointsSeen(rep)
		if !rep.OK() {
			t.Fatalf("%+v", rep.Failed)
		}
		for what, phases := range seen {
			for ph, n := range phases {
				if !on || ph != dsttest.Faulty {
					t.Errorf("points on=%v: %s happened %d times in phase %v", on, what, n, ph)
				}
			}
		}
		if on && (seen["svc.op Fail"][dsttest.Faulty] == 0 || seen["svc.op FailAfter"][dsttest.Faulty] == 0 || seen["svc.knob"][dsttest.Faulty] == 0) {
			t.Errorf("points on: the fault phase saw %v", seen)
		}
	}
}

// Verifies: [outages-explore]
// Fails if: with service.outage no seed has an outage, or an outage
// fails a point of a service that isn't down (checked through a quiet
// configuration: then only outages fail calls, a whole service at once).
func TestOutagesExplore(t *testing.T) {
	// In-process: an outage statistic over the seeds, as toFirstFailure's
	// sweeps are. [exec-same] covers the workers.
	rep := dsttest.Sweep(t, dsttest.InProcessForTest(dsttest.Options{Seeds: shortOr(12, 20), Parallel: 1, Faults: fault.Enable("service.outage"), FaultPhase: 5 * time.Second, RecoveryPhase: time.Second}),
		func(h *dsttest.Harness) {
			pointHarness(h)
			h.Host("pair", func(w *dst.World) {
				for { // two points of one service: down together or not at all
					a, b := dst.Inject(w, "pair.a"), dst.Inject(w, "pair.b")
					if a != b {
						h.Failf("pair.a %v but pair.b %v at the same moment", a, b)
					}
					w.Sleep(time.Millisecond)
				}
			}, dsttest.NeverCrash())
			h.Sometimes("fault: service.outage")
		})
	if !rep.OK() {
		t.Fatalf("%+v %v", rep.Failed, rep.NeverHappened)
	}
	seen := pointsSeen(rep)
	if seen["svc.op Fail"][dsttest.Faulty] == 0 || seen["other.op Fail"][dsttest.Faulty] == 0 {
		t.Errorf("outages over 20 seeds: %v", seen)
	}
	if seen["svc.op FailAfter"] != nil || seen["svc.knob"] != nil {
		t.Errorf("with only outages on, saw %v", seen)
	}
}

// Verifies: [real-never-injects]
// Fails if: the real World injects a fault or fires a Buggify point, or
// Do or Call doesn't run the operation there; or (negative) a simulated World set
// to always fail doesn't.
func TestRealNeverInjects(t *testing.T) {
	w := realworld.New(realworld.Options{})
	ran := 0
	for range 1000 {
		if dst.Inject(w, "svc.op") != dst.None || dst.Buggify(w, "svc.knob") {
			t.Fatal("the real World injected a fault")
		}
		if err := dst.Do(w, "svc.op", func() error { ran++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if ran != 1000 {
		t.Fatalf("Do ran its operation %d of 1000 times", ran)
	}
	if v, err := dst.Call(w, context.Background(), "svc.op", dst.Errors{}, func(context.Context) (int, error) { return 7, nil }); v != 7 || err != nil {
		t.Fatalf("Call in the real World: %d, %v", v, err)
	}
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 1, Faults: fault.Enable(fault.Points), Points: map[string]dsttest.Point{"svc.": {FailAfter: 1}},
		FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond}, func(h *dsttest.Harness) {
		h.Host("m", func(w *dst.World) {
			for {
				if errors.Is(dst.Do(w, "svc.op", func() error { h.Note("ran", 1); return nil }), dst.ErrInjected) {
					h.Note("failed", 1)
				}
				w.Sleep(time.Millisecond)
			}
		})
	})
	fails, afterRan := dsttest.SumNotes[int](rep, "failed"), dsttest.SumNotes[int](rep, "ran")
	if fails == 0 || afterRan < fails {
		t.Errorf("simulated, always FailAfter: %d injected, op ran %d times", fails, afterRan)
	}
}

// Verifies: [faults-independent]
// Fails if: turning on pauses, service outages, fault points, losses (none
// allowed) or gray failure changes when a seed's power losses and cuts
// happen, or what they hit; turning on mass restarts (which take hosts
// down, so a power loss may find another one up) changes when they
// happen; or (negative) a different seed's schedule is the same, or
// (against vacuity) fewer than 3 of 10 seeds have power losses to compare;
// or two faults with the same schedule wait in step, each wait of one a
// fixed proportion of the other's (every fault given a stream of the
// same values, where each has one of its own).
func TestFaultsIndependent(t *testing.T) {
	// run is a seed's power-loss and cut actions (what), and the times of
	// their turns (when), from the event log.
	run := func(seed uint64, f fault.Mix) (what, when string) {
		var a, b strings.Builder
		dsttest.RunSeed(seed, dsttest.Options{Faults: f, FaultPhase: 5 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
			for _, n := range []string{"a", "b", "c"} {
				h.Host(n, func(w *dst.World) {
					for {
						dst.Inject(w, n+".op")
						w.Sleep(time.Millisecond)
					}
				})
			}
			// Losses scheduled, none allowed.
			h.OnLoss(func(*dsttest.Host) bool { return false }, func(*dsttest.Host) {})
		}, func(format string, args ...any) {
			line := fmt.Sprintf(format, args...)
			if strings.Contains(line, "inject: power o") || strings.Contains(line, "network: block") || strings.Contains(line, "network: unblock") {
				a.WriteString(line + "\n")
			}
			// "T inject: fault event N at E: NAME": the numbering counts
			// every fault's turns, so it moves with the faults on; the
			// time and the name don't.
			if _, ev, ok := strings.Cut(line, "inject: fault event "); ok {
				_, rest, _ := strings.Cut(ev, " at ")
				if strings.HasSuffix(rest, ": host.power-loss") || strings.HasSuffix(rest, ": link.cut") {
					b.WriteString(rest + "\n")
				}
			}
		})
		return a.String(), b.String()
	}
	base := alwaysOn("host.power-loss", "link.cut")
	more := base.Enable("host.pause", "service.outage", fault.Points, "host.lose").Enable(faults.Gray()...)
	mass := base.Enable("host.mass-restart")
	compared := 0
	seeds := uint64(10)
	if testing.Short() {
		seeds = 4
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		a, at := run(seed, base)
		if !strings.Contains(a, "inject: power off") {
			continue
		}
		if b, _ := run(seed, more); a != b {
			t.Fatalf("seed %d: power losses and cuts moved or changed targets when other faults were turned on:\n%s---\n%s", seed, a, b)
		}
		if _, bt := run(seed, mass); at != bt {
			t.Fatalf("seed %d: power losses' and cuts' turns moved when mass restarts were turned on:\n%s---\n%s", seed, at, bt)
		}
		if other, _ := run(seed+100, base); a == other {
			t.Fatalf("seeds %d and %d have the same schedule: the comparison can't tell schedules apart", seed, seed+100)
		}
		compared++
	}
	if compared < 3 {
		t.Fatalf("only %d of %d seeds had power losses to compare", compared, seeds)
	}
	// A stream of its own, not one like every other's: two faults with
	// the same schedule don't wait in step.
	twin := func(name string) *fault.ScheduledFault {
		return fault.Scheduled(name, fault.Every(100*time.Millisecond, 300*time.Millisecond), fault.AnyHost(),
			func(fault.Host, *fault.Injection) fault.Undo { return fault.Undo{} }, fault.OffShare(0)) // it does nothing: no limit refuses a turn
	}
	for seed := uint64(1); seed <= 5; seed++ {
		r := dsttest.RunSeed(seed, dsttest.Options{Faults: fault.Mix{}.With(twin("test.twin-a"), twin("test.twin-b")), FaultPhase: 5 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1}, func(h *dsttest.Harness) {
			for _, n := range []string{"a", "b", "c"} {
				h.Host(n, func(w *dst.World) { w.Sleep(time.Hour) })
			}
		}, nil)
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		times := map[string][]time.Duration{}
		for _, e := range r.FaultLog {
			times[e.Class] = append(times[e.Class], e.At)
		}
		a, b := times["test.twin-a"], times["test.twin-b"]
		if len(a) < 5 || len(b) < 5 {
			t.Fatalf("seed %d: the twin faults took %d and %d turns, want 5 or more each", seed, len(a), len(b))
		}
		// Each fault's own pace (drawn per seed) scales its waits, so the
		// same stream shows as waits in one fixed proportion.
		n := min(len(a), len(b))
		first, same := float64(a[0])/float64(b[0]), true
		for i := 1; i < n; i++ {
			ratio := float64(a[i]-a[i-1]) / float64(b[i]-b[i-1])
			same = same && math.Abs(ratio-first) < 1e-6*first
		}
		if same {
			t.Fatalf("seed %d: two faults with the same schedule wait in step, each of a's waits %.4f of b's (a %v, b %v): they draw one stream's values, not each from its own", seed, first, a[:5], b[:5])
		}
	}
}

// Verifies: [call-fail-never-runs], [call-fail-after-runs], [call-latency-honours-ctx]
// Fails if: Call runs op on Fail, doesn't run it exactly once on FailAfter,
// returns the wrong error or value, waits out injected latency after the
// context is done, or skips op when a context cuts a request short that
// wasn't refused.
func TestCall(t *testing.T) {
	errRefused, errLost := errors.New("refused"), errors.New("lost reply")
	errs := dst.Errors{Before: func() error { return errRefused }, After: func() error { return errLost }}
	rep := dsttest.Sweep(t, dsttest.Options{ExactTime: true, Seeds: 3, Parallel: 1, Faults: fault.Enable(fault.Points),
		Points: map[string]dsttest.Point{
			"svc.fail":  {Fail: 1},
			"svc.after": {FailAfter: 1},
			"svc.slow":  {Slow: 1, Latency: 20 * time.Millisecond},
		},
		FaultPhase: 5 * time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *dsttest.Harness) {
		h.Host("m", func(w *dst.World) {
			w.Sleep(time.Millisecond) // into the fault phase
			bg := context.Background()
			for range 50 {
				ran := 0
				op := func(context.Context) (int, error) { ran++; return 42, nil }
				if v, err := dst.Call(w, bg, "svc.fail", errs, op); v != 0 || err != errRefused || ran != 0 {
					h.Failf("Fail: got %d, %v; op ran %d times, want 0", v, err, ran)
				}
				if v, err := dst.Call(w, bg, "svc.after", errs, op); v != 0 || err != errLost || ran != 1 {
					h.Failf("FailAfter: got %d, %v; op ran %d times, want 1", v, err, ran)
				}
				if _, err := dst.Call(w, bg, "svc.after", dst.Errors{}, op); !errors.Is(err, dst.ErrInjected) {
					h.Failf("FailAfter with no Errors: %v, want ErrInjected", err)
				}
				ran = 0
				done, stop := dst.WithCancel(w, bg)
				stop()
				if _, err := dst.Call(w, done, "svc.after", errs, op); !errors.Is(err, context.Canceled) || ran != 0 {
					h.Failf("Call with a done context: %v; op ran %d times, want 0 (never sent)", err, ran)
				}
				ctx, cancel := dst.WithTimeout(w, bg, 10*time.Millisecond)
				start := w.Now()
				v, err := dst.Call(w, ctx, "svc.slow", errs, op)
				took := w.Since(start)
				cancel()
				switch {
				case err == nil:
					h.Note("uncut", 1)
					if v != 42 || ran != 1 || took >= 10*time.Millisecond {
						h.Failf("slow call within the deadline: %d, op ran %d, took %v", v, ran, took)
					}
				case errors.Is(err, context.DeadlineExceeded):
					h.Note("cut", 1)
					if took > 10*time.Millisecond+time.Microsecond || ran != 1 {
						h.Failf("slow call cut by the deadline took %v (want 10ms); op ran %d times, want 1", took, ran)
					}
				default:
					h.Failf("slow call: %v", err)
				}
			}
		})
	})
	if !rep.OK() {
		t.Fatalf("%v", rep.Failed[0].Err)
	}
	if cut, uncut := dsttest.SumNotes[int](rep, "cut"), dsttest.SumNotes[int](rep, "uncut"); cut == 0 || uncut == 0 {
		t.Errorf("%d slow calls were cut by their deadline and %d not; want some of each", cut, uncut)
	}
}

// Verifies: [raw-is-the-channel]
// Fails if: Raw in the real World isn't the channel values flow through,
// or Raw of a simulated channel doesn't panic.
func TestChanRaw(t *testing.T) {
	w := realworld.New(realworld.Options{})
	c := dst.MakeChan[int](w, 1)
	c.Send(7)
	if v := <-c.Raw(); v != 7 {
		t.Fatalf("received %d through Raw, want 7", v)
	}
	if dst.RecvOnly(c.Raw()).Raw() != c.Raw() {
		t.Fatal("RecvOnly(c.Raw()).Raw() isn't the same channel")
	}
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 1, FaultPhase: time.Millisecond, RecoveryPhase: time.Millisecond}, func(h *dsttest.Harness) {
		func() {
			defer func() { h.Note("panicked", recover() != nil) }()
			dst.MakeChan[int](h.World(), 1).Raw()
		}()
	})
	if p := dsttest.NotesOf[bool](rep, "panicked"); len(p) != 1 || !p[0] {
		t.Fatal("Raw on a simulated channel didn't panic")
	}
}

// Rand.Stream: a named stream is independent of the others (drawing from
// it never changes what another draws), continues across calls, and
// differs by name; the negative case (drawing from the main stream
// itself) shows the check can fail.
func TestRandStream(t *testing.T) {
	// draws runs one seed: extra draws from the stream named extraFrom
	// ("" is the main stream) between the main stream's values.
	draws := func(extraFrom string) (main [3]uint64, other uint64) {
		dsttest.RunSeed(7, dsttest.Options{FaultPhase: time.Millisecond, RecoveryPhase: time.Millisecond}, func(h *dsttest.Harness) {
			h.Host("m", func(w *dst.World) {
				r := w.Rand()
				for i := range main {
					main[i] = r.Uint64()
					extra := r
					if extraFrom != "" {
						extra = r.Stream(extraFrom)
					}
					for range 50 {
						extra.Uint64()
					}
				}
				other = r.Stream("other").Uint64()
			})
		}, nil)
		return
	}
	base, baseOther := draws("crypto")
	if again, _ := draws("library"); again != base {
		t.Errorf("draws from one stream changed the main stream: %v vs %v", again, base)
	}
	if shifted, _ := draws(""); shifted == base {
		t.Errorf("drawing from the main stream itself didn't shift it: the check can't fail")
	}
	if _, o := draws("library"); o != baseOther {
		t.Errorf("stream %q changed with another stream's use: %d vs %d", "other", o, baseOther)
	}

	dsttest.RunSeed(7, dsttest.Options{FaultPhase: time.Millisecond, RecoveryPhase: time.Millisecond}, func(h *dsttest.Harness) {
		h.Host("m", func(w *dst.World) {
			a1 := w.Rand().Stream("a").Uint64()
			a2 := w.Rand().Stream("a").Uint64()
			b := w.Rand().Stream("b").Uint64()
			if a1 == a2 {
				t.Errorf("the same name restarted its stream: %d twice", a1)
			}
			if a1 == b {
				t.Errorf("streams a and b drew the same first value %d", a1)
			}
			nested := w.Rand().Stream("a").Stream("x").Uint64()
			if nested == a1 || nested == b {
				t.Errorf("a nested stream repeated another's value")
			}
		})
	}, nil)

	// The real World's streams draw from the system's randomness: usable,
	// in range, and not a fixed sequence (16 draws of 64 bits from two
	// streams differing is certain; all equal would be a constant source).
	rw := realworld.New(realworld.Options{}).Rand()
	x, y := rw.Stream("x"), rw.Stream("x")
	same := true
	for range 16 {
		if n := x.IntN(10); n < 0 || n >= 10 {
			t.Errorf("the real World's stream drew IntN(10) = %d", n)
		}
		same = same && x.Uint64() == y.Uint64()
	}
	if same {
		t.Error("two streams of the real World drew the same 16 values: not the system's randomness")
	}
}

// Start times are drawn per seed: they differ, and some runs straddle a
// midnight, a month boundary and a new year; Options.Start pins them.
// Fails if every seed starts at the same instant or no run crosses a
// boundary.
func TestStartTimes(t *testing.T) {
	const run = 2 * time.Second
	starts := map[time.Time]bool{}
	var day, month, year int
	for seed := uint64(1); seed <= 300; seed++ {
		var start time.Time
		dsttest.RunSeed(seed, dsttest.Options{FaultPhase: run / 2, RecoveryPhase: run / 2}, func(h *dsttest.Harness) {
			h.Host("m", func(w *dst.World) { start = w.Now() })
		}, nil)
		starts[start.Truncate(time.Millisecond)] = true
		end := start.Add(run).UTC()
		s := start.UTC()
		switch {
		case s.Year() != end.Year():
			year++
		case s.Month() != end.Month():
			month++
		case s.Day() != end.Day():
			day++
		}
	}
	if len(starts) < 250 {
		t.Errorf("only %d distinct start times in 300 seeds", len(starts))
	}
	if day == 0 || month == 0 || year == 0 {
		t.Errorf("runs crossing a midnight %d, a month %d, a year %d: want each", day, month, year)
	}
	pin := time.Date(2031, 6, 1, 12, 0, 0, 0, time.UTC)
	dsttest.RunSeed(5, dsttest.Options{FaultPhase: run / 2, RecoveryPhase: run / 2, Start: pin}, func(h *dsttest.Harness) {
		h.Host("m", func(w *dst.World) {
			if got := w.Now(); got.Sub(pin).Abs() > time.Second {
				t.Errorf("Options.Start %v: the run started at %v", pin, got)
			}
		})
	}, nil)
}

// With crashes on and fault points off, the swarm slows fault points in
// some seeds (so crashes land between a request's steps) and never fails
// them; with crashes off too, points are quiet. Fails if crash latency
// never happens, or if it ever injects a failure.
func TestCrashLatency(t *testing.T) {
	sweep := func(crash bool) (slow, fail int) {
		rep := dsttest.Sweep(t, dsttest.Options{Seeds: 60, Faults: map[bool]fault.Mix{true: fault.Enable("host.power-loss", "points.latency")}[crash], FaultPhase: time.Second, RecoveryPhase: time.Second},
			func(h *dsttest.Harness) {
				h.Host("svc", func(w *dst.World) {
					for {
						for _, p := range []string{"store.get", "store.put", "kms.wrap"} {
							dst.Do(w, p, func() error { return nil })
						}
						w.Sleep(time.Millisecond)
					}
				})
			})
		for k, n := range rep.Coverage {
			switch {
			case strings.HasSuffix(k, ": slow"):
				slow += n
			case strings.HasSuffix(k, ": fail"), strings.HasSuffix(k, ": fail-after"), strings.HasSuffix(k, ": outage"):
				fail += n
			}
		}
		return
	}
	if slow, fail := sweep(true); slow == 0 || fail != 0 {
		t.Errorf("crashes on, points off: %d slowed calls (want some), %d failures (want none)", slow, fail)
	}
	if slow, fail := sweep(false); slow != 0 || fail != 0 {
		t.Errorf("crashes and points off: %d slowed, %d failed (want none)", slow, fail)
	}
}

// namedRecorder is a recorder that keeps the real test's name, so the
// cross-process check reruns this very test.
type namedRecorder struct{ recorder }

func (r *namedRecorder) Name() string { return r.TB.Name() }

// Run reruns a seed in a new process of the test binary: a run that
// depends on something made per process (here the process ID) is
// reported, and a deterministic one is not. Fails if either goes wrong.
func TestRunCrossProcessReplay(t *testing.T) {
	opts := dsttest.Options{Seeds: 3, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond}
	setup := func(perProcess bool) func(h *dsttest.Harness) {
		return func(h *dsttest.Harness) {
			h.Go(func(w *dst.World) {
				d := time.Duration(1+w.Rand().IntN(5)) * time.Millisecond
				if perProcess {
					d = time.Duration(os.Getpid()%100_000) * time.Microsecond // differs in every process, under 100ms whatever the PID
				}
				w.Sleep(d)
			})
		}
	}
	t.Run("deterministic", func(t *testing.T) {
		rec := &namedRecorder{recorder{TB: t}}
		dsttest.Run(rec, opts, setup(false))
		if len(rec.errs) > 0 {
			t.Fatalf("a deterministic run was reported: %v", rec.errs)
		}
	})
	t.Run("per-process", func(t *testing.T) {
		rec := &namedRecorder{recorder{TB: t}}
		dsttest.Run(rec, opts, setup(true))
		if len(rec.errs) != 3 {
			t.Fatalf("a run using the process ID wasn't reported for each of its 3 seeds: %v", rec.errs)
		}
		for _, e := range rec.errs {
			if !strings.Contains(e, "is nondeterministic") || !strings.Contains(e, "made per process") {
				t.Fatalf("a run using the process ID wasn't reported as nondeterministic, per process: %v", e)
			}
		}
	})
}

// Feature: on in about half the seeds, the same for a seed every time it
// is asked and every time the seed runs, independent between names,
// pinned by Options.Features, and listed in a failing seed's report.
// Fails if a feature is constant, flips within a run, two features always
// agree, or a pin is ignored.
func TestFeature(t *testing.T) {
	// The sweep first (the seeds below run in this process: RunSeed).
	rec := &recorder{TB: t}
	// In-process: the recorder names another test (TestStore/sub), which no worker can run.
	dsttest.Run(rec, dsttest.InProcessForTest(dsttest.Options{Seeds: 5, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, Features: map[string]bool{"z": false}}),
		func(h *dsttest.Harness) {
			h.Feature("z")
			h.Go(func(w *dst.World) { h.Fail(errors.New("boom")) })
		})
	if len(rec.errs) == 0 || !strings.Contains(rec.errs[0], "\nfeatures: z off\n") {
		t.Fatalf("the report lacks the features: %v", rec.errs)
	}

	opts := dsttest.Options{FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	on, agree := 0, 0
	for seed := uint64(1); seed <= 400; seed++ {
		var a, b bool
		r := dsttest.RunSeed(seed, opts, func(h *dsttest.Harness) {
			a, b = h.Feature("a"), h.Feature("b")
			if h.Feature("a") != a {
				t.Fatalf("seed %d: feature a changed within the run", seed)
			}
		}, nil)
		again := dsttest.RunSeed(seed, opts, func(h *dsttest.Harness) {
			h.Feature("b") // asked in another order
			if h.Feature("a") != a {
				t.Fatalf("seed %d: feature a differs between runs of the seed", seed)
			}
		}, nil)
		if r.Features["a"] != a || again.Features["a"] != a {
			t.Fatalf("seed %d: Result.Features %v, want a %v", seed, r.Features, a)
		}
		if a {
			on++
		}
		if a == b {
			agree++
		}
	}
	if on < 160 || on > 240 {
		t.Errorf("feature a on in %d of 400 seeds, want about half", on)
	}
	if agree < 160 || agree > 240 {
		t.Errorf("features a and b agree in %d of 400 seeds, want about half (independent)", agree)
	}

	all := opts
	all.Features = map[string]bool{"*": false, "b": true}
	for seed := uint64(1); seed <= 50; seed++ {
		dsttest.RunSeed(seed, all, func(h *dsttest.Harness) {
			if h.Feature("a") || h.Feature("c") || !h.Feature("b") {
				t.Fatalf("seed %d: \"*\" didn't pin the features not named, or overrode a named one", seed)
			}
		}, nil)
	}
	opts.Features = map[string]bool{"a": true}
	for seed := uint64(1); seed <= 50; seed++ {
		dsttest.RunSeed(seed, opts, func(h *dsttest.Harness) {
			if !h.Feature("a") {
				t.Fatalf("seed %d: the pinned feature is off", seed)
			}
		}, nil)
	}

}

// Verifies: [losses-are-final]
// Fails if: a lost machine boots again (also when it was lost while down,
// with its restart already scheduled), the runner loses a machine the
// test refused or loses none, a loss isn't reported exactly once, or
// Faults.Loss without OnLoss doesn't fail the seed.
func TestLosses(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 60, Faults: fault.Enable("host.power-loss", "host.lose", "points.latency"), FaultPhase: 10 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		bootAt := map[string][]time.Time{}
		lostAt := map[string]time.Time{}
		reported := map[string]int{}
		var ms []*dsttest.Host
		for _, n := range []string{"keep", "a", "b", "c"} {
			ms = append(ms, h.Host(n, func(w *dst.World) {
				bootAt[n] = append(bootAt[n], h.World().Now())
				for {
					w.Sleep(10 * time.Millisecond)
				}
			}))
		}
		wasDown := map[string]bool{} // as each candidate was when the runner asked
		h.OnLoss(func(m *dsttest.Host) bool {
			wasDown[m.Name()] = m.Dead()
			return m.Name() != "keep" && len(lostAt) < 2
		}, func(m *dsttest.Host) {
			if wasDown[m.Name()] {
				h.Note("lost while down", 1)
			}
			if !m.Lost() || !m.Dead() {
				h.Fail(fmt.Errorf("%s reported lost but Lost %v, Dead %v", m.Name(), m.Lost(), m.Dead()))
			}
			if _, again := lostAt[m.Name()]; again {
				h.Fail(fmt.Errorf("%s lost twice", m.Name()))
			}
			reported[m.Name()]++
			lostAt[m.Name()] = h.World().Now()
		})
		h.Final("losses", func(*dst.World) error {
			for _, m := range ms {
				at, ok := lostAt[m.Name()]
				if m.Lost() != ok || (ok && reported[m.Name()] != 1) {
					return fmt.Errorf("%s: Lost %v, reported %d times", m.Name(), m.Lost(), reported[m.Name()])
				}
				if !ok {
					continue
				}
				if m.Name() == "keep" {
					return fmt.Errorf("lost a machine the test refused")
				}
				boots := bootAt[m.Name()]
				if last := boots[len(boots)-1]; last.After(at) {
					return fmt.Errorf("%s booted at %v after it was lost at %v", m.Name(), last, at)
				}
				if !m.Dead() {
					return fmt.Errorf("%s is lost but running", m.Name())
				}
			}
			h.Note("lost", len(lostAt))
			return nil
		})
	})
	if !rep.OK() {
		t.Fatalf("%v", rep.Failed[0].Err)
	}
	lost, lostDown := dsttest.SumNotes[int](rep, "lost"), dsttest.SumNotes[int](rep, "lost while down")
	if lost == 0 || lostDown == 0 {
		t.Fatalf("losses %d (of which while down %d) in %d seeds: want both", lost, lostDown, rep.Runs)
	}
	t.Logf("%d losses in %d seeds", lost, rep.Runs)
	// Negative: Loss without OnLoss.
	r := dsttest.RunSeed(3, dsttest.Options{Faults: fault.Enable("host.lose"), FaultPhase: 10 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		h.Host("m", func(w *dst.World) { w.Sleep(time.Hour) })
	}, nil)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "OnLoss") {
		t.Fatalf("Faults.Loss without OnLoss: %v", r.Err)
	}
}

// Verifies: [boots-are-no-ones-work]
// Fails if: a machine crashed and restarted by a workload goroutine is
// reported as that goroutine's unfinished work; or (against vacuity) the
// crash and the restart didn't happen: the server isn't down after
// Crash, or doesn't boot a second time and keep running to the end; or
// (negative) a goroutine the workload itself starts, running for good,
// isn't reported as its work.
func TestRestartFromWorkload(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 5, FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		boots, ticks := 0, 0
		m := h.Host("server", func(w *dst.World) {
			boots++
			for {
				ticks++
				w.Sleep(10 * time.Millisecond)
			}
		})
		h.Go(func(w *dst.World) {
			w.Sleep(100 * time.Millisecond)
			m.PowerOff()
			if !m.Dead() {
				h.Failf("the server is up after Crash")
			}
			m.PowerOn()
		})
		h.Final("the server booted twice and runs", func(w *dst.World) error {
			at := ticks
			w.Sleep(50 * time.Millisecond)
			if boots != 2 || ticks == at {
				return fmt.Errorf("%d boots (want 2), %d ticks in the last 50ms (want some)", boots, ticks-at)
			}
			return nil
		})
	})
	if !rep.OK() {
		t.Fatalf("%v", rep.Failed[0].Err)
	}
	// Negative: what the workload starts itself is its work.
	r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		h.Host("server", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Go(func(w *dst.World) {
			w.Go(func() {
				for {
					w.Sleep(10 * time.Millisecond)
				}
			})
		})
	}, nil)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "(started by workload1)") {
		t.Fatalf("a goroutine the workload started, running for good: %v, want it reported as workload1's", r.Err)
	}
}

// Verifies: [gray-explores]
// Fails if: across seeds some gray failure never occurs (a slow link, a
// lost segment, a reset at heal, a slow machine's stall, a slow disk), or a
// stall, loss or reset happens after the fault phase.
func TestGrayExplores(t *testing.T) {
	// In-process: a coverage statistic over the seeds, as toFirstFailure's
	// sweeps are. [exec-same] covers the workers.
	rep := dsttest.Sweep(t, dsttest.InProcessForTest(dsttest.Options{Seeds: shortOr(20, 60), Faults: fault.Enable("link.cut").Enable(faults.Gray()...), FaultPhase: 5 * time.Second, RecoveryPhase: 2 * time.Second}), func(h *dsttest.Harness) {
		names := []string{"a", "b", "c", "d"}
		for _, n := range names {
			h.Host(n, func(w *dst.World) {
				ln, err := w.Net().Listen("tcp", n+":1")
				if err != nil {
					h.Fail(err)
					return
				}
				w.Go(func() {
					for {
						c, err := ln.Accept()
						if err != nil {
							return
						}
						w.Go(func() { io.Copy(c, c) })
					}
				})
				f, _ := w.FS().OpenFile("f", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
				for {
					// Echo through each peer, keeping one connection while it works.
					for _, peer := range names {
						if peer == n {
							continue
						}
						if c, err := w.Net().Dial("tcp", peer+":1"); err == nil {
							c.SetDeadline(w.Now().Add(time.Second))
							c.Write([]byte("ping"))
							io.ReadFull(c, make([]byte, 4))
							c.Close()
						}
					}
					f.Write([]byte("x"))
					f.Sync()
					w.Sleep(5 * time.Millisecond)
				}
			})
		}
		// After the fault phase no gray event may happen: count the markers
		// at the start of recovery and at the end.
		// A stall really pauses its machine (Pause faults are off here).
		h.Always("observe stalls", func() error {
			for _, m := range h.Hosts() {
				if m.Paused() {
					h.Note("paused seen", 1)
					break
				}
			}
			return nil
		})
		events := []string{"link lost a segment", "connection reset at heal", "fault: host.slow"}
		atRecovery := map[string]int{}
		h.Go(func(w *dst.World) {
			for h.Phase() != dsttest.Faulty {
				w.Sleep(time.Millisecond)
			}
			for h.Phase() == dsttest.Faulty {
				w.Sleep(time.Millisecond)
			}
			for _, e := range events {
				atRecovery[e] = h.Count(e)
			}
		})
		h.Final("no gray event after the fault phase", func(*dst.World) error {
			for _, e := range events {
				if h.Count(e) != atRecovery[e] {
					return fmt.Errorf("%q happened %d times after the fault phase", e, h.Count(e)-atRecovery[e])
				}
			}
			return nil
		})
	})
	if !rep.OK() {
		t.Fatalf("%v", rep.Failed[0].Err)
	}
	if dsttest.SumNotes[int](rep, "paused seen") == 0 {
		t.Errorf("slow machines stalled, but no machine was ever seen paused")
	}
	for _, e := range []string{"a link is slow", "link lost a segment", "connection reset at heal", "fault: host.slow", "a host has a slow disk"} {
		if rep.Coverage[e] == 0 {
			t.Errorf("%q never happened in %d seeds", e, rep.Runs)
		}
	}
}

// Verifies: [gray-udp]
// Fails if: across Gray seeds no lossy link loses a datagram or no link
// blocks UDP, a loss or block happens after the fault phase, TCP across a
// link that blocks UDP stops working, or (the negative) one happens
// without Gray.
func TestGrayUDP(t *testing.T) {
	events := []string{"link lost a datagram", "link blocked a datagram"}
	sweep := func(f fault.Mix) (dsttest.Report, int) {
		// In-process: a coverage statistic over the seeds, as
		// toFirstFailure's sweeps are. [exec-same] covers the workers.
		rep := dsttest.Sweep(t, dsttest.InProcessForTest(dsttest.Options{Seeds: shortOr(20, 60), Faults: f, FaultPhase: 3 * time.Second, RecoveryPhase: time.Second}), func(h *dsttest.Harness) {
			names := []string{"a", "b", "c", "d"}
			for _, n := range names {
				h.Host(n, func(w *dst.World) {
					pc, err := w.Net().ListenPacket("udp", n+":1")
					if err != nil {
						h.Fail(err)
						return
					}
					ln, _ := w.Net().Listen("tcp", n+":2")
					w.Go(func() {
						for {
							c, err := ln.Accept()
							if err != nil {
								return
							}
							w.Go(func() { io.Copy(c, c) })
						}
					})
					w.Go(func() {
						buf := make([]byte, 16)
						for {
							if _, _, err := pc.ReadFrom(buf); err != nil {
								return
							}
						}
					})
					for i := 0; ; i++ {
						for _, peer := range names {
							if peer == n {
								continue
							}
							pc.WriteTo([]byte("ping"), udpName(peer+":1"))
							if i%20 == 0 && h.Link(n, peer).UDPBlocked {
								// TCP still flows where UDP is blocked.
								if c, err := w.Net().Dial("tcp", peer+":2"); err == nil {
									c.SetDeadline(w.Now().Add(2 * time.Second))
									c.Write([]byte("tcp?"))
									if _, err := io.ReadFull(c, make([]byte, 4)); err != nil && h.Phase() == dsttest.Faulty {
										h.Note("tcp failed", 1)
									}
									c.Close()
								}
							}
						}
						w.Sleep(5 * time.Millisecond)
					}
				})
			}
			atRecovery := map[string]int{}
			h.Go(func(w *dst.World) {
				for h.Phase() != dsttest.Faulty {
					w.Sleep(time.Millisecond)
				}
				for h.Phase() == dsttest.Faulty {
					w.Sleep(time.Millisecond)
				}
				for _, e := range events {
					atRecovery[e] = h.Count(e)
				}
			})
			h.Final("no UDP loss or block after the fault phase", func(*dst.World) error {
				for _, e := range events {
					if h.Count(e) != atRecovery[e] {
						return fmt.Errorf("%q happened %d times after the fault phase", e, h.Count(e)-atRecovery[e])
					}
				}
				return nil
			})
		})
		return rep, dsttest.SumNotes[int](rep, "tcp failed")
	}
	// Both sweeps first, then the checks (see dsttest's "Worker processes").
	rep, tcpFailed := sweep(fault.Enable(faults.Gray()...))
	network, _ := sweep(fault.Enable(faults.Network()...))
	if !rep.OK() {
		t.Fatalf("%v", rep.Failed[0].Err)
	}
	for _, e := range append(events, "a link blocks UDP") {
		if rep.Coverage[e] == 0 {
			t.Errorf("%q never happened in %d Gray seeds", e, rep.Runs)
		}
	}
	if tcpFailed > 0 {
		t.Errorf("TCP failed %d times across links that block UDP", tcpFailed)
	}
	for _, e := range events {
		if network.Coverage[e] != 0 {
			t.Errorf("%q happened %d times without Gray", e, network.Coverage[e])
		}
	}
}

// udpName is a net.Addr naming a simulated host and port.
type udpName string

func (a udpName) Network() string { return "udp" }
func (a udpName) String() string  { return string(a) }

// Verifies: [kill-keeps-writes]
// Fails if: process.kill ever powers a host off; Host.Killed, read at
// boot, doesn't say which the last crash was; no seed mixes kills and
// power losses (both faults on); or a killed machine finds less of an
// unsynced file than it wrote. The negative case: under host.power-loss
// the same file shrinks on some seed.
func TestKillKeepsWrites(t *testing.T) {
	type out struct {
		kills, crashes int
		shrank         bool
		killedBoots    int // machine a's reboots that report Killed()
		powerBoots     int // and those that don't
	}
	run := func(seed uint64, f fault.Mix) out {
		var o out
		dsttest.RunSeed(seed, dsttest.Options{Faults: f, FaultPhase: 10 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
			written := 0 // bytes the machine appended, kept across its boots
			var ma *dsttest.Host
			boots := 0
			for _, n := range []string{"a", "b", "c"} {
				mach := h.Host(n, func(w *dst.World) {
					if n == "a" {
						if boots++; boots > 1 {
							if ma.Killed() {
								o.killedBoots++
							} else {
								o.powerBoots++
							}
						}
						b, _ := dst.ReadFile(w.FS(), "log")
						if len(b) < written {
							o.shrank = true
						}
						written = len(b)
					}
					for {
						if n == "a" {
							f, err := w.FS().OpenFile("log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
							if err == nil {
								if _, err := f.Write([]byte("x")); err == nil {
									written++
								}
								f.Close() // no Sync: only a kill keeps it
							}
						}
						w.Sleep(time.Millisecond)
					}
				})
				if n == "a" {
					ma = mach
				}
			}
		}, func(format string, args ...any) {
			line := fmt.Sprintf(format, args...)
			switch {
			case strings.Contains(line, "inject: kill"):
				o.kills++
			case strings.Contains(line, "inject: power off"):
				o.crashes++
			}
		})
		return o
	}
	mixed, compared, powerShrank := 0, 0, 0
	// 10 seeds: kills and power losses mix from seed 1 and power loss
	// shrinks the file from seed 3; each hand-break of the law fails here
	// by seed 3 (-short: those 3).
	seeds := uint64(10)
	if testing.Short() {
		seeds = 3
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		crash := run(seed, alwaysOn("host.power-loss"))
		compared++
		if crash.shrank {
			powerShrank++
		}
		if crash.killedBoots > 0 {
			t.Fatalf("seed %d: Host.Killed wrong at boot: power-loss-only, %d boots said kill", seed, crash.killedBoots)
		}
		if both := run(seed, alwaysOn("host.power-loss", "process.kill")); both.kills > 0 && both.crashes > 0 {
			mixed++
		}
		kill := run(seed, alwaysOn("process.kill"))
		if kill.crashes > 0 {
			t.Fatalf("seed %d: process.kill alone powered off %d times", seed, kill.crashes)
		}
		if kill.powerBoots > 0 {
			t.Fatalf("seed %d: Host.Killed wrong at boot: kill-only, %d boots said power loss", seed, kill.powerBoots)
		}
		if kill.shrank {
			t.Fatalf("seed %d: a killed machine found less of its unsynced file than it wrote", seed)
		}
	}
	if mixed == 0 {
		t.Fatalf("no seed of %d mixed kills and power losses (against vacuity: then kills happen too)", compared)
	}
	if powerShrank == 0 {
		t.Fatalf("negative case: power-loss crashes never shrank the unsynced file in %d seeds", compared)
	}
	t.Logf("%d seeds, %d mixed, power loss shrank the file in %d", compared, mixed, powerShrank)
}

// Verifies: [goroutines-are-the-live-ones]
// Fails if: Goroutines lists a goroutine that returned, misses a parked
// one, lists a crashed incarnation's goroutines after the restart, or
// lists another machine's.
func TestMachineGoroutines(t *testing.T) {
	type snap struct {
		when string
		got  []string
	}
	var snaps []snap
	r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var db, other *dsttest.Host
		boots := 0
		db = h.Host("db", func(w *dst.World) {
			boots++
			w.GoNamed(fmt.Sprintf("parked%d", boots), func() {
				ch := dst.MakeChan[int](w, 0)
				ch.Recv() // never sent to
			})
			w.GoNamed("returns", func() {})
			w.Sleep(10 * time.Millisecond) // "returns" has returned by now
			snaps = append(snaps, snap{fmt.Sprintf("boot %d", boots), db.Goroutines()})
			for {
				w.Sleep(time.Second)
			}
		}, dsttest.NeverCrash())
		other = h.Host("other", func(w *dst.World) {
			w.GoNamed("elsewhere", func() {
				for {
					w.Sleep(time.Second)
				}
			})
			for {
				w.Sleep(time.Second)
			}
		}, dsttest.NeverCrash())
		_ = other
		h.Go(func(w *dst.World) {
			w.Sleep(100 * time.Millisecond)
			db.PowerOff()
			snaps = append(snaps, snap{"crashed", db.Goroutines()})
			db.PowerOn()
		})
	}, nil)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	main := ""
	for _, s := range snaps {
		for _, g := range s.got {
			if strings.HasSuffix(g, "main") {
				main = g
			}
		}
	}
	want := []snap{
		{"boot 1", []string{main, "parked1"}},
		{"crashed", nil},
		{"boot 2", []string{main, "parked2"}},
	}
	if main == "" || fmt.Sprint(snaps) != fmt.Sprint(want) {
		t.Fatalf("Goroutines over the run:\n got  %v\n want %v", snaps, want)
	}
}

// worldsNode is a graph for TestWorldsNot: each place a World can hide.
type worldsNode struct {
	w       *dst.World
	next    *worldsNode // a cycle back to the root
	iface   any
	arr     [2]*dst.World
	slice   []worldsHolder
	byKey   map[*dst.World]int
	byValue map[string]worldsHolder
	mine    *dst.Timer // the World's own type, with a nil World: not walked
}

type worldsHolder struct{ W *dst.World }

// Verifies: [worlds-not-finds-strays]
// Fails if: WorldsNot misses a World that isn't w behind a pointer, an
// interface, an unexported field, in an array, a slice, a map key or a
// map value; reports one that is w or one inside the World's own types;
// or doesn't end on a cycle.
func TestWorldsNot(t *testing.T) {
	r := dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Host("m", func(w *dst.World) {
			other := new(dst.World) // any other World; never used
			build := func(stray *dst.World) *worldsNode {
				n := &worldsNode{
					w:       w,
					iface:   &worldsHolder{W: stray},
					arr:     [2]*dst.World{w, stray},
					slice:   []worldsHolder{{W: w}, {W: stray}},
					byKey:   map[*dst.World]int{stray: 1},
					byValue: map[string]worldsHolder{"a": {W: stray}},
					mine:    &dst.Timer{},
				}
				n.next = n
				return n
			}
			got := dsttest.WorldsNot(build(other), w)
			want := []string{"v.iface.W", "v.arr[1]", "v.slice[1].W", "v.byKey[key *]", "v.byValue[a].W"}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				h.Failf("strays: got %v, want %v", got, want)
			}
			if got := dsttest.WorldsNot(build(w), w); len(got) != 0 {
				h.Failf("with every World w: got %v, want none", got)
			}
			// Nil Worlds are strays too (they fall back to the real one).
			if got := dsttest.WorldsNot(&worldsNode{}, w); fmt.Sprint(got) != "[v.w v.arr[0] v.arr[1]]" {
				h.Failf("nil World fields: got %v, want [v.w v.arr[0] v.arr[1]]", got)
			}
		})
	}, nil)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// poolMark is the object TestPoolsDontCrossSeeds passes through a pool
// shared by two simulations, as a package-level pool would be.
type poolMark struct{ seed int }

// Verifies: [pools-dont-cross-seeds]
// Fails if: an object Put in one simulation is returned by Get in the
// next simulation in the same process, or real code after them;
// one real code Put is returned in a simulation; or a simulated Get of an
// empty pool doesn't call New (or doesn't return nil without one).
// (Reuse within a simulation is [pools-reuse].)
func TestPoolsDontCrossSeeds(t *testing.T) {
	pool := &dst.Pool{New: func() any { return &poolMark{seed: 0} }}
	var bare dst.Pool
	gets := map[int][]int{}
	run := func(seed int) {
		r := dsttest.RunSeed(uint64(seed), dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
			h.Host("m", func(w *dst.World) {
				for i := 0; i < 20; i++ {
					gets[seed] = append(gets[seed], pool.Get().(*poolMark).seed)
					pool.Put(&poolMark{seed: seed})
				}
				if x := bare.Get(); x != nil {
					h.Failf("a Pool without New: Get = %v in a simulation, want nil", x)
				}
			}, dsttest.NeverCrash())
		}, nil)
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
	}
	// Real code's objects don't reach a simulation either (seed -1).
	for i := 0; i < 20; i++ {
		pool.Put(&poolMark{seed: -1})
	}
	run(1)
	run(2)
	// Nor does real code in the process get a simulation's.
	for i := 0; i < 100; i++ {
		if x := pool.Get().(*poolMark); x.seed > 0 {
			t.Fatalf("the real World got an object Put by seed %d's simulation", x.seed)
		}
	}
	for _, seed := range []int{1, 2} {
		for _, from := range gets[seed] {
			if from != 0 && from != seed {
				t.Fatalf("seed %d got an object Put by %d (gets %v; -1 is real code)", seed, from, gets[seed])
			}
		}
	}
}

// Verifies: [faults-in-phase] (disk.stall)
// Fails if: over 40 Gray seeds no write waits 100ms or more for a stalled
// disk, the "fault: disk.stall" marker never fires, or a stall outlasts the
// fault phase: a write finishes waiting more than 500ms after it (by the
// machine's clock, which may drift a little), or is still waiting at the
// end of the run. (Writes, not Syncs: a slow disk slows only Syncs.)
func TestGrayDiskStalls(t *testing.T) {
	const phase = 5 * time.Second
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 40, Faults: fault.Enable(faults.Gray()...), FaultPhase: phase, RecoveryPhase: 2 * time.Second}, func(h *dsttest.Harness) {
		var waiting bool
		h.Final("no write waits at the end", func(*dst.World) error {
			if waiting {
				h.Note("stuck", 1)
			}
			return nil
		})
		h.Host("a", func(w *dst.World) {
			start := w.Now()
			f, err := w.FS().OpenFile("f", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
			if err != nil {
				h.Fail(err)
				return
			}
			for {
				t0 := w.Now()
				waiting = true
				f.Write([]byte("x"))
				d := w.Now().Sub(t0)
				waiting = false
				if d >= 100*time.Millisecond {
					h.Note("stalled", 1)
				}
				if w.Now().Sub(start) > phase+500*time.Millisecond && d > 0 {
					h.Note("late", 1) // waited, and still waiting well after the fault phase
				}
				w.Sleep(5 * time.Millisecond)
			}
		})
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d failed: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	stalled, late, stuck := dsttest.SumNotes[int](rep, "stalled"), dsttest.SumNotes[int](rep, "late"), dsttest.SumNotes[int](rep, "stuck")
	if stalled == 0 || rep.Coverage["fault: disk.stall"] == 0 {
		t.Fatalf("no write waited for a stalled disk (%d), marker %d", stalled, rep.Coverage["fault: disk.stall"])
	}
	if late > 0 || stuck > 0 {
		t.Fatalf("stalls outlasted the fault phase: %d writes finished waiting after it, %d seeds still waiting at the end", late, stuck)
	}
	t.Logf("%d writes waited 100ms or more on a stalled disk; marker %d", stalled, rep.Coverage["fault: disk.stall"])
}

// Verifies: [mounts] (in the runner)
// Fails if: over 60 seeds with disk errors and gray failure, a machine
// with Mount("wal") never sees its mounted disk full while the root disk
// has room, or the root full while the mounted disk has room, or a write
// to one disk wait out a stall while the other's writes don't: the
// injector treats the machine's disks as one.
func TestMountOption(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 60, Faults: fault.Enable("disk.full", "disk.errors").Enable(faults.Gray()...), FaultPhase: 5 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) {
			fsys := w.FS()
			write := func(name string) (time.Duration, error) {
				t0 := w.Now()
				f, err := fsys.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
				if err != nil {
					return w.Now().Sub(t0), err
				}
				defer f.Close()
				_, err = f.Write([]byte("x"))
				return w.Now().Sub(t0), err
			}
			for {
				dr, errRoot := write("r")
				dw, errWAL := write("wal/w")
				switch {
				case errors.Is(errWAL, syscall.ENOSPC) && errRoot == nil:
					h.Note("seen", "mounted disk full alone")
				case errors.Is(errRoot, syscall.ENOSPC) && errWAL == nil:
					h.Note("seen", "root disk full alone")
				}
				switch {
				case dw >= 100*time.Millisecond && dr == 0:
					h.Note("seen", "mounted disk stalled alone")
				case dr >= 100*time.Millisecond && dw == 0:
					h.Note("seen", "root disk stalled alone")
				}
				w.Sleep(10 * time.Millisecond)
			}
		}, dsttest.Mount("wal"))
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	seen := map[string]int{}
	for _, k := range dsttest.NotesOf[string](rep, "seen") {
		seen[k]++
	}
	for _, k := range []string{"mounted disk full alone", "root disk full alone", "mounted disk stalled alone", "root disk stalled alone"} {
		if seen[k] == 0 {
			t.Errorf("never: %s (%v)", k, seen)
		}
	}
	t.Logf("%v", seen)
}

// TestCoverageSeeds: Report.CoverageSeeds counts the runs that reached a
// marker, not the times. Fails if a marker every seed reaches three times
// isn't 20 seeds of 20, or one only odd seeds reach five times isn't 10,
// or the sums stop being sums.
func TestCoverageSeeds(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 20, FaultPhase: time.Millisecond, RecoveryPhase: time.Millisecond}, func(h *dsttest.Harness) {
		every, odd := h.Sometimes("every seed"), h.Sometimes("odd seeds")
		for range 3 {
			every()
		}
		if h.Seed()%2 == 1 {
			for range 5 {
				odd()
			}
		}
	})
	if got := [4]int{rep.CoverageSeeds["every seed"], rep.CoverageSeeds["odd seeds"], rep.Coverage["every seed"], rep.Coverage["odd seeds"]}; got != [4]int{20, 10, 60, 50} {
		t.Fatalf("seeds every/odd %d/%d, times %d/%d; want 20/10, 60/50", got[0], got[1], got[2], got[3])
	}
}

// Verifies: [corrupt-reported]
// Fails if: over 30 seeds with disk.corrupt, OnCorrupt is never told of
// a corruption of each kind, is told of one outside the fault phase or of
// a file the machine doesn't have, or the file's content doesn't show it;
// or, without disk.corrupt, anything is corrupted.
func TestCorruptClass(t *testing.T) {
	// Four pages, each its own byte: any corruption shows.
	data := bytes.Join([][]byte{bytes.Repeat([]byte("a"), 4096), bytes.Repeat([]byte("b"), 4096), bytes.Repeat([]byte("c"), 4096), bytes.Repeat([]byte("d"), 4096)}, nil)
	sweep := func(f fault.Mix) dsttest.Report {
		return dsttest.Sweep(t, dsttest.Options{Seeds: 30, Faults: f, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
			var a *dsttest.Host
			h.OnCorrupt(func(m *dsttest.Host, c dsttest.Corruption) {
				h.Note("kind", c.Kind)
				if h.Phase() != dsttest.Faulty || m != a || c.File != "data" {
					h.Note("bad", fmt.Sprintf("%+v in phase %v", c, h.Phase()))
					return
				}
				b, err := dst.ReadFile(m.World().FS(), "data")
				if err != nil || bytes.Equal(b, data) {
					h.Note("bad", fmt.Sprintf("%+v: the file reads as written (%v)", c, err))
				}
			})
			a = h.Host("a", func(w *dst.World) {
				if _, err := w.FS().Stat("data"); err == nil {
					return
				}
				f, _ := w.FS().OpenFile("data", os.O_CREATE|os.O_WRONLY, 0o644)
				f.Write(data)
				f.Sync()
				f.Close()
				dst.SyncDir(w.FS(), ".")
			})
		})
	}
	// Both sweeps first, then the checks (see dsttest's "Worker processes").
	with, without := sweep(fault.Enable("disk.corrupt")), sweep(fault.Enable("host.power-loss", "disk.full", "disk.errors", "points.latency").Enable(faults.PowerLossEffects()...))
	kindsOf := func(rep dsttest.Report) map[string]int {
		if len(rep.Failed) > 0 {
			t.Fatalf("seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
		}
		kinds := map[string]int{}
		for _, k := range dsttest.NotesOf[string](rep, "kind") {
			kinds[k]++
		}
		return kinds
	}
	kinds, bad := kindsOf(with), dsttest.NotesOf[string](with, "bad")
	if len(bad) > 0 || kinds["bit flip"] == 0 || kinds["misdirected write"] == 0 {
		t.Fatalf("with Corrupt: kinds %v, bad %v", kinds, bad)
	}
	if kinds := kindsOf(without); len(kinds) > 0 {
		t.Fatalf("without Corrupt: %v", kinds)
	}
	t.Logf("with Corrupt: %v", kinds)
}

// Verifies: [corrupt-reported]
// Fails if: with disk.corrupt and host.power-loss over 40 seeds, no
// corruption ever strikes the disk of a machine that is down (data at
// rest is corrupted whether or not its host runs); against vacuity, none
// strikes a running one either.
func TestCorruptStrikesDownHosts(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 40, Faults: fault.Enable("disk.corrupt", "host.power-loss"), FaultPhase: 4 * time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		var a *dsttest.Host
		h.OnCorrupt(func(m *dsttest.Host, c dsttest.Corruption) {
			if m.Dead() {
				h.Note("down", 1)
			} else {
				h.Note("up", 1)
			}
		})
		a = h.Host("a", func(w *dst.World) {
			if _, err := w.FS().Stat("data"); err == nil {
				return
			}
			f, _ := w.FS().OpenFile("data", os.O_CREATE|os.O_WRONLY, 0o644)
			f.Write(bytes.Repeat([]byte("x"), 16384))
			f.Sync()
			f.Close()
			dst.SyncDir(w.FS(), ".")
		})
		_ = a
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	down, up := dsttest.SumNotes[int](rep, "down"), dsttest.SumNotes[int](rep, "up")
	if down == 0 || up == 0 {
		t.Fatalf("corruptions on a down machine %d, on a running one %d: want both", down, up)
	}
	t.Logf("corruptions: %d on a down machine, %d on a running one", down, up)
}

// Verifies: [io-power-loss-restarts]
// Fails if: a machine that loses power inside an I/O call during the
// fault phase stays down for the rest of it (only the runner's restart at
// the phase's end brings it back), in any seed where that happened; or,
// against vacuity, no seed of 40 loses power inside I/O. Or the
// workload's random numbers differ between a run with power losses
// inside I/O and the same seed without (the downtimes drawn from the
// test's World's stream, where they have one of their own), in any of 10
// seeds; against vacuity, 3 or more of them must have such a loss.
func TestIOPowerLossRestarts(t *testing.T) {
	// In-process: a coverage statistic over 40 seeds, as toFirstFailure's
	// sweeps are. [exec-same] covers the workers.
	rep := dsttest.Sweep(t, dsttest.InProcessForTest(dsttest.Options{Seeds: 40, Faults: fault.Enable(faults.PowerLossEffects()...), FaultPhase: 10 * time.Second, RecoveryPhase: time.Second}), func(h *dsttest.Harness) {
		boots := 0
		h.Host("a", func(w *dst.World) {
			boots++
			if boots > 1 && h.Phase() == dsttest.Faulty {
				h.Note("back", 1) // a boot in the fault phase after the first
			}
			f, err := w.FS().OpenFile("f", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
			if err != nil {
				panic(err)
			}
			for {
				f.Write([]byte("x"))
				f.Sync()
				w.Sleep(time.Millisecond)
			}
		})
	})
	if !rep.OK() {
		t.Fatalf("%+v", rep.Failed)
	}
	losses := 0
	for _, r := range rep.Results {
		if r.Coverage["fault: disk.power-loss-in-io"] == 0 {
			continue
		}
		losses++
		if len(r.Notes) == 0 {
			t.Errorf("seed %d: the machine lost power inside an I/O call and stayed down for the rest of the fault phase", r.Seed)
		}
	}
	if losses == 0 {
		t.Fatal("vacuous: no seed lost power inside an I/O call")
	}
	t.Logf("%d of 40 seeds lost power inside I/O; every one came back within the fault phase", losses)

	// A stream of its own: the downtimes' draws move no one else's. The
	// workload's numbers (the test's World's stream) are the same with
	// power losses inside I/O as without.
	draws := func(seed uint64, mix fault.Mix) (drawn string, lost int) {
		r := dsttest.RunSeed(seed, dsttest.Options{ExactTime: true, Faults: mix, FaultPhase: 5 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1}, func(h *dsttest.Harness) {
			h.Host("a", func(w *dst.World) {
				f, err := w.FS().OpenFile("f", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
				if err != nil {
					panic(err)
				}
				for {
					f.Write([]byte("x"))
					f.Sync()
					w.Sleep(time.Millisecond)
				}
			})
			h.Go(func(w *dst.World) {
				for h.Phase() == dsttest.Faulty {
					drawn += fmt.Sprint(w.Rand().Uint64(), " ")
					w.Sleep(49 * time.Millisecond) // no draw at the phase's last instant
				}
			})
		}, nil)
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
		return drawn, r.Coverage["fault: disk.power-loss-in-io"]
	}
	compared := 0
	for seed := uint64(1); seed <= 10; seed++ {
		with, lost := draws(seed, alwaysOn("disk.power-loss-in-io"))
		without, never := draws(seed, fault.Mix{})
		if never != 0 {
			t.Fatalf("seed %d: power lost inside I/O with the fault off", seed)
		}
		if lost == 0 {
			continue
		}
		compared++
		if with != without {
			t.Fatalf("seed %d: the workload drew other numbers in a run with %d power losses inside I/O than in one with none: the downtimes aren't drawn from a stream of their own\n  with    %s\n  without %s", seed, lost, with, without)
		}
	}
	if compared < 3 {
		t.Fatalf("vacuous: only %d of 10 seeds lost power inside I/O", compared)
	}
}

// Verifies: [run-prints-progress]
// Fails if: Run's summary leaves out how many distinct states the sweep
// reached or a progress quantity's highest value; or, the negative case,
// prints the line for a setup with neither.
func TestRunPrintsProgress(t *testing.T) {
	setup := func(h *dsttest.Harness) {
		n := int64(0)
		h.State(func() uint64 { return uint64(n % 3) })
		h.Progress("rounds", func() int64 { return n })
		h.Go(func(w *dst.World) {
			for range 5 {
				n++
				w.Sleep(time.Millisecond)
			}
		})
	}
	rec := &recorder{TB: t}
	dsttest.Run(rec, dsttest.InProcessForTest(dsttest.Options{Seeds: 3, DeterminismChecks: -1}), setup)
	logs := strings.Join(rec.logs, "\n")
	if !strings.Contains(logs, "states: 3 distinct; progress (highest reached): rounds 5") {
		t.Fatalf("Run's logs lack the states and progress line:\n%s", logs)
	}
	rec = &recorder{TB: t}
	dsttest.Run(rec, dsttest.InProcessForTest(dsttest.Options{Seeds: 3, DeterminismChecks: -1}), func(h *dsttest.Harness) {})
	if logs := strings.Join(rec.logs, "\n"); strings.Contains(logs, "states:") || strings.Contains(logs, "progress (") {
		t.Fatalf("a setup with no states or progress printed a line for them:\n%s", logs)
	}
}

// Verifies: [mount-in-tree]
// Fails if: Mount accepts an absolute directory, "", ".", "..", or one
// that climbs out ("a/../.."), or panics on a clean relative one.
func TestMountInTree(t *testing.T) {
	panics := func(dir string) (msg string) {
		defer func() {
			if r := recover(); r != nil {
				msg = fmt.Sprint(r)
			}
		}()
		dsttest.Mount(dir)
		return ""
	}
	for _, bad := range []string{"/wal", "", ".", "..", "../wal", "a/../..", "./"} {
		if msg := panics(bad); !strings.Contains(msg, strconv.Quote(bad)) {
			t.Errorf("Mount(%q): panic %q, want one naming it", bad, msg)
		}
	}
	for _, good := range []string{"wal", "data/wal/", "./wal"} {
		if msg := panics(good); msg != "" {
			t.Errorf("Mount(%q) panicked: %s", good, msg)
		}
	}
}

// shortOr is short under -short (CI's -race pass), else full: the seeds
// a law test sweeps, its -short form still failing on the law's
// hand-breaks.
func shortOr(short, full int) int {
	if testing.Short() {
		return short
	}
	return full
}

// TestEarlyEndHelper, run as a subprocess, takes another path in a
// worker: it stops between its sweeps there (on the environment, which
// differs between processes), so its second sweep's workers never reach
// it.
func TestEarlyEndHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "1" {
		t.Skip("subprocess helper for TestWorkerExplainsEarlyEnd")
	}
	o := dsttest.Options{Seeds: 4, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	dsttest.Sweep(t, o, func(h *dsttest.Harness) {})
	if os.Getenv("DSTTEST_WORKER") != "" {
		return
	}
	dsttest.Sweep(t, o, func(h *dsttest.Harness) {})
}

// Verifies: [worker-explains-early-end]
// Fails if: a test whose worker stops before the sweep it serves fails
// without the worker saying it serves run 2 and the test ended after run
// 1 (with its file:line), and why: run 1 returned the test's own report
// (so the path depends on something else), or an empty one, too large
// to hand over; or (the negative) a test whose runs all come first says
// it.
func TestWorkerExplainsEarlyEnd(t *testing.T) {
	if !execution.Supported() {
		t.Skip("no worker processes here: seeds run in this process")
	}
	run := func(test string) string {
		cmd := exec.Command(os.Args[0], "-test.run=^"+test+"$", "-dst.bundle=off")
		cmd.Env = append(os.Environ(), "DSTTEST_HELPER=1")
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	out := run("TestEarlyEndHelper")
	if !regexp.MustCompile(`serve its run 2 of TestEarlyEndHelper .*but the test returned or skipped before reaching it\. Its last run before that, run 1 of TestEarlyEndHelper \(dsttest_test\.go:\d+\), returned the report the test's own did`).MatchString(out) {
		t.Errorf("the worker didn't explain the early end:\n%s", out)
	}
	out = run("TestEarlyEndBigHelper")
	if !regexp.MustCompile(`serve its run 2 of TestEarlyEndBigHelper .*but the test failed before reaching it\. Its last run before that, run 1 of TestEarlyEndBigHelper \(.*\), returned an empty report: the test's was too large to hand over \(\d+ (?:B|KiB) of reports, over the 1 B the workers get\)`).MatchString(out) {
		t.Errorf("the worker didn't explain the early end after a report too large to hand over:\n%s", out)
	}
	if out := run("TestKeepGoingHelper"); strings.Contains(out, "worker-explains-early-end") {
		t.Errorf("a test with one run explained an early end:\n%s", out)
	}
}
