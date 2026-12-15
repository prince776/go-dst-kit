package dsttest

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// bzQuiet is a cheap passing system: a seed costs milliseconds.
func bzQuiet(h *Harness) {
	h.Host("a", func(w *dst.World) { w.Sleep(time.Millisecond) })
}

var bzOpts = Options{Seeds: 12, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond,
	DeterminismChecks: -1, Parallel: 1, inProcess: true}

// asShard runs the rest of the test as shard idx of total under mode
// (-dst.shard), with the decision made afresh.
func asShard(t *testing.T, idx, total int, mode string) {
	t.Helper()
	t.Setenv(envTotalShards, strconv.Itoa(total))
	t.Setenv(envShardIndex, strconv.Itoa(idx))
	t.Setenv(envShardStatus, filepath.Join(t.TempDir(), "status", "shard"))
	prev := *flagShard
	*flagShard = mode
	shardOnce = sync.Once{}
	t.Cleanup(func() { *flagShard = prev; shardOnce = sync.Once{} })
}

func bzSeeds(rep Report) []uint64 {
	var s []uint64
	for _, r := range rep.Results {
		s = append(s, r.Seed)
	}
	return s
}

// Verifies: [shard-splits-seeds]
// Run under TEST_TOTAL_SHARDS and TEST_SHARD_INDEX runs the seeds whose
// offset from the first is the index modulo the total: over every shard
// each seed runs exactly once. The status file is touched; with
// -dst.shard=auto and the status file already there (the runner sharded
// by test function) a Run keeps every seed; -dst.seed ignores the shards.
// Fails if shards overlap or leave a seed out (drop the filter in sweep
// and every shard runs all 12), the status file isn't touched, auto
// splits what the runner already split, or a replay is sliced.
func TestShardSplitsSeeds(t *testing.T) {
	const total = 4
	count := map[uint64]int{}
	for idx := range total {
		asShard(t, idx, total, "seeds")
		rep := Run(&fakeTB{TB: t}, bzOpts, bzQuiet)
		if len(rep.Results) != 3 {
			t.Fatalf("shard %d ran %v: want 3 of 12 seeds", idx, bzSeeds(rep))
		}
		for _, s := range bzSeeds(rep) {
			if int(s-1)%total != idx {
				t.Fatalf("shard %d ran seed %d", idx, s)
			}
			count[s]++
		}
		if _, err := os.Stat(os.Getenv(envShardStatus)); err != nil {
			t.Fatalf("shard %d didn't touch the status file: %v", idx, err)
		}
	}
	for s := uint64(1); s <= 12; s++ {
		if count[s] != 1 {
			t.Fatalf("seed %d ran %d times over the shards: %v", s, count[s], count)
		}
	}

	// auto, with the runner's own sharding already marked by its file.
	asShard(t, 1, total, "auto")
	if err := touch(os.Getenv(envShardStatus)); err != nil {
		t.Fatal(err)
	}
	if rep := Run(&fakeTB{TB: t}, bzOpts, bzQuiet); len(rep.Results) != 12 {
		t.Fatalf("auto sliced a sweep the runner had sharded: %v", bzSeeds(rep))
	}
	// auto, nobody else sharding: slices.
	asShard(t, 1, total, "auto")
	if rep := Run(&fakeTB{TB: t}, bzOpts, bzQuiet); len(rep.Results) != 3 {
		t.Fatalf("auto didn't slice with no status file: %v", bzSeeds(rep))
	}
	// a replay of one seed, from shard 2 (which doesn't own seed 7: 6%4 == 2, it does; use 8).
	asShard(t, 2, total, "seeds")
	prev := *flagSeed
	*flagSeed = 8
	defer func() { *flagSeed = prev }()
	if rep := Run(&fakeTB{TB: t}, bzOpts, bzQuiet); len(rep.Results) != 1 || rep.Results[0].Seed != 8 {
		t.Fatalf("-dst.seed=8 on shard 2 ran %v", bzSeeds(rep))
	}
}

// Verifies: [shard-splits-seeds] (guided runs)
// An exploring Run's shards split its runs (their counts sum to Runs)
// and draw fresh seeds from disjoint residue classes. Fails if shards
// each explore all the runs, or share root seeds.
func TestShardSplitsExploration(t *testing.T) {
	const total = 3
	opts := bzOpts
	opts.Explore.Runs = 10
	runs := 0
	roots := map[uint64]int{}
	for idx := range total {
		asShard(t, idx, total, "seeds")
		rep := Run(&fakeTB{TB: t}, opts, bzQuiet)
		runs += len(rep.Results)
		for _, r := range rep.Results {
			if int(r.Path.Seed-1)%total != idx {
				t.Fatalf("shard %d explored root seed %d", idx, r.Path.Seed)
			}
			roots[r.Path.Seed]++
		}
	}
	if runs != 10 {
		t.Fatalf("shards made %d runs, want 10", runs)
	}
}

// Verifies: [shard-splits-seeds] (the decision and the partition)
// The shard comes from the environment only when Bazel shards (a total
// above 1 and a valid index), -dst.shard=off declines, and for any total
// the shards' seeds partition a sweep: each is one shard's, counts add up.
// Fails if has and count disagree, a seed belongs to no shard or two, or
// the environment is misread.
func TestShardFromTable(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	none := func(string) bool { return false }
	for _, c := range []struct {
		name string
		env  map[string]string
		mode string
		want shardSpec
	}{
		{"unset", nil, "auto", shardSpec{}},
		{"one shard", map[string]string{envTotalShards: "1", envShardIndex: "0"}, "auto", shardSpec{}},
		{"index out of range", map[string]string{envTotalShards: "4", envShardIndex: "4"}, "seeds", shardSpec{}},
		{"off", map[string]string{envTotalShards: "4", envShardIndex: "1"}, "off", shardSpec{}},
		{"on", map[string]string{envTotalShards: "4", envShardIndex: "1"}, "auto", shardSpec{1, 4}},
	} {
		if got, _ := shardFrom(env(c.env), none, c.mode); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	// every item is one shard's, for any total
	for total := 1; total <= 9; total++ {
		for n := 0; n <= 30; n++ {
			sum := 0
			for idx := range total {
				s := shardSpec{idx, total}
				c := 0
				for i := range n {
					if s.has(i) {
						c++
					}
				}
				if c != s.count(n) {
					t.Fatalf("count(%d) of %+v is %d, has says %d", n, s, s.count(n), c)
				}
				sum += c
			}
			if sum != n {
				t.Fatalf("%d shards hold %d of %d", total, sum, n)
			}
		}
	}
}

// Verifies: [sweep-honours-deadline]
// A sweep whose test deadline (TEST_TIMEOUT from the process start, or
// -test.timeout) is near stops starting seeds, returns what it ran with
// NotRun, and fails the test saying it was cut short: never a pass of the
// seeds asked for. With time to spare it runs them all and says nothing.
// Fails if the sweep ignores the deadline (all 40 run, no error), or a
// cut sweep passes.
func TestSweepHonoursDeadline(t *testing.T) {
	opts := bzOpts
	opts.Seeds = 40
	prev := procStart
	defer func() { procStart = prev }()
	t.Setenv(envTestTimeout, "100")

	procStart = time.Now().Add(-95 * time.Second) // 5s left, a 10s margin
	tb := &fakeTB{TB: t}
	rep := Run(tb, opts, bzQuiet)
	if rep.Runs == 0 || rep.Runs >= 40 || rep.NotRun != 40-rep.Runs {
		t.Fatalf("a cut sweep: Runs %d, NotRun %d of 40", rep.Runs, rep.NotRun)
	}
	if len(tb.errs) != 1 || !strings.Contains(tb.errs[0], "cut short") || !strings.Contains(tb.errs[0], "failure, not a pass") {
		t.Fatalf("a cut sweep must fail the test, saying so: %q", tb.errs)
	}

	procStart = time.Now() // 100s left
	tb = &fakeTB{TB: t}
	if rep := Run(tb, opts, bzQuiet); rep.Runs != 40 || rep.NotRun != 0 || len(tb.errs) != 0 {
		t.Fatalf("a sweep with time: Runs %d, NotRun %d, errors %q", rep.Runs, rep.NotRun, tb.errs)
	}
}

// Verifies: [sweep-honours-deadline] (the deadline and margin)
// The deadline is the earlier of t.Deadline and TEST_TIMEOUT from the
// start, and the sweep stops a tenth of the time early (at most half).
// Fails if the later one wins, a junk TEST_TIMEOUT gives a deadline, or
// the margin is wrong.
func TestDeadlineOf(t *testing.T) {
	start := time.Now()
	env := func(v string) func(string) string { return func(string) string { return v } }
	d, ok := deadlineOf(&fakeTB{TB: t}, env("30"), start)
	if !ok || d.Sub(start) != 30*time.Second {
		t.Fatalf("TEST_TIMEOUT=30: %v %v", d.Sub(start), ok)
	}
	if td, has := t.Deadline(); has { // go test's own -test.timeout: the earlier wins
		d, _ := deadlineOf(&fakeTB{TB: t}, env("1000000"), start)
		if !d.Equal(td) {
			t.Fatalf("t.Deadline %v should win over a distant TEST_TIMEOUT, got %v", td, d)
		}
	}
	if _, ok := deadlineOf(&fakeTB{TB: t}, env("x"), start); ok && !hasDeadline(t) {
		t.Fatal("a junk TEST_TIMEOUT gave a deadline")
	}
	w := 100 * time.Second
	if m := w - cutoffOf(start.Add(w), start).Sub(start); m != 10*time.Second {
		t.Fatalf("margin %v", m)
	}
	if m := time.Second - cutoffOf(start.Add(time.Second), start).Sub(start); m != 500*time.Millisecond {
		t.Fatalf("margin of a 1s window %v: at most half", m)
	}
}

func hasDeadline(t *testing.T) bool { _, ok := t.Deadline(); return ok }

// Verifies: [bundle-in-test-outputs]
// With TEST_UNDECLARED_OUTPUTS_DIR set and no -dst.bundle, a failing
// seed's bundle is written under it and the failure says it is kept in
// outputs.zip; -dst.bundle still wins. Fails if the bundle goes to the
// temp dir (it's gone when the Bazel test ends), or -dst.bundle is
// overridden.
func TestBundleInTestOutputs(t *testing.T) {
	out := t.TempDir()
	t.Setenv(envOutputsDir, out)
	prev := *flagBundle
	defer func() { *flagBundle = prev }()
	*flagBundle = ""
	tb := &fakeTB{TB: t}
	Run(tb, countingOpts, counting)
	if len(tb.errs) == 0 {
		t.Fatal("the sweep didn't fail")
	}
	m := regexp.MustCompile(`\nbundle: (\S+) \(dst explain`).FindStringSubmatch(tb.errs[0])
	if m == nil || !strings.HasPrefix(m[1], filepath.Join(out, "dst-bundles")+string(filepath.Separator)) {
		t.Fatalf("the bundle isn't under the outputs dir %s:\n%s", out, tb.errs[0])
	}
	if _, err := os.Stat(filepath.Join(m[1], "manifest.json")); err != nil {
		t.Fatalf("no bundle written: %v", err)
	}
	if !strings.Contains(tb.errs[0], "outputs.zip") {
		t.Fatalf("no note about outputs.zip:\n%s", tb.errs[0])
	}
	*flagBundle = t.TempDir()
	if d := bundleDir("TestX", 1, Path{Seed: 1}); !strings.HasPrefix(d, *flagBundle) {
		t.Fatalf("-dst.bundle overridden: %s", d)
	}
	t.Setenv(envOutputsDir, "")
	*flagBundle = ""
	if d := bundleDir("TestX", 1, Path{Seed: 1}); !strings.HasPrefix(d, os.TempDir()) {
		t.Fatalf("without Bazel: %s", d)
	}
}
