//go:build race

package dsttest

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/raceprog"
	"github.com/prince776/go-dst-kit/sim"
	"io/fs"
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
		var hopts []HostOption
		if kind == "capability" {
			hopts = append(hopts, RootDisk(func(env sim.Env) device.Disk { return &racedev.CapDisk{Disk: DefaultDisk(env)} }))
		}
		if strings.HasPrefix(kind, "shared-pkg") {
			hopts = append(hopts, Device("kvsim", func(env sim.Env) *raceprog.Sim { return raceprog.NewSim() }))
		}
		h.Host("a", func(w *dst.World) {
			switch kind {
			case "capability":
				// The device's own counter, written in its file's Write and
				// read through its capability (dst.As): a device pair.
				c, _ := dst.As[interface{ Writes() int }](w.FS())
				f, _ := dst.Create(w.FS(), "f")
				raceprog.Pair(w, func() { f.Write([]byte("abc")) }, func() { _ = c.Writes() })
			case "shared-pkg-device":
				// The named device's own state, through its methods from
				// two goroutines: a device pair, though its package is the
				// program's too.
				d := dst.Device[*raceprog.Sim](w, "kvsim")
				raceprog.Pair(w, func() { d.Inc() }, func() { _ = d.Count() })
			case "opened-resource":
				// A fake's resource (dst.Opened inside its op), its state
				// written by the fake's next op and read by the program
				// through the resource's own method: a device pair.
				ctx := context.Background()
				r, _ := dst.Call(w, ctx, "res.open", dst.Errors{}, func(context.Context) (*raceprog.Res, error) {
					r := &raceprog.Res{}
					dst.Opened(w, "res", "r", r)
					return r, nil
				})
				raceprog.Pair(w, func() {
					dst.Call(w, ctx, "res.inc", dst.Errors{}, func(context.Context) (int, error) { r.Inc(); return 0, nil })
				}, func() { _ = r.Count() })
			case "racy", "checked-racy", "failing-check-racy", "states-racy", "shared-pkg-racy":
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
		}, hopts...)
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
// Verifies: [race-device-package]
// Fails if: with race detection on, a seed whose program races (two of
// its goroutines writing a counter in a program's file) doesn't fail
// with a RaceError naming both sides and showing their stacks, and its
// verdict line counting its reports; or its safe twin (the writes under
// a lock) fails; or a seed whose only reports the filter drops (two
// device calls racing inside the disk; two test-file accesses) fails, or
// its numbers don't count them by class; or a device's race with the
// program's buffer isn't kept with the device side named by its own
// frame and placed at the program's call; or a device's capability
// (dst.As) reading the device's own state against the device's write is
// not dropped as a device pair (the run's device types missing from the
// worker's filter, [race-device-package]); or, with a named device whose
// type shares the program's package, the program's race there isn't kept
// or the device's own methods racing aren't dropped as a device pair; or
// a fake's resource registered with dst.Opened behind dst.Call, read by
// the program through its own method while the fake's op writes it, is
// not dropped as a device pair.
func TestRaceVerdict(t *testing.T) {
	needRaceWorkers(t)
	// Every runner first: a worker runs the test function again up to its
	// runner, and a check failing in it before then ends the worker.
	res := map[string]Result{}
	for _, kind := range []string{"racy", "safe", "device", "harness", "buffer", "capability", "shared-pkg-racy", "shared-pkg-device", "opened-resource"} {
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
	// [race-device-package]: the run's device types reach the
	// worker's filter (racedev's, the root disk's own type).
	if cp := res["capability"]; cp.Err != nil || cp.race.Kept != 0 || cp.race.Dropped["device"] == 0 {
		t.Errorf("capability: %v, %+v; want a pass, the capability's read and the device's write a device pair", cp.Err, cp.race)
	}
	// The program's race in the package of a named device (raceprog.Sim
	// beside raceprog.Bump): the program's, kept; the device's own state
	// through its methods: a device pair.
	if sp := res["shared-pkg-racy"]; !errors.As(sp.Err, &re) || sp.race.Kept == 0 || !strings.Contains(re.Report, "raceprog.Bump") {
		t.Errorf("shared-pkg-racy: %v, %+v; want the program's race in a named device's package kept", sp.Err, sp.race)
	}
	if sd := res["shared-pkg-device"]; sd.Err != nil || sd.race.Kept != 0 || sd.race.Dropped["device"] == 0 {
		t.Errorf("shared-pkg-device: %v, %+v; want a pass, the named device's methods a device pair", sd.Err, sd.race)
	}
	// A fake's Opened resource: its methods are the fake's code.
	if or := res["opened-resource"]; or.Err != nil || or.race.Kept != 0 || or.race.Dropped["device"] == 0 {
		t.Errorf("opened-resource: %v, %+v; want a pass, the resource's method and the fake's op a device pair", or.Err, or.race)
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

// Verifies: [race-history-zero], [race-gorace-pinned]
// Fails if: a worker with race detection doesn't run with GORACE's
// history_size=0 before the user's own GORACE (which may raise it), then
// halt_on_error=0, suppress_equal_stacks=1 and suppress_equal_addresses=0
// over the user's (whose halt_on_error=1, suppress_equal_stacks=0 and
// strip_path_prefix are dropped), and its race log,
// in the worker's own TMPDIR, last.
func TestRaceWorkerGORACE(t *testing.T) {
	needRaceWorkers(t)
	if !execution.IsWorker() { // the worker runs this again: its GORACE is the one it started with
		t.Setenv("GORACE", "history_size=3 halt_on_error=1 strip_path_prefix=/x suppress_equal_stacks=0")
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
	if !regexp.MustCompile(`^atexit_sleep_ms=50 history_size=0 history_size=3 halt_on_error=0 suppress_equal_stacks=1 suppress_equal_addresses=0 log_path=\S+race$`).MatchString(gorace) {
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

// Verifies: [race-bundle-failure]
// Fails if: the bundle of a seed race detection alone failed records no
// failure (its recording rerun's races are no verdict), instead of the
// race failure, kind "race", with its report; or (negative) a passing
// seed's rerun is given one.
func TestRaceBundleRecordsFailure(t *testing.T) {
	needRaceWorkers(t)
	if err := flag.Set("dst.bundle", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer flag.Set("dst.bundle", "")
	r := newRunner(t, raceVerdictOpts, verdictProg("racy"))
	defer r.Close()
	res := r.Run([]Path{{Seed: 1}}, variant{})[0]
	var re *RaceError
	if !errors.As(res.Err, &re) {
		t.Fatalf("the racy seed: %v, want a RaceError", res.Err)
	}
	if execution.IsWorker() {
		return
	}
	dir, err := r.bundle(res)
	if err != nil || dir == "" {
		t.Fatalf("no bundle: %q, %v", dir, err)
	}
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f := b.Manifest.Failure; f.Kind != "race" || !strings.Contains(f.Message, "data race") {
		t.Errorf("the bundle's failure: kind %q, message %q; want the race failure", f.Kind, f.Message)
	}
}

// Verifies: [replay-command] (a race worker that ended)
// Fails if: a seed that ended its race-detection worker (os.Exit in the
// program) gets a replay line without -race: its record never came back,
// and the line must still ask for the build its race detection needs.
func TestRaceEndedReplayLine(t *testing.T) {
	needRaceWorkers(t)
	r := newRunner(t, raceVerdictOpts, func(h *Harness) {
		h.Host("dut", func(w *dst.World) { os.Exit(7) })
	})
	defer r.Close()
	res := r.Run([]Path{{Seed: 1}}, variant{})[0]
	if execution.IsWorker() {
		return
	}
	var end *EndedError
	if !errors.As(res.Err, &end) {
		t.Fatalf("the seed: %v, want an EndedError", res.Err)
	}
	if line := replayCommand(t.Name(), 1, res.Path, res.detection); !strings.Contains(line, "go test -race ") {
		t.Errorf("the ended seed's replay line %q has no -race", line)
	}
}

// markDisk is a user-written disk whose OpenFile marks a behaviour through
// its sim.Env, as the built-in disk marks its errors.
type markDisk struct {
	device.Disk
	env sim.Env
}

func (d *markDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	d.env.Mark("log: open")
	return d.Disk.OpenFile(name, flag, perm)
}

// Verifies: [race-mark-bookkeeping]
// Fails if: with race detection on, the harness's marker bookkeeping
// (Harness.Mark and Count's coverage map, the scheduler's marks), touched
// by a device marking a behaviour and by the program's log hook marking
// one, unordered, fails the seed as the program's race: the kit's frames
// lost from the program's side. Run it on Go 1.27 too
// (GOTOOLCHAIN=go1.27.4), where a single-result map read reports its
// runtime function in place of its caller's frame. (Hand-broken on Go
// 1.27: the scheduler's Mark go:norace again, so Harness.Mark's frame
// shows through no instrumented entry -> seeds 1 and 3 fail with the
// wal-g false alarm; on Go 1.25 the norace frame survives as the caller
// pc.)
func TestRaceMarkBookkeeping(t *testing.T) {
	needRaceWorkers(t)
	r := newRunner(t, raceVerdictOpts, func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			raceprog.Pair(w, func() {
				f, err := dst.Create(w.FS(), "f")
				if err == nil {
					f.Close()
				}
			}, func() { raceprog.MarkLog(h, "hello") })
			w.Sleep(time.Millisecond)
		}, RootDisk(func(env sim.Env) device.Disk { return &markDisk{DefaultDisk(env), env} }))
	})
	defer r.Close()
	res := r.Run([]Path{{Seed: 1}, {Seed: 2}, {Seed: 3}}, variant{})
	if execution.IsWorker() {
		return
	}
	for _, x := range res {
		if x.Err != nil {
			t.Errorf("seed %d: %v", x.Seed, x.Err)
		}
	}
}
