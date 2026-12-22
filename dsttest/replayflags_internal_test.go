package dsttest

import (
	"flag"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

var flagReplayHelperBug = flag.String("replayhelper.bug", "", "read only by TestReplayLineHelper, a flag of a test's own")

const replayHelperEnv = "REPLAYHELPER_MODE" // no DST_ prefix: a test's own

// TestReplayLineHelper is the sweep TestReplayLineRunsAsPrinted prints a
// replay line from: seed 3 fails only with -short, the test's own flag and
// variable, and then only under -dst.strict.
//
// Verifies: [replay-command] (the sweep the line is printed from)
// Fails if: run with all of them, seed 3 passes (the test of the line
// then finds no line).
func TestReplayLineHelper(t *testing.T) {
	mode := os.Getenv(replayHelperEnv)
	if mode == "" {
		t.Skip("run by TestReplayLineRunsAsPrinted")
	}
	Run(t, Options{Seeds: 4, StallWarn: 30 * time.Millisecond, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}, func(h *Harness) {
		h.Go(func(w *dst.World) {
			if h.Seed() == 3 && testing.Short() && *flagReplayHelperBug == "a b's" && mode == "on" {
				time.Sleep(200 * time.Millisecond) // outside the World
			}
		})
	})
}

// Verifies: [replay-command], [bundle-names-env]
// Fails if: the replay line a failing sweep prints, run by a shell as it
// is printed, doesn't fail the same seed the same way (it leaves out
// -dst.strict, -short or the test's own flag, or overwrites the variable
// the test reads); or, the variable unset, runs at all.
func TestReplayLineRunsAsPrinted(t *testing.T) {
	needWorkers(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command to run the line with")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestReplayLineHelper$", "-test.count=1", "-test.short",
		"-dst.strict", "-dst.bundle=off", "-replayhelper.bug=a b's")
	cmd.Env = append(os.Environ(), replayHelperEnv+"=on")
	out, _ := cmd.CombinedOutput()
	line := regexp.MustCompile(`(?m)^\s*replay: (.*)$`).FindStringSubmatch(string(out))
	if line == nil || !strings.Contains(string(out), "seed 3 failed") {
		t.Fatalf("the sweep didn't fail seed 3 with a replay line:\n%s", out)
	}
	replay := func(env []string) (string, error) {
		c := exec.Command("sh", "-c", line[1])
		c.Env = env
		out, err := c.CombinedOutput()
		return string(out), err
	}
	trace := regexp.MustCompile(`trace: [0-9a-f]{16}`)
	got, err := replay(cmd.Env)
	if err == nil || !strings.Contains(got, "seed 3: ") || trace.FindString(got) != trace.FindString(string(out)) {
		t.Fatalf("as printed, the line doesn't fail the same way:\n%s\n%s\nthe sweep:\n%s", line[1], got, out)
	}
	unset := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, replayHelperEnv+"=") })
	if got, err := replay(unset); err == nil || strings.Contains(got, "=== RUN") {
		t.Fatalf("without %s the line ran:\n%s\n%s", replayHelperEnv, line[1], got)
	}
}

// Verifies: [replay-command] (every -dst flag)
// Fails if: a -dst flag is added that is neither carried into replay
// lines nor listed here as one that can't change a replayed run's outcome.
func TestEveryDSTFlagIsClassified(t *testing.T) {
	// Which run, how many, where the output goes, or a tool's own.
	no := map[string]bool{}
	for _, n := range strings.Fields("seed path run v seeds first keepgoing parallel inprocess json bundle shard corpus save explore exploreby why at athash breakat momentsfrom from budget") {
		no["dst."+n] = true
	}
	flag.VisitAll(func(f *flag.Flag) {
		if !strings.HasPrefix(f.Name, "dst.") || no[f.Name] {
			return
		}
		prev := f.Value.String()
		defer f.Value.Set(prev)
		v := "true"
		if f.Value.Set(v) != nil || f.Value.String() != v {
			v = "7"
			f.Value.Set(v)
		}
		if d := detectionFlags(false); !slices.ContainsFunc(d, func(x string) bool { return x == "-"+f.Name || x == "-"+f.Name+"="+v }) {
			t.Errorf("-%s is set and not in a replay line (%v): carry it (detectionFlags), or list it as changing nothing", f.Name, d)
		}
	})
}
