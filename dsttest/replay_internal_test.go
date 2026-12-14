package dsttest

import "testing"

// Verifies: [replay-command]
// Fails if: the replay line leaves out the build tags, -v, the package
// or the path; names a subtest instead of its top-level test; or names
// the command-line-arguments pseudo-package; or, in this binary, the
// package isn't dsttest's; or, with the run's record carrying a
// detection flag (-dst.lockdep, -dst.lockdepmax=N, -dst.race), the line
// drops it (a lockorder seed's replay would pass without detection); or,
// for a run with race detection, the line asks for no -race build, or
// passes -race to the test binary.
func TestReplayCommand(t *testing.T) {
	p := Path{Seed: 42}
	// Exact strings, no detection flags recorded.
	for _, c := range []struct{ name, tags, pkg, want string }{
		{"TestStore/sub", "dstbugs,linux", "example.com/m/store",
			"go test -tags dstbugs,linux -run '^TestStore$' -v example.com/m/store -dst.seed=42 -dst.v"},
		{"TestStore", "", "example.com/m/store", "go test -run '^TestStore$' -v example.com/m/store -dst.seed=42 -dst.v"},
		{"TestStore", "", "command-line-arguments", "go test -run '^TestStore$' -v -dst.seed=42 -dst.v"},
	} {
		if got := replayLine(c.name, p, c.tags, c.pkg, nil); got != c.want {
			t.Errorf("replayLine(%q, %q, %q) = %q, want %q", c.name, c.tags, c.pkg, got, c.want)
		}
	}
	// With the record carrying detection flags, the line carries them:
	// the replay is a fresh process, and a lockorder seed replayed
	// without them passes.
	if got, want := replayLine("TestStore", p, "", "example.com/m/store", []string{"-dst.lockdep", "-dst.lockdepmax=8"}),
		"go test -run '^TestStore$' -v example.com/m/store -dst.seed=42 -dst.v -dst.lockdep -dst.lockdepmax=8"; got != want {
		t.Errorf("replayLine with detection = %q, want %q", got, want)
	}
	if got, want := replayCommand("TestX", p, nil), "-v github.com/prince776/go-dst-kit/dsttest -dst.seed=42"; !contains(got, want) {
		t.Errorf("replayCommand in this binary = %q, want it to contain %q", got, want)
	}
	// replayCommand appends what the run's record carries.
	if got := replayCommand("TestX", p, []string{"-dst.lockdep"}); !contains(got, "-dst.v -dst.lockdep") {
		t.Errorf("replayCommand with a recorded -dst.lockdep = %q, want it to carry -dst.lockdep", got)
	}
	// A run with race detection: its record carries "-race", a build
	// flag, which goes before the test's flags; -dst.race after -dst.v.
	if got, want := replayLine("TestStore", p, "dstbugs", "example.com/m/store", []string{"-race", "-dst.race"}),
		"go test -race -tags dstbugs -run '^TestStore$' -v example.com/m/store -dst.seed=42 -dst.v -dst.race"; got != want {
		t.Errorf("replayLine with race detection = %q, want %q", got, want)
	}
	if got := replayLine("TestStore", p, "", "example.com/m/store", []string{"-dst.race"}); contains(got, "-race ") {
		t.Errorf("replayLine for a run without race detection (-dst.race in a build without -race) = %q, want no -race build flag", got)
	}
}

// Verifies: [replay-command] (under Bazel)
// With TEST_TARGET set (Bazel sets it for every test) the replay line is
// a bazel test command: the target, --test_filter for the test, the
// path and -dst.v as --test_arg. Fails if it is a go test line (a
// package path Bazel can't run), or leaves out the target, the filter or
// the path, or a recorded detection flag as --test_arg, or rules_go's
// race setting for a run with race detection.
func TestBazelReplayCommand(t *testing.T) {
	t.Setenv(envTestTarget, "//store:store_test")
	got := replayCommand("TestStore/sub", Path{Seed: 42}, nil)
	want := "bazel test //store:store_test --test_filter='^TestStore$' --test_arg=-dst.seed=42 --test_arg=-dst.v --test_output=streamed --cache_test_results=no"
	if got != want {
		t.Errorf("replayCommand under Bazel = %q, want %q", got, want)
	}
	if got := replayCommand("TestStore/sub", Path{Seed: 42}, []string{"-dst.lockdep", "-dst.lockdepmax=8"}); !contains(got, "--test_arg=-dst.v --test_arg=-dst.lockdep --test_arg=-dst.lockdepmax=8 --test_output=streamed") {
		t.Errorf("replayCommand under Bazel with recorded detection flags = %q, want the flags as --test_arg after -dst.v", got)
	}
	if got, want := replayCommand("TestStore", Path{Seed: 42}, []string{"-race", "-dst.race"}),
		"bazel test //store:store_test --@io_bazel_rules_go//go/config:race --test_filter='^TestStore$' --test_arg=-dst.seed=42 --test_arg=-dst.v --test_arg=-dst.race --test_output=streamed --cache_test_results=no"; got != want {
		t.Errorf("replayCommand under Bazel with race detection = %q, want %q", got, want)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
