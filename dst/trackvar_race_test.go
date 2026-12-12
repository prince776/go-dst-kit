//go:build race

package dst

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Verifies: [race-wrapper-path]
// The generated variant tests (trackvar_test.go: membership parity over
// every mask, forwarding with tracking on and off) run again in a child
// with race detection on, where every wrapper takes the race path: the
// four combinations of tracking and race detection, every variant.
// Fails if: the child fails any of them (a variant whose race path
// misses its device-call marker, calls the inner twice, or breaks
// tracking), or it didn't run them with race detection on.
func TestTrackVarRaceOn(t *testing.T) {
	if os.Getenv(trackVarRaceChild) != "" {
		t.Skip("the child runs the variant tests themselves")
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTrackVar(Parity|ParityCanFail|Forward)$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), trackVarRaceChild+"=1", sched.RaceEnv+"=1",
		"GORACE=log_path="+filepath.Join(dir, "race")+" halt_on_error=0 exitcode=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the variant tests with race detection on: %v\n%s", err, out)
	}
	s := string(out)
	for _, name := range []string{"TestTrackVarParity", "TestTrackVarForward"} {
		if !strings.Contains(s, "--- PASS: "+name+" ") {
			t.Errorf("the child didn't pass %s:\n%s", name, s)
		}
	}
	if !strings.Contains(s, "--- PASS: TestTrackVarForward/file7/tracked=true") {
		t.Errorf("the child didn't run the forward test over every mask with tracking on:\n%s", s)
	}
}
