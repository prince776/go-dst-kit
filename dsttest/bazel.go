package dsttest

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// What Bazel tells a test (the test encyclopedia,
// https://bazel.build/reference/test-encyclopedia), and what dsttest does
// with it:
//
//   - TEST_TOTAL_SHARDS and TEST_SHARD_INDEX: the runner is launched once
//     per shard and "uses the index and total to pick which tests to
//     run". Run slices its seeds the same way ([shard-splits-seeds]).
//   - TEST_SHARD_STATUS_FILE: a runner that supports sharding must create
//     or touch it, or Bazel fails the sharded test. rules_go's generated
//     test main does (and shards by test function); a Run that slices
//     seeds touches it too.
//   - TEST_UNDECLARED_OUTPUTS_DIR: files written there are kept, zipped
//     into outputs.zip beside the test log (with --zip_undeclared_test_outputs;
//     else left in test.outputs/); anything else in the sandbox is gone ([bundle-in-test-outputs]).
//   - TEST_TIMEOUT: "the test timeout in seconds", for the whole target;
//     past it Bazel sends SIGTERM, and kills 15 seconds later
//     (tools/test/test-setup.sh). A runner killed that way reports
//     nothing, so a sweep stops starting seeds in time to say what it
//     ran ([sweep-honours-deadline]).

var flagShard = flag.String("dst.shard", "auto", `how Run splits its seeds across Bazel test shards (TEST_TOTAL_SHARDS, TEST_SHARD_INDEX): "auto" splits them unless the test runner has already sharded by test function (TEST_SHARD_STATUS_FILE exists), "seeds" always splits, "off" never does`)

const (
	envTotalShards = "TEST_TOTAL_SHARDS"
	envShardIndex  = "TEST_SHARD_INDEX"
	envShardStatus = "TEST_SHARD_STATUS_FILE"
	envOutputsDir  = "TEST_UNDECLARED_OUTPUTS_DIR"
	envTestTimeout = "TEST_TIMEOUT"
	envTestTarget  = "TEST_TARGET"
)

// shardSpec is this process's slice of a sweep: the seeds (or runs) whose
// number n from the first has n%Total == Index. The zero value is the
// whole sweep.
type shardSpec struct{ Index, Total int }

func (s shardSpec) on() bool { return s.Total > 1 }

// has reports whether the n'th seed of a sweep (counted from its first)
// is this shard's.
func (s shardSpec) has(n int) bool { return !s.on() || n%s.Total == s.Index }

// count is how many of n items (numbered from 0) are this shard's.
func (s shardSpec) count(n int) int {
	if !s.on() {
		return n
	}
	c := n / s.Total
	if s.Index < n%s.Total {
		c++
	}
	return c
}

func (s shardSpec) String() string {
	if !s.on() {
		return ""
	}
	return fmt.Sprintf("shard %d of %d", s.Index, s.Total)
}

// shardFrom decides the shard from the environment: getenv reads it,
// exists says whether a file does, mode is -dst.shard. why is a line for
// the test's log when sharding is on, or when it is off for a reason the
// user should know ("" when Bazel isn't sharding).
//
// rules_go's test main shards by test function and touches the status
// file before any test starts; a Run in a test it did not drop is then in
// this process alone, and slicing its seeds too would run 1/Total of
// them with no other shard to run the rest. So "auto" leaves a sweep
// whole when the file is already there. Bazel itself never creates it
// (test-setup.sh makes its directory only).
func shardFrom(getenv func(string) string, exists func(string) bool, mode string) (s shardSpec, why string) {
	totalS := getenv(envTotalShards)
	if totalS == "" {
		return shardSpec{}, ""
	}
	total, err := strconv.Atoi(totalS)
	if err != nil || total <= 1 {
		return shardSpec{}, ""
	}
	idx, err := strconv.Atoi(getenv(envShardIndex))
	if err != nil || idx < 0 || idx >= total {
		return shardSpec{}, fmt.Sprintf("dsttest: %s=%s but %s=%q is not a shard index: running every seed", envTotalShards, totalS, envShardIndex, getenv(envShardIndex))
	}
	status := getenv(envShardStatus)
	switch mode {
	case "off":
		return shardSpec{}, fmt.Sprintf("dsttest: -dst.shard=off: running every seed in shard %d of %d", idx, total)
	case "seeds":
	default: // auto
		if status != "" && exists(status) {
			return shardSpec{}, fmt.Sprintf("dsttest: shard %d of %d: the test runner already sharded by test function (%s exists), so this Run keeps all its seeds; -dst.shard=seeds splits them across shards instead", idx, total, envShardStatus)
		}
	}
	return shardSpec{idx, total}, fmt.Sprintf("dsttest: this is %s of Bazel's test shards: Run takes seeds whose offset from the first is %d mod %d (replay any with -dst.seed=N: it ignores shards)", shardSpec{idx, total}, idx, total)
}

var (
	shardOnce sync.Once
	shardSel  shardSpec
	shardWhy  string
)

// processShard is the process's shard, decided once at the first Run (the
// status file is looked at then, not at init: rules_go's main touches it
// after init, before the tests), touching TEST_SHARD_STATUS_FILE when it
// slices.
func processShard() (shardSpec, string) {
	shardOnce.Do(func() {
		shardSel, shardWhy = decideShard(*flagShard, os.Getenv)
	})
	return shardSel, shardWhy
}

func decideShard(mode string, getenv func(string) string) (shardSpec, string) {
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	s, why := shardFrom(getenv, exists, mode)
	if s.on() {
		if f := getenv(envShardStatus); f != "" {
			if err := touch(f); err != nil {
				why += fmt.Sprintf("\ndsttest: touching %s: %v (Bazel fails a sharded test whose runner doesn't)", envShardStatus, err)
			}
		}
	}
	return s, why
}

// touch creates path if need be and sets its modification time to now.
func touch(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(path, now, now)
}

// procStart is when this process began (about), the start of TEST_TIMEOUT's
// clock.
var procStart = time.Now()

// deadlineOf is when the test's time runs out: the earlier of the testing
// package's (-test.timeout, through t.Deadline) and Bazel's TEST_TIMEOUT
// seconds from start; ok is false with neither.
func deadlineOf(t testing.TB, getenv func(string) string, start time.Time) (d time.Time, ok bool) {
	if tt, is := realTB(t).(interface{ Deadline() (time.Time, bool) }); is {
		d, ok = tt.Deadline()
	}
	if s := getenv(envTestTimeout); s != "" {
		if secs, err := strconv.ParseFloat(s, 64); err == nil && secs > 0 {
			if b := start.Add(time.Duration(secs * float64(time.Second))); !ok || b.Before(d) {
				d, ok = b, true
			}
		}
	}
	return d, ok
}

// cutoffOf is when a sweep stops starting seeds for the deadline d: a
// margin before it, a tenth of the time the process has (1s to 30s, and
// at most half), for the seeds in flight, the failing seed's bundle and
// the report. Bazel's SIGKILL comes 15 seconds after its SIGTERM at d,
// but a go test binary dies at the SIGTERM.
func cutoffOf(d, start time.Time) time.Time {
	window := d.Sub(start)
	margin := min(max(window/10, time.Second), 30*time.Second, window/2)
	return d.Add(-margin)
}

// cutNote is the failure a sweep reports when it stopped for the
// deadline: it must not read as a pass of the seeds asked for.
func cutNote(ran, asked int, first uint64, d time.Time) string {
	firstNot := ""
	if first != 0 {
		firstNot = fmt.Sprintf(", the first not run is %d", first)
	}
	return fmt.Sprintf("dsttest: the sweep was cut short by the test's deadline (%s: -test.timeout or Bazel's TEST_TIMEOUT): ran %d of %d seeds%s. The seeds not run were never tested, so this is a failure, not a pass. Raise the timeout, give the test fewer seeds (-dst.seeds) or more shards", d.Format(time.RFC3339), ran, asked, firstNot)
}

// outputsDir is Bazel's directory for files a test wants kept, or "".
func outputsDir() string { return os.Getenv(envOutputsDir) }

// bundleNote tells where Bazel keeps the bundle in dir: written under
// TEST_UNDECLARED_OUTPUTS_DIR, it is in the test's outputs when the test
// ends (zipped with --zip_undeclared_test_outputs), and dir, a sandbox
// path, is gone.
func bundleNote(dir string) string {
	out := outputsDir()
	if out == "" {
		return ""
	}
	rel, err := filepath.Rel(out, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	return fmt.Sprintf("\n  this path is in Bazel's sandbox; the bundle is kept at bazel-testlogs/<target>/test.outputs/%s (in test.outputs/outputs.zip with --zip_undeclared_test_outputs): dst explain it there", filepath.ToSlash(rel))
}
