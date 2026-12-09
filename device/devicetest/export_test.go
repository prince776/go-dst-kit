package devicetest

import "testing"

// InProcessForTest makes the simulated suites (FS, Net, NetLifecycle) run
// their sweeps in the calling test's process instead of worker processes,
// for the kit's own tests, which chain a sweep per check: a worker process
// per seed of each check would spend more starting (about a second under
// -race) than running, and the checks hold a device to the same contracts
// either way ([exec-same]). The suite as shipped keeps its sweeps in worker
// processes. It returns the restore, for the test's Cleanup.
func InProcessForTest(t *testing.T) {
	t.Helper()
	inProcessForTest = true
	t.Cleanup(func() { inProcessForTest = false })
}
