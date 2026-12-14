package dsttest

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// raceSwitchOpts sweeps 2 seeds of a run that notes whether it had race
// detection.
var raceSwitchOpts = Options{Seeds: 2, Parallel: 1, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}

func notesRace(h *Harness) {
	h.Note("race", sched.RaceSim())
	h.Go(func(w *dst.World) { w.Sleep(time.Millisecond) })
}

// raceNotes is a report's "race" notes, in seed order.
func raceNotes(rep Report) string {
	var out []string
	for _, r := range rep.Results {
		for _, n := range r.Notes {
			if n.Key == "race" {
				out = append(out, fmt.Sprint(n.Value))
			}
		}
	}
	return strings.Join(out, ",")
}

// TestRaceSwitchHelper sweeps raceSwitchOpts with Options.Race, without
// it (for -dst.race), in this process, and replays through Run, when run
// as a subprocess, printing whether each run had race detection.
func TestRaceSwitchHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "raceswitch" {
		t.Skip("subprocess helper for TestRaceSwitch")
	}
	if *flagSeed != 0 {
		o := raceSwitchOpts
		o.Race = true
		fmt.Printf("REPLAY %s\n", raceNotes(Run(t, o, notesRace)))
		return
	}
	o := raceSwitchOpts
	o.Race = true
	fmt.Printf("OPTION %s\n", raceNotes(Sweep(t, o, notesRace)))
	fmt.Printf("PLAIN %s\n", raceNotes(Sweep(t, raceSwitchOpts, notesRace)))
	o.inProcess = true
	fmt.Printf("INPROCESS %s\n", raceNotes(Sweep(t, o, notesRace)))
}

// Verifies: [race-switch]
// Fails if: in a -race build, a sweep with Options.Race (or any sweep
// with -dst.race) runs a seed without race detection, or a replay of one
// (-dst.seed) does, or a sweep without either runs one with it, or seeds
// run in the test's process get it without the line saying they don't;
// in a build without -race, a seed gets it or the line saying it is off
// is missing. (Hand-broken: without the workers' sched.RaceEnv, the
// sweeps with it on and the replay ran without it.)
func TestRaceSwitch(t *testing.T) {
	run := func(args ...string) string {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestRaceSwitchHelper$", "-test.v", "-dst.bundle=off"}, args...)...)
		cmd.Env = append(os.Environ(), "DSTTEST_HELPER=raceswitch")
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	line := func(out, what string) string {
		m := regexp.MustCompile(`(?m)^` + what + ` (.*)$`).FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no %s line in:\n%s", what, out)
		}
		return m[1]
	}
	on := fmt.Sprint(sched.RaceBuild)
	both := on + "," + on

	out := run()
	if got := line(out, "OPTION"); got != both {
		t.Errorf("a sweep with Options.Race: race detection %s, want %s (a -race build: %v)\n%s", got, both, sched.RaceBuild, out)
	}
	if got := line(out, "PLAIN"); got != "false,false" {
		t.Errorf("a sweep without Options.Race or -dst.race: race detection %s, want false,false\n%s", got, out)
	}
	if got := line(out, "INPROCESS"); got != "false,false" {
		t.Errorf("a sweep with Options.Race run in this process: race detection %s, want false,false\n%s", got, out)
	}
	inProc := strings.Contains(out, "race detection (Options.Race, -dst.race) is off for these seeds: it runs in worker processes, and they run in this one")
	noRace := strings.Contains(out, "race detection (Options.Race, -dst.race) is off: this test binary was built without -race")
	if sched.RaceBuild && (!inProc || noRace) || !sched.RaceBuild && (inProc || !noRace) {
		t.Errorf("the lines saying race detection is off: for seeds in this process %v, for a build without -race %v; want %v, %v\n%s", inProc, noRace, sched.RaceBuild, !sched.RaceBuild, out)
	}

	out = run("-dst.race")
	if got := line(out, "PLAIN"); got != both {
		t.Errorf("with -dst.race, a sweep without Options.Race: race detection %s, want %s\n%s", got, both, out)
	}

	out = run("-dst.seed=3")
	if got := line(out, "REPLAY"); got != on {
		t.Errorf("a replay (-dst.seed) of a test with Options.Race: race detection %s, want %s\n%s", got, on, out)
	}
}
