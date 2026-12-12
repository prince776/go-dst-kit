//go:build race

package dsttest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/racecorpus/raceprog"
)

// Race detection's verdict in workers (raceverdict.go). Each program runs
// in a runner of its own (fresh workers): the race detector reports a
// pair of places once per process, so a race one program made would hide
// the next program's in the same worker.

var raceVerdictOpts = Options{Race: true, Parallel: 1, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}

// verdictProg is a small program of the given kind, on one host.
func verdictProg(kind string) func(h *Harness) {
	return func(h *Harness) {
		c := &raceprog.Counter{}
		switch kind {
		case "checked-racy":
			// An Always check reading the word the program races on.
			h.Always("reads the counter", func() error { _ = raceprog.Read(c); return nil })
		case "failing-check-racy":
			h.Always("counter stays small", func() error {
				if raceprog.Read(c) > 1 {
					return errors.New("the counter passed 1")
				}
				return nil
			})
		case "states-racy":
			h.State(func() uint64 { return uint64(raceprog.Read(c)) })
		}
		h.Host("a", func(w *dst.World) {
			switch kind {
			case "racy", "checked-racy", "failing-check-racy", "states-racy":
				raceprog.Pair(w, func() { raceprog.Bump(c) }, func() { raceprog.Bump(c) })
			case "safe":
				raceprog.Pair(w, func() { raceprog.BumpLocked(c) }, func() { raceprog.BumpLocked(c) })
			case "device":
				f, _ := dst.Create(w.FS(), "f")
				raceprog.Pair(w, func() { f.Write([]byte("abc")) }, func() { f.Write([]byte("def")) })
			case "buffer":
				f, _ := dst.Create(w.FS(), "f")
				buf := []byte("abcdef")
				raceprog.Pair(w, func() { f.Write(buf) }, func() { buf[0] = 'x' })
			case "harness":
				raceprog.Pair(w, func() { c.N++ }, func() { c.N++ })
			case "gorace":
				h.Note("gorace", os.Getenv("GORACE"))
				h.Note("log", execution.RaceLogFile())
			}
			w.Sleep(time.Millisecond)
		})
	}
}

// runVerdict runs seed 1 of kind's program in a fresh worker.
func runVerdict(t *testing.T, kind string) Result {
	t.Helper()
	r := newRunner(t, raceVerdictOpts, verdictProg(kind))
	defer r.Close()
	return r.Run([]Path{{Seed: 1}}, variant{})[0]
}

func needRaceWorkers(t *testing.T) {
	if !execution.Supported() {
		t.Skip("no worker processes here: race detection runs in them")
	}
}

// Verifies: [race-verdict]
// Fails if: with race detection on, a seed whose program races (two of
// its goroutines writing a counter in a program's file) doesn't fail
// with a RaceError naming both sides and showing their stacks, and its
// verdict line counting its reports; or its safe twin (the writes under
// a lock) fails; or a seed whose only reports the filter drops (two
// device calls racing inside the disk; two test-file accesses) fails, or
// its numbers don't count them by class; or a device's race with the
// program's buffer isn't kept with the device side named by its own
// frame and placed at the program's call.
func TestRaceVerdict(t *testing.T) {
	needRaceWorkers(t)
	// Every runner first: a worker runs the test function again up to its
	// runner, and a check failing in it before then ends the worker.
	res := map[string]Result{}
	for _, kind := range []string{"racy", "safe", "device", "harness", "buffer"} {
		res[kind] = runVerdict(t, kind)
	}
	racy := res["racy"]
	var re *RaceError
	if !errors.As(racy.Err, &re) || !re.filtered || racy.Kind != "race" {
		t.Fatalf("racy: got %v (kind %q), want race detection's RaceError", racy.Err, racy.Kind)
	}
	if !regexp.MustCompile(`^data race: (read|write) by \S+/raceprog\.Bump \(raceprog\.go:\d+\) vs (read|write) by \S+/raceprog\.Bump \(raceprog\.go:\d+\)\n`).MatchString(re.Report) ||
		!strings.Contains(re.Report, "raceprog.go:") || !strings.Contains(re.Report, "\n  Previous write at 0x") {
		t.Errorf("racy: the report doesn't name both sides with their stacks:\n%s", re.Report)
	}
	if !racy.race.On || racy.race.Kept == 0 || !strings.Contains(re.Report, fmt.Sprintf("race detection: %d race reports in the seed's race pass, %d kept", racy.race.Reports, racy.race.Kept)) {
		t.Errorf("racy: numbers %+v, verdict line missing in:\n%s", racy.race, re.Report)
	}
	if safe := res["safe"]; safe.Err != nil || !safe.race.On || safe.race.Reports != 0 {
		t.Errorf("safe: %v, %+v; want a pass with no report", safe.Err, safe.race)
	}
	dev := res["device"]
	if dev.Err != nil || dev.race.Kept != 0 || dev.race.Dropped["device"] == 0 || dev.race.Dropped["device"] != dev.race.Reports {
		t.Errorf("device: %v, %+v; want a pass, every report dropped as device code on both sides", dev.Err, dev.race)
	}
	harness := res["harness"]
	if harness.Err != nil || harness.race.Dropped["harness"] == 0 {
		t.Errorf("harness: %v, %+v; want a pass, the test-file pair dropped", harness.Err, harness.race)
	}
	buf := res["buffer"]
	if !errors.As(buf.Err, &re) || !regexp.MustCompile(`^data race: (read|write) by device code \S+/device/simdisk\.\(\*file\)\.\w+ \(simdisk\.go:\d+\), called from \S+verdictProg\S+ \(raceverdict_race_internal_test\.go:\d+\) vs (read|write) by \S+ \(raceverdict_race_internal_test\.go:\d+\)\n`).MatchString(re.Report) {
		t.Errorf("buffer: got %v; want the device's read of the program's buffer, at the program's call", buf.Err)
	}
}

// Verifies: [race-two-pass]
// Fails if: with race detection on, an Always check reading the word the
// program races on hides the race (the check runs in the race pass); a
// seed whose check fails and whose program races doesn't report both,
// its own failure first (the Kind and Signature the check's, errors.As
// finding both, the message showing both); or the State signals of a
// seed aren't its invariant pass's (none recorded).
// (Hand-broken: the callbacks run in the race pass too, and the race on
// the word the check reads goes unreported.)
func TestRaceTwoPasses(t *testing.T) {
	needRaceWorkers(t)
	checked := runVerdict(t, "checked-racy")
	failing := runVerdict(t, "failing-check-racy")
	states := runVerdict(t, "states-racy")
	var re *RaceError
	if !errors.As(checked.Err, &re) || !strings.Contains(re.Report, "raceprog.Bump") {
		t.Errorf("a race on a word an Always check reads: got %v, want the race reported", checked.Err)
	}
	var inv *InvariantError
	if !errors.As(failing.Err, &inv) || !errors.As(failing.Err, &re) || failing.Kind != "always" {
		t.Fatalf("a failing check and a race: got %v (kind %q), want both, the check's kind", failing.Err, failing.Kind)
	}
	msg := failing.Err.Error()
	if !strings.HasPrefix(msg, inv.Error()) || !strings.Contains(msg, raceJoins+"data race: ") || Signature(failing.Err) != Signature(inv) {
		t.Errorf("a failing check and a race: the check's failure must come first, the race joined after it:\n%s", msg)
	}
	if len(states.firstStates) == 0 || !errors.As(states.Err, &re) {
		t.Errorf("State signals: %d states recorded, err %v; want the invariant pass's states and the race", len(states.firstStates), states.Err)
	}
}

// Verifies: [race-history-zero]
// Fails if: a worker with race detection doesn't run with GORACE's
// history_size=0 before the user's own GORACE (which may raise it) and
// its race log, in the worker's own TMPDIR, last.
func TestRaceWorkerGORACE(t *testing.T) {
	needRaceWorkers(t)
	if !execution.IsWorker() { // the worker runs this again: its GORACE is the one it started with
		t.Setenv("GORACE", "history_size=3")
	}
	res := runVerdict(t, "gorace")
	var gorace, log string
	for _, n := range res.Notes {
		switch n.Key {
		case "gorace":
			gorace = n.Value.(string)
		case "log":
			log = n.Value.(string)
		}
	}
	if !regexp.MustCompile(`^atexit_sleep_ms=50 history_size=0 history_size=3 log_path=\S+race$`).MatchString(gorace) {
		t.Errorf("the worker's GORACE: %q", gorace)
	}
	_, base, _ := strings.Cut(gorace, "log_path=")
	if log == "" || !strings.HasPrefix(log, base+".") || !strings.Contains(log, "dst-worker") {
		t.Errorf("the worker's race log %q (GORACE %q): want log_path's, with the pid, in the worker's TMPDIR", log, gorace)
	}
}

// TestRaceReplayHelper sweeps a racy program, when run as a subprocess.
func TestRaceReplayHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "racereplay" {
		t.Skip("subprocess helper for TestRaceReplayLine")
	}
	o := raceVerdictOpts
	o.Race = false // by flag: -dst.race
	o.Seeds = 1
	Run(t, o, verdictProg("racy"))
}

// Verifies: [race-verdict]
// Fails if: a sweep run with -dst.race whose seed race detection fails
// doesn't print a replay line asking for a -race build and -dst.race, or
// the sweep's race-detection line.
func TestRaceReplayLine(t *testing.T) {
	needRaceWorkers(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestRaceReplayHelper$", "-test.v", "-dst.bundle=off", "-dst.race")
	cmd.Env = append(os.Environ(), "DSTTEST_HELPER=racereplay")
	out, _ := cmd.CombinedOutput()
	if !regexp.MustCompile(`go test -race -run '\^TestRaceReplayHelper\$' -v \S+ -dst.seed=1 -dst.v -dst.race`).Match(out) {
		t.Errorf("no replay line with -race and -dst.race in:\n%s", out)
	}
	if !regexp.MustCompile(`race detection: 1 seeds, \d+ race reports in their race passes, \d+ kept \(1 seeds failed by them\)`).Match(out) {
		t.Errorf("no race-detection line in:\n%s", out)
	}
}
