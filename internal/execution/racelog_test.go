package execution

import (
	"path/filepath"
	"strings"
	"testing"
)

// Verifies: [race-log-required]
// Fails if: a worker that race detection needs a log for (Spawn.RaceLog)
// starts without one when its directory can't be made (its races would
// go uncounted, silently), instead of the sweep failing with an error
// saying why.
func TestRaceLogRequired(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	e := Workers(Spawn{Test: "TestNothing", RaceLog: true}, 1, Budget{})
	err := e.Do([]Job{{ID: 1}}, func(Outcome) ([]Job, bool) { return nil, false })
	e.Close()
	if err == nil || !strings.Contains(err.Error(), "race log") {
		t.Errorf("a race-detection worker with no directory for its log: %v, want an error naming the race log", err)
	}
}
