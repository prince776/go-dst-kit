package execution

import (
	"fmt"
	"strings"
	"testing"
)

// fakeT is a test by another name, that keeps its failure.
type fakeT struct {
	name   string
	failed string
}

func (f *fakeT) Helper()                           {}
func (f *fakeT) Name() string                      { return f.name }
func (f *fakeT) Fatalf(format string, args ...any) { f.failed = fmt.Sprintf(format, args...) }

// TestIsolatedSkips is the test that skips, for TestIsolateNeedsThePass.
func TestIsolatedSkips(t *testing.T) {
	t.Skip("skips, as a test whose precondition is missing would")
}

// Isolate passes its caller only when the test itself passed in the
// process it started. Fails if a child process that exits 0 without
// running the test (no test of that name), or whose test skipped, is
// taken for a pass; or, the positive case, a test that passes in its own
// process fails.
func TestIsolateNeedsThePass(t *testing.T) {
	if !Isolate(t) {
		return // the isolated run of this test: it passes
	}
	none := &fakeT{name: "TestNoSuchTestAnywhere"}
	if !Isolate(none) || !strings.Contains(none.failed, "without passing") {
		t.Errorf("a process that matched no test: Isolate failed with %q, want it to say the test didn't pass", none.failed)
	}
	skips := &fakeT{name: "TestIsolatedSkips"}
	if !Isolate(skips) || !strings.Contains(skips.failed, "without passing") {
		t.Errorf("a test that skipped in its own process: Isolate failed with %q, want it to say the test didn't pass", skips.failed)
	}
	for out, want := range map[string]bool{
		"=== RUN   TestX\n--- PASS: TestX (0.01s)\nPASS\n":       true,
		"testing: warning: no tests to run\nPASS\n":              false,
		"=== RUN   TestX\n--- SKIP: TestX (0.00s)\nPASS\n":       false,
		"=== RUN   TestXY\n--- PASS: TestXY (0.00s)\nPASS\n":     false,
		"=== RUN   TestX\n    --- PASS: TestX/sub (0.00s)\nok\n": false,
	} {
		if got := passed([]byte(out), "TestX"); got != want {
			t.Errorf("passed(%q) = %v, want %v", out, got, want)
		}
	}
}
