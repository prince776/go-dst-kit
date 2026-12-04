package sched

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// heldStep runs the watchdog (limit wd) over a step that holds the baton,
// sampled as sm, with the process's CPU read from cpu. It returns the
// run's failure, or nil if there was none within wait.
func heldStep(t *testing.T, wd time.Duration, sm sample, cpu func() (time.Duration, bool), wait time.Duration) error {
	t.Helper()
	holderHook = func() sample { return sm }
	cpuNow = cpu
	defer func() { holderHook, cpuNow = nil, processCPU }()
	s := New(Options{Seed: 1, StallWarn: -1, Watchdog: wd})
	task := s.Spawn(s.NewMachine("m"), "held", func() {})
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { s.watch(stop); close(done) }()
	s.running.Store(task)
	s.stepGen.Store(2) // taken
	for end := time.Now().Add(wait); time.Now().Before(end) && s.Err() == nil; {
		time.Sleep(10 * time.Millisecond)
	}
	close(stop)
	<-done
	err := s.Err()
	s.running.Store(nil)
	s.Shutdown()
	return err
}

var (
	computing = sample{found: true, site: "example.com/app.spin (app.go:7)"}
	blockedSm = sample{found: true, blocked: true, what: "chan receive", site: "example.com/app.wait (app.go:9)"}
	inKit     = sample{found: true, kit: true, site: "github.com/prince776/go-dst-kit/device/simdisk.(*FS).Crash (simdisk.go:1516)"}
	// frozen: a reading that never moves (the process starved of CPU).
	frozen = func() (time.Duration, bool) { return time.Second, true }
	// none: no reading on this platform.
	none = func() (time.Duration, bool) { return 0, false }
)

// burning is a reading that moves with wall time (the holder spins).
func burning() func() (time.Duration, bool) {
	start := time.Now()
	return func() (time.Duration, bool) { return time.Since(start), true }
}

// heldFor is the held time a watchdog failure reports.
func heldFor(t *testing.T, err error) time.Duration {
	t.Helper()
	m := regexp.MustCompile(`kept running for (\S+) of real time`).FindStringSubmatch(err.Error())
	if m == nil {
		t.Fatalf("no held time in %v", err)
	}
	d, perr := time.ParseDuration(m[1])
	if perr != nil {
		t.Fatal(perr)
	}
	return d
}

// Verifies: [watchdog-counts-cpu]
// Fails if: a computing holder whose process used no CPU (starved) is
// failed before the backstop; a computing holder burning CPU, one blocked
// outside the World with no CPU used, or one on a platform with no CPU
// reading, isn't failed; the backstop doesn't fail a starved one, or
// fails it before backstop times the limit; or a failure doesn't say the
// CPU used. The CPU readings are the test's (cpuNow), not the machine's.
func TestWatchdogCountsCPU(t *testing.T) {
	const wd = 50 * time.Millisecond
	defer func(b int) { watchdogBackstop = b }(watchdogBackstop)
	watchdogBackstop = 1000 // out of reach: only the CPU rule decides

	if err := heldStep(t, wd, computing, frozen, 10*wd); err != nil {
		t.Errorf("a starved holder (no CPU used) failed at the limit: %v", err)
	}
	err := heldStep(t, wd, computing, burning(), 5*time.Second)
	if err == nil {
		t.Fatal("a holder burning CPU past the limit didn't fail")
	}
	if !strings.Contains(err.Error(), "of CPU in this process") || !strings.Contains(err.Error(), "looping forever?") {
		t.Errorf("a spinning holder's failure doesn't give its CPU or say it computes: %v", err)
	}
	if err := heldStep(t, wd, blockedSm, frozen, 5*time.Second); err == nil {
		t.Error("a holder blocked outside the World didn't fail without CPU used")
	}
	err = heldStep(t, wd, computing, none, 5*time.Second)
	if err == nil {
		t.Fatal("with no CPU reading, a holder past the limit didn't fail (wall time alone should)")
	}
	if !strings.Contains(err.Error(), "CPU not measured") {
		t.Errorf("with no CPU reading, the failure doesn't say so: %v", err)
	}

	watchdogBackstop = 4
	err = heldStep(t, wd, computing, frozen, 5*time.Second)
	if err == nil {
		t.Fatal("the backstop didn't fail a starved holder")
	}
	if held := heldFor(t, err); held < 4*wd {
		t.Errorf("the backstop failed a starved holder after %v, before 4 times the limit (%v)", held, 4*wd)
	}
}

// Verifies: [watchdog-race-scaled]
// Fails if: the default Watchdog isn't 10s times 5 in a -race build and
// 10s in a plain one, or a Watchdog the caller set is changed.
func TestWatchdogRaceScaled(t *testing.T) {
	want := 10 * time.Second
	if testRace {
		want *= 5
	}
	if got := New(Options{Seed: 1}).opts.Watchdog; got != want {
		t.Errorf("default Watchdog %v (race build: %v), want %v", got, testRace, want)
	}
	if got := New(Options{Seed: 1, Watchdog: 3 * time.Second}).opts.Watchdog; got != 3*time.Second {
		t.Errorf("a Watchdog of 3s became %v", got)
	}
}

// Verifies: [watchdog-names-kit-code]
// Fails if: a holder computing in go-dst-kit's own code fails without
// saying so and asking for a report, or one in the program's code is
// called the kit's; or the sample's kit flag is wrong for a device's
// frame, a program's, an example's or a kit test package's.
func TestWatchdogNamesKitCode(t *testing.T) {
	err := heldStep(t, 50*time.Millisecond, inKit, burning(), 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "go-dst-kit's own code") || !strings.Contains(err.Error(), "please report it") {
		t.Errorf("a holder in the kit's code: %v", err)
	}
	err = heldStep(t, 50*time.Millisecond, computing, burning(), 5*time.Second)
	if err == nil || strings.Contains(err.Error(), "go-dst-kit's own code") {
		t.Errorf("a holder in the program's code: %v", err)
	}
	task := frame{"github.com/prince776/go-dst-kit/internal/sched.(*Task).main", "sched.go:1"}
	for fn, kit := range map[string]bool{
		"github.com/prince776/go-dst-kit/device/simdisk.(*FS).Crash": true,
		"example.com/app.spin": false,
		"github.com/prince776/go-dst-kit/examples/mistakes/wal.(*Log).Append": false,
		"github.com/prince776/go-dst-kit/dsttest_test.TestX.func1":            false,
		"github.com/prince776/go-dst-kit/internal/injector.(*Loop).Run":       true,
	} {
		sm, ok := classify([]frame{{fn, "x.go:1"}, task})
		if !ok || sm.kit != kit {
			t.Errorf("%s: kit=%v (found %v), want %v", fn, sm.kit, ok, kit)
		}
	}
}
