package blobfs_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/devicetest"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/blobfs"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/sim"
)

const records = 300

// logOn is a test whose machine "db" appends records to a log on a
// blobfs, syncing each before it counts as acknowledged (a failed Sync is
// retried: blobfs keeps the data dirty), and checks at each boot and at
// the end that every acknowledged record is there. With report, the run
// notes (Harness.Note) its blobfs's injected faults ("injected") and how
// it describes them ("described").
func logOn(bugs blobfs.Bugs, report bool) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		if report {
			// The host's root disk is its device "root": the blobfs the
			// factory below returned, for this run.
			h.Final("report the disk", func(*dst.World) error {
				d := dst.Device[*blobfs.FS](h.Hosts()[0].World(), "root")
				h.Note("injected", d.Injected)
				h.Note("described", d.Describe())
				return nil
			})
		}
		acked := 0
		check := func(fsys dst.FS, when string) error {
			b, err := dst.ReadFile(fsys, "log")
			if errors.Is(err, fs.ErrNotExist) {
				b, err = nil, nil
			}
			if err != nil {
				return err
			}
			lines := strings.SplitAfter(string(b), "\n")
			if lines[len(lines)-1] == "" {
				lines = lines[:len(lines)-1]
			}
			for i, l := range lines {
				if l != fmt.Sprintf("rec %d\n", i) {
					return fmt.Errorf("%s: record %d is %q", when, i, l)
				}
			}
			if len(lines) < acked {
				return fmt.Errorf("%s: the log holds %d records, but %d were acknowledged", when, len(lines), acked)
			}
			return nil
		}
		db := h.Host("db", func(w *dst.World) {
			fsys := w.FS()
			if err := check(fsys, "after a restart"); err != nil {
				h.Fail(err)
				return
			}
			b, _ := dst.ReadFile(fsys, "log")
			f, err := fsys.OpenFile("log", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
			if err != nil {
				h.Fail(err)
				return
			}
			for i := bytes.Count(b, []byte("\n")); i < records; i++ {
				if _, err := f.Write([]byte(fmt.Sprintf("rec %d\n", i))); err != nil {
					h.Fail(err)
					return
				}
				for f.Sync() != nil {
					w.Sleep(time.Millisecond)
				}
				acked = i + 1
				w.Sleep(20 * time.Millisecond)
			}
		}, dsttest.RootDisk(func(env sim.Env) device.Disk {
			return blobfs.New(env, bugs)
		}))
		h.Final("every acknowledged record is in the log", func(*dst.World) error {
			return check(db.World().FS(), "at the end")
		})
	}
}

var crashes = dsttest.Options{Faults: fault.Enable("host.power-loss", "disk.full", "disk.errors", "points.latency").Enable(faults.PowerLossEffects()...).Enable(faults.Gray()...).With(blobfs.Faults...), DeterminismChecks: -1}

// Verifies: [blobfs-behaves-like-os]
// Fails if: blobfs fails the FS suite; or (negative) NoDelimiter, a
// listing of every name under a directory, isn't caught by the checks that
// list directories.
func TestFSContract(t *testing.T) {
	devicetest.FS(t, func(env sim.Env) device.Disk { return blobfs.New(env, blobfs.Bugs{}) })
	r := &recorder{TB: t}
	devicetest.FS(r, func(env sim.Env) device.Disk { return blobfs.New(env, blobfs.Bugs{NoDelimiter: true}) })
	if got := r.checks(); !slices.Contains(got, "fs/dirs") || !slices.Contains(got, "fs/walk-glob-dirfs") {
		t.Errorf("NoDelimiter: failed checks %v, want fs/dirs and fs/walk-glob-dirfs among them", got)
	}
}

// Verifies: [synced-survives]
// Fails if: an acknowledged record is lost in 100 seeds of crashes, power
// loss in uploads, failed and slow uploads; or (negative) the faults never
// happen: no failed upload, no power loss in an upload or losing data.
func TestSyncedSurvives(t *testing.T) {
	o := crashes
	o.Seeds = 100
	dsttest.Run(t, o, func(h *dsttest.Harness) {
		logOn(blobfs.Bugs{}, false)(h)
		for _, m := range []string{blobfs.MarkUploadFailed, blobfs.MarkLostUpload, blobfs.MarkLostOnCrash, blobfs.MarkSlow} {
			h.Sometimes(m) // the device marks them
		}
	})
}

// Verifies: [honours-faults]
// Fails if: with none of its faults enabled, blobfs fails, injects a fault
// or marks one in any of 30 seeds, or describes faults; or (negative) IgnoreFaults,
// which fails uploads anyway, isn't caught.
func TestHonoursFaults(t *testing.T) {
	o := dsttest.Options{Seeds: 30, DeterminismChecks: -1}
	injected := func(rep dsttest.Report) (n int, marks []string, desc string) {
		n = dsttest.SumNotes[int](rep, "injected")
		for _, d := range dsttest.NotesOf[string](rep, "described") {
			if d != "no faults" {
				desc = d
			}
		}
		for m := range rep.Coverage {
			if strings.HasPrefix(m, "blobfs:") {
				marks = append(marks, m)
			}
		}
		return n, marks, desc
	}
	// The correct blobfs is the test's sweep (Run); the plant's sweep
	// keeps its own seeds.
	correct := dsttest.Run(t, o, logOn(blobfs.Bugs{}, true))
	ignoring := dsttest.Sweep(t, o, logOn(blobfs.Bugs{IgnoreFaults: true}, true))
	if n, marks, desc := injected(correct); n > 0 || len(marks) > 0 || desc != "" {
		t.Errorf("no faults: %d faults injected, marks %v, described as %q", n, marks, desc)
	}
	if n, _, _ := injected(ignoring); n == 0 {
		t.Errorf("IgnoreFaults: no fault injected with no faults enabled; the check can't fail")
	}
}

// Verifies: [marks-steer]
// Fails if: guided exploration, from 4 first seeds, doesn't find
// SwallowUploadError (a failed upload reported durable, lost at the next
// power loss) by forking from the failed upload's marker from each of
// them (among its failures in 400 runs: a fresh seed may fail first, as
// in a sweep), in fewer runs to its first failures in all than sweeps
// from the same seeds; if a failure isn't
// a lost acknowledged record; if the report doesn't carry blobfs's
// description of the seed's faults; or if a failing path doesn't replay.
func TestMarksSteer(t *testing.T) {
	bug := logOn(blobfs.Bugs{SwallowUploadError: true}, false)
	o := crashes
	o.FaultPhase, o.RecoveryPhase = 3*time.Second, 3*time.Second
	// Every sweep and exploration first, then the checks: the seeds run in
	// workers that run this test up to each, and a call made only when an
	// earlier one's report says so would move the rest (see dsttest's "Worker processes").
	type round struct {
		first                  uint64
		sweep, guided, keeping dsttest.Report
	}
	var rounds []round
	for k := range uint64(4) {
		o.FirstSeed = 1 + 1000*k
		o.Seeds, o.Explore.Runs = 400, 0
		r := round{first: o.FirstSeed, sweep: dsttest.Sweep(t, o, bug)}
		o.Explore.Runs, o.Explore.By = 400, []string{"markers"}
		r.guided = dsttest.Explore(t, o, bug)
		k := o
		k.KeepGoing = true
		r.keeping = dsttest.Explore(t, k, bug)
		rounds = append(rounds, r)
	}
	runs := map[string]int{}
	for _, r := range rounds {
		o.FirstSeed = r.first
		sweep, guided := r.sweep, r.guided
		runs["sweep"] += sweep.Runs
		runs["guided"] += guided.Runs
		if len(guided.Failed) == 0 {
			t.Errorf("from seed %d: exploration found nothing in %d runs", o.FirstSeed, guided.Runs)
			continue
		}
		t.Logf("from seed %d: exploration's first failure at run %d (%v); the sweep's at %d (%d found)", o.FirstSeed, guided.Runs, guided.Failed[0].Path, sweep.Runs, len(sweep.Failed))
		fromMark := func(f dsttest.Result) bool {
			n := len(f.Path.Forks)
			return n > 0 && f.Path.Forks[n-1].Marker == blobfs.MarkUploadFailed
		}
		failed := guided.Failed
		if !slices.ContainsFunc(failed, fromMark) {
			failed = r.keeping.Failed
		}
		i := slices.IndexFunc(failed, fromMark)
		if i < 0 {
			t.Errorf("from seed %d: no failure in 400 guided runs is a fork from %q", o.FirstSeed, blobfs.MarkUploadFailed)
			continue
		}
		f := failed[i]
		if !strings.Contains(f.Err.Error(), "were acknowledged") {
			t.Errorf("the failure is %v, want a lost acknowledged record", f.Err)
		}
		if !slices.ContainsFunc(f.Devices, func(d string) bool { return strings.HasPrefix(d, "db disk: ") }) {
			t.Errorf("the report's devices are %q, want blobfs's description", f.Devices)
		}
		if r := dsttest.RunPath(f.Path, o, bug, nil); r.Err == nil {
			t.Errorf("path %v passed on replay", f.Path)
		}
	}
	if runs["guided"] >= runs["sweep"] {
		t.Errorf("exploration took %d runs to its first failures, sweeps %d", runs["guided"], runs["sweep"])
	}
}

// recorder is a testing.TB that keeps the suite's errors instead of
// failing the test.
type recorder struct {
	testing.TB
	errs []string
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *recorder) checks() []string {
	var out []string
	for _, e := range r.errs {
		name, _, _ := strings.Cut(e, " ")
		name = strings.TrimSuffix(name, ":")
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
