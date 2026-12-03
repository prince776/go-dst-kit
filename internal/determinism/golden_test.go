package determinism

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/runhook"
)

var update = flag.Bool("update", false, "re-record testdata/golden.txt: the torture program's history per seed")

const goldenFile = "testdata/golden.txt"

// seeds is how many of the golden's seeds a run checks: all 32, or 8
// with -short.
func seeds() int {
	if testing.Short() {
		return 8
	}
	return 32
}

// history is one seed's: the trace's fingerprint (the schedule), the
// steps and simulated time it took, and the digest of every value the
// program saw.
func history(r dsttest.Result) string {
	digest := "none"
	for _, n := range r.Notes {
		if n.Key == "digest" {
			digest = fmt.Sprintf("%016x", n.Value)
		}
	}
	return fmt.Sprintf("seed %d: trace %016x steps %d time %v digest %s", r.Seed, r.Fingerprint, r.Steps, r.SimTime, digest)
}

// inProcess is the histories of seeds 1..n run in this process.
func inProcess(t *testing.T, n int, bug string) []string {
	t.Helper()
	var out []string
	for seed := uint64(1); seed <= uint64(n); seed++ {
		r := dsttest.RunSeed(seed, options(), torture(bug), nil)
		if r.Err != nil {
			t.Fatalf("seed %d: the torture program failed (it has no checks: this is the kit, or the program): %v", seed, r.Err)
		}
		out = append(out, history(r))
		for marker, times := range r.Coverage {
			reached[marker] += times
		}
	}
	return out
}

// reached is how often the in-process runs reached each marker (the
// program's own and the runner's "fault: NAME").
var reached = map[string]int{}

// inWorkers is the same, run in worker processes.
func inWorkers(t *testing.T, n int) []string {
	t.Helper()
	var paths []dsttest.Path
	for seed := uint64(1); seed <= uint64(n); seed++ {
		paths = append(paths, dsttest.Path{Seed: seed})
	}
	r := runhook.New(t, options(), torture(""))
	defer r.Close()
	var ps []any
	for _, p := range paths {
		ps = append(ps, p)
	}
	var out []string
	for _, x := range r.Run(ps, nil, 0) {
		res := x.(dsttest.Result)
		if res.Err != nil {
			t.Fatalf("seed %d, in a worker: %v", res.Seed, res.Err)
		}
		out = append(out, history(res))
	}
	return out
}

// Verifies: [one-history-per-seed]
// Fails if: for any of 32 seeds (8 with -short) of the torture program
// (every facility of the World at once, under every built-in fault), the
// history (trace fingerprint, steps, simulated time, and the digest of
// every value the program saw) differs from the one recorded in
// testdata/golden.txt: run in this process at the machine's GOMAXPROCS
// (and a quarter of the seeds at 1, 2 and 16), or in worker processes; and so, across the lanes CI runs
// this test in, with and without the race detector, on each Go release
// and each platform. Or (the negative cases: the comparison can tell) a
// program that decides from the real clock, from a map's order, or from
// the process's global random stream has the same history twice.
func TestOneHistoryPerSeed(t *testing.T) {
	n := seeds()
	if *update {
		got := inProcess(t, 32, "")
		text := "# The torture program's history per seed (internal/determinism). Re-record: go test ./internal/determinism -update\n" + strings.Join(got, "\n") + "\n"
		if err := os.MkdirAll(filepath.Dir(goldenFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenFile, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("recorded %d seeds in %s", len(got), goldenFile)
	}
	data, err := os.ReadFile(goldenFile)
	if err != nil {
		t.Fatalf("%v (record it: go test ./internal/determinism -update)", err)
	}
	var golden []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.HasPrefix(line, "#") {
			golden = append(golden, line)
		}
	}
	if len(golden) < n {
		t.Fatalf("%s has %d seeds, want %d", goldenFile, len(golden), n)
	}
	check := func(how string, got []string) {
		t.Helper()
		var moved []string
		for i, line := range got {
			if line != golden[i] {
				moved = append(moved, fmt.Sprintf("  recorded %s\n  now      %s", golden[i], line))
			}
		}
		if len(moved) == 0 {
			return
		}
		changed := len(moved)
		if len(moved) > 4 {
			moved = append(moved[:4], fmt.Sprintf("  ... and %d more", len(moved)-4))
		}
		t.Errorf(`%s (%s %s/%s): %d of %d seeds' histories changed:
%s
If only this lane differs (this GOMAXPROCS, workers, -race, this Go release or platform), the kit has lost determinism there: that is a bug to find, not a golden to re-record.
If every lane differs the same way, a change to the kit moved seeds: runs of existing seeds, in every user's tests, are now other runs, and a seed that failed before may not replay. If that is meant:
  go test ./internal/determinism -update
and add a CHANGELOG line saying that seeds' histories changed and with what.`,
			how, runtime.Version(), runtime.GOOS, runtime.GOARCH, changed, len(got), strings.Join(moved, "\n"))
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	procs := runtime.GOMAXPROCS(0)
	check(fmt.Sprintf("in this process, GOMAXPROCS %d", procs), inProcess(t, n, ""))
	few := n / 4 // enough to show a scheduler that leans on the real one
	for _, p := range []int{1, 2, 16} {
		if p != procs {
			runtime.GOMAXPROCS(p)
			check(fmt.Sprintf("in this process, GOMAXPROCS %d", p), inProcess(t, few, ""))
		}
	}
	runtime.GOMAXPROCS(procs)
	check("in worker processes", inWorkers(t, n))

	// Not vacuous: over all its seeds the program did each of the things
	// it is there to do, under each kind of fault.
	if n == 32 {
		for _, marker := range mustReach {
			if reached[marker] == 0 {
				t.Errorf("no seed reached %q: the torture program doesn't cover it any more (reached: %v)", marker, reached)
			}
		}
	}

	// The comparison can tell: each planted way to lose determinism
	// gives some seed another history on a second run.
	for _, bug := range []string{"wallclock", "maporder", "wrongstream"} {
		same := true
		first := inProcess(t, 2, bug)
		for range 3 {
			if strings.Join(inProcess(t, 2, bug), "\n") != strings.Join(first, "\n") {
				same = false
				break
			}
		}
		if same {
			t.Errorf("the program with %s planted had the same histories four times over 2 seeds: the comparison can't tell a lost determinism", bug)
		}
	}
}

// mustReach is what the 32 seeds must reach between them.
var mustReach = []string{
	// the program's own
	"a client got an answer", "a host got an answer", "a datagram arrived", "a select timed out",
	"an AfterFunc ran", "a fault point failed", "a snapshot was renamed into place",
	"a host booted with a log", "a host booted with a snapshot", "an fsync failed",
	"an unsynced name survived a crash",
	// the kit's: each kind of fault did something
	"fault: host.power-loss", "fault: host.crash", "fault: host.pause", "fault: host.mass-restart",
	"fault: process.kill", "fault: process.pause", "fault: link.cut", "fault: link.cut-one-way",
	"fault: link.udp-loss", "fault: disk.full", "fault: disk.holes", "fault: disk.corrupt",
	"fault: disk.errors.write", "fault: disk.stall", "fault: clock.step", "fault: service.outage",
	"a crash lost an unsynced write", "process killed", "host powered off", "link lost a segment",
}
