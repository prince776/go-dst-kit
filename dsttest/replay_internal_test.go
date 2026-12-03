package dsttest

import "testing"

// Verifies: [replay-command]
// Fails if: the replay line leaves out the build tags, -v, the package
// or the path; names a subtest instead of its top-level test; or names
// the command-line-arguments pseudo-package; or, in this binary, the
// package isn't dsttest's.
func TestReplayCommand(t *testing.T) {
	p := Path{Seed: 42}
	for _, c := range []struct{ name, tags, pkg, want string }{
		{"TestStore/sub", "dstbugs,linux", "example.com/m/store",
			"go test -tags dstbugs,linux -run '^TestStore$' -v example.com/m/store -dst.seed=42 -dst.v"},
		{"TestStore", "", "example.com/m/store", "go test -run '^TestStore$' -v example.com/m/store -dst.seed=42 -dst.v"},
		{"TestStore", "", "command-line-arguments", "go test -run '^TestStore$' -v -dst.seed=42 -dst.v"},
	} {
		if got := replayLine(c.name, p, c.tags, c.pkg); got != c.want {
			t.Errorf("replayLine(%q, %q, %q) = %q, want %q", c.name, c.tags, c.pkg, got, c.want)
		}
	}
	if got, want := replayCommand("TestX", p), "-v github.com/prince776/go-dst-kit/dsttest -dst.seed=42"; !contains(got, want) {
		t.Errorf("replayCommand in this binary = %q, want it to contain %q", got, want)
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
