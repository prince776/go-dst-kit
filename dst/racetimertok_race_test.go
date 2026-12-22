//go:build race

package dst_test

// A timer's arming token per arming ([race-timer-token-per-arm], REVIEW-A
// N2): a timer fires (its AfterFunc callback spawned, or its value
// delivered to a parked receiver) while the callback's or receiver's
// machine is paused, and another goroutine B resets the timer before they
// run. In Go the fired timer's run acquired the arming already, so the
// callback (receiver) is ordered after the arming goroutine A, and not
// after B. Each case runs in a child process with race detection on;
// each has a plain-Go reference under plain -race.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

type tokState struct{ x, y int }

// tokCase: afterFunc (else a channel receive); racy reads y (B's write
// after the fire), else x (A's write before its arming).
type tokCase struct {
	name      string
	afterFunc bool
	racy      bool
}

var tokCases = []tokCase{
	{"afterfunc-arming-safe", true, false},
	{"afterfunc-reset-after-fire-racy", true, true},
	{"chan-arming-safe", false, false},
	{"chan-reset-after-fire-racy", false, true},
}

func (c tokCase) read(st *tokState) {
	if c.racy {
		_ = st.y
	} else {
		_ = st.x
	}
}

func (c tokCase) sim(seed uint64) error {
	st := &tokState{}
	sim := simworld.New(simworld.Options{Seed: seed})
	m2 := sim.Machine("m2")
	r := sim.RunOn(sim.Machine("test"), func(w *dst.World) {
		var tm *dst.Timer
		if c.afterFunc {
			tm = m2.World.AfterFunc(time.Hour, func() { c.read(st) })
		} else {
			tm = m2.World.NewTimer(time.Hour)
			m2.World.Go(func() { tm.C.Recv(); c.read(st) })
		}
		m2.World.Go(func() { st.x = 1; tm.Reset(time.Millisecond) }) // A: the arming
		w.Sleep(500 * time.Microsecond)
		sim.S.Pause(m2.M)
		w.Sleep(time.Millisecond) // the timer fired at 1ms: its callback or receiver waits, paused
		st.y = 1                  // B, unordered with A
		tm.Reset(time.Hour)
		sim.S.Resume(m2.M)
		w.Sleep(2 * time.Millisecond)
	})
	sim.Release()
	return r.Err
}

// plain is the plain-Go reference: rounds until one in which the timer
// fired, and its value was received, before B's reset. On a stalled
// machine the sleep can end first; B's Reset then says the timer was
// still active, and waiting for it would take its hour.
func (c tokCase) plain() {
	for !c.plainRound() {
	}
}

func (c tokCase) plainRound() bool {
	st := &tokState{}
	var wg sync.WaitGroup
	wg.Add(1)
	var tm *time.Timer
	if c.afterFunc {
		tm = time.AfterFunc(time.Hour, func() { c.read(st); wg.Done() })
	} else {
		tm = time.NewTimer(time.Hour)
		go func() { <-tm.C; c.read(st); wg.Done() }()
	}
	go func() { st.x = 1; tm.Reset(time.Millisecond) }()
	time.Sleep(3 * time.Millisecond)
	st.y = 1
	if tm.Reset(time.Hour) {
		return false // not fired yet: another round, with its own state
	}
	wg.Wait()
	return true
}

const timerTokEnv = "DST_RACETIMERTOK"

// Verifies: [race-timer-token-per-arm]
// Fails if: with race detection on, a fired timer's callback or receiver,
// not yet run when another goroutine resets the timer, is ordered after
// the resetter (its write after the fire unreported) or not after the
// arming goroutine (its write before arming reported), in any seed; or a
// plain-Go reference under plain -race disagrees. (Hand-broken: the
// timer's address as its one token for every arming -> the channel cases
// wrong in 3 of 3 seeds, the AfterFunc cases in 2 of 3.)
func TestRaceTimerTokenPerArm(t *testing.T) {
	if spec := os.Getenv(timerTokEnv); spec != "" {
		name, rest, _ := strings.Cut(spec, "@")
		mode, seedStr, _ := strings.Cut(rest, "@")
		var seed uint64
		fmt.Sscan(seedStr, &seed)
		for _, c := range tokCases {
			if c.name != name {
				continue
			}
			if mode == "plain" {
				c.plain()
				return
			}
			if err := c.sim(seed); err != nil {
				fmt.Printf("TIMERTOK-ERR %v\n", err)
			}
			return
		}
		fmt.Printf("TIMERTOK-ERR no case %q\n", name)
		return
	}
	dir := t.TempDir()
	run := func(c tokCase, mode string, seed uint64) int {
		logBase := filepath.Join(dir, fmt.Sprintf("%s-%s-%d", c.name, mode, seed))
		cmd := exec.Command(os.Args[0], "-test.run=^TestRaceTimerTokenPerArm$", "-test.count=1", "-test.timeout=5m")
		cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%s@%s@%d", timerTokEnv, c.name, mode, seed),
			"GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
		if mode == "sim" {
			cmd.Env = append(cmd.Env, sched.RaceEnv+"=1")
		}
		out, _ := cmd.CombinedOutput()
		if o := string(out); strings.Contains(o, "TIMERTOK-ERR") || strings.Contains(o, "panic: test timed out") { // a plain one hung once, in CI: its stacks say where
			t.Fatalf("%s %s seed %d: %s", c.name, mode, seed, out)
		}
		n := 0
		for _, r := range readRaceLogs(t, logBase) {
			a, b, _ := strings.Cut(r.key, "  vs  ")
			if strings.Contains(a, " racetimertok_race_test.go:") && strings.Contains(b, " racetimertok_race_test.go:") {
				n++
			}
		}
		return n
	}
	for _, c := range tokCases {
		if n := run(c, "plain", 1); (n > 0) != c.racy {
			if n = run(c, "plain", 1); (n > 0) != c.racy { // the detector's own noise: once more
				t.Errorf("%s: plain Go under -race reports %d races, want racy=%v", c.name, n, c.racy)
			}
		}
		reported := 0
		seeds := raceSeeds()
		for _, seed := range seeds {
			if run(c, "sim", seed) > 0 {
				reported++
			}
		}
		if c.racy && reported != len(seeds) || !c.racy && reported != 0 {
			t.Errorf("%s (racy=%v): reported in %d of %d seeds", c.name, c.racy, reported, len(seeds))
		}
	}
}
