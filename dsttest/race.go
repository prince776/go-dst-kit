package dsttest

import (
	"testing"

	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Race detection's switch (Options.Race, -dst.race). It is a process's:
// the runs of a worker process started with sched.RaceEnv set have it on
// (sched.RaceSim), so a test with it on runs its seeds, and its replay,
// in workers started so.

// raceAsked reports whether o (or -dst.race) asks for race detection.
func raceAsked(o Options) bool { return o.Race || *flagRace }

// raceInWorkers reports whether o's runs in worker processes have race
// detection: asked for, in a -race build.
func raceInWorkers(o Options) bool { return raceAsked(o) && sched.RaceBuild }

// raceNote logs, in the test's process, why race detection a test asked
// for is off: a build without -race, or seeds that run in this process
// (inProcess, naming why).
func raceNote(t testing.TB, o Options, inProcess string) {
	t.Helper()
	if !raceAsked(o) || execution.IsWorker() {
		return
	}
	switch {
	case !sched.RaceBuild:
		t.Logf("dsttest: race detection (Options.Race, -dst.race) is off: this test binary was built without -race (go test -race turns it on)")
	case inProcess != "":
		t.Logf("dsttest: race detection (Options.Race, -dst.race) is off for these seeds: it runs in worker processes, and they run in this one (%s)", inProcess)
	}
}
