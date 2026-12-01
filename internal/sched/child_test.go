package sched_test

import (
	"os"
	"os/exec"
	"testing"
)

// inChild runs the calling test alone in a child process of the test
// binary, and reports true (the caller returns); in that child it reports
// false, and the test runs its body. For tests whose thousands of runs
// leave tens of thousands of goroutines parked for good ([nothing-leaks]):
// in a process of their own, the memory those hold and the time they add
// to the stall watcher's goroutine profiles don't reach the other tests.
func inChild(t *testing.T) bool {
	t.Helper()
	if os.Getenv("SCHED_TEST_CHILD") == t.Name() {
		return false
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "SCHED_TEST_CHILD="+t.Name())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s in a child process: %v\n%s", t.Name(), err, out)
	}
	return true
}
