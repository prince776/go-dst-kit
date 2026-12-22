package dsttest_test

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// twoRare fails only when a rare event A (1 in 100 runs) happens and,
// later, a second event (1 in 10) follows it: a sweep needs about 1,000
// seeds per failure; forking from where A happened, about 10 runs.
func twoRare(h *dsttest.Harness) {
	h.Go(func(w *dst.World) {
		a := false
		for round := range 120 {
			switch round {
			case 10:
				h.Mark("started")
				if w.Rand().IntN(100) == 0 {
					a = true
					h.Mark("A happened")
				}
			case 100:
				if a && w.Rand().IntN(10) == 0 {
					h.Fail(errors.New("A, then B"))
				}
			}
			w.Rand().Uint64() // the run's other randomness
			w.Sleep(time.Millisecond)
		}
	})
}

// twoRareUnmarked is twoRare with no markers: the rare event only changes
// where the goroutine waits (another line, so other interleaving pairs).
func twoRareUnmarked(h *dsttest.Harness) {
	h.Go(func(w *dst.World) {
		a := false
		for round := range 120 {
			switch round {
			case 10:
				a = w.Rand().IntN(100) == 0
			case 100:
				if a && w.Rand().IntN(10) == 0 {
					h.Fail(errors.New("A, then B"))
				}
			}
			w.Rand().Uint64()
			if a {
				w.Sleep(time.Millisecond) // after A: a site no run without A has
			} else {
				w.Sleep(time.Millisecond)
			}
		}
	})
}

// ExactTime: these tests count the runs explorations of tiny planted
// programs take, against orders alone.
var exploreOpts = dsttest.Options{ExactTime: true, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}

// toFirstFailure is how many runs each of 8 explorations (or sweeps, with
// by "sweep") of up to 3000 runs took to its first failure, from first
// seeds 1, 5001, ...; 3000 when it found none. With the failures, for
// their checks.
// firsts8 is how many explorations toFirstFailure runs: 8, or 4 under
// -short.
func firsts8() int { return shortOr(4, 8) }

func toFirstFailure(t testing.TB, o dsttest.Options, by string, setup func(*dsttest.Harness)) (total int, firsts []dsttest.Result) {
	o.KeepGoing = false
	// In-process: these are statistics of the search (8 explorations or
	// sweeps a call, up to 32 a test, most stopping within a few hundred
	// runs), not of where runs execute; a worker process for each would
	// spend more starting (under -race, about a second an exploration)
	// than running. [exec-same] covers the workers.
	o = dsttest.InProcessForTest(o)
	for k := range uint64(firsts8()) {
		o.FirstSeed = 1 + 4000*k
		var rep dsttest.Report
		if by == "sweep" {
			o.Seeds = 3000
			rep = dsttest.Sweep(t, o, setup)
		} else {
			o.Explore.Runs, o.Explore.By = 3000, strings.Split(by, ",")
			rep = dsttest.Explore(t, o, setup)
		}
		if len(rep.Failed) == 0 {
			total += 3000
			continue
		}
		total += rep.Runs
		firsts = append(firsts, rep.Failed[0])
	}
	return total, firsts
}

// Explore forks from a rare marker and finds a bug that needs a second
// event after it in far fewer runs than a sweep (the expected first find:
// about 1000 runs for a sweep), by markers alone and by every signal: 8
// explorations take under half the runs 8 sweeps do (about a third).
// Fails if they don't, if fewer than half the first failures are forks
// (the rest are fresh runs failing by chance), if, by markers, a fork's
// failure isn't from the rare marker, or if a failing path doesn't replay.
func TestExploreFindsWhatASweepMisses(t *testing.T) {
	o := exploreOpts
	sweep, _ := toFirstFailure(t, o, "sweep", twoRare)
	// Every exploration first, then the checks (see dsttest's "Worker processes").
	bys := []string{"markers", ""}
	runsBy, firstsBy := make([]int, len(bys)), make([][]dsttest.Result, len(bys))
	for i, by := range bys {
		runsBy[i], firstsBy[i] = toFirstFailure(t, o, by, twoRare)
	}
	for i, by := range bys {
		runs, firsts := runsBy[i], firstsBy[i]
		t.Logf("exploration by %q: %d runs to %d first failures; sweeps: %d", by, runs, firsts8(), sweep)
		if 2*runs > sweep {
			t.Fatalf("exploration by %q took %d runs to %d first failures, the sweeps %d: want under half", by, runs, firsts8(), sweep)
		}
		forks := 0
		for _, f := range firsts {
			if len(f.Path.Forks) == 0 {
				continue // a fresh run can fail on its own
			}
			forks++
			if by == "markers" && f.Path.Forks[len(f.Path.Forks)-1].Marker != "A happened" {
				t.Errorf("the failure %v wasn't a fork from the rare marker", f.Path)
			}
		}
		if 2*forks < len(firsts) {
			t.Errorf("by %q: %d of %d first failures are forks, want most", by, forks, len(firsts))
		}
		// A failing path replays on its own.
		if r := dsttest.RunPath(firsts[0].Path, o, twoRare, nil); r.Err == nil {
			t.Errorf("by %q: path %v passed on replay", by, firsts[0].Path)
		}
	}
}

// With no marker to steer by, interleaving pairs still find the rare
// state (it waits at a line other runs don't) and the bug after it several
// times more often than a sweep, and than exploring by markers (which,
// with none, is a sweep): expected about 10 failing runs against 1. Fails
// if they don't, or if a failing path doesn't replay.
func TestExploreByPairsNeedsNoMarkers(t *testing.T) {
	// In-process: a statistic of the search (three sweeps of 1000 runs), as
	// toFirstFailure's are; a worker process per seed would spend more
	// starting than running. [exec-same] covers the workers.
	o := dsttest.InProcessForTest(exploreOpts)
	o.Seeds, o.Explore.Runs, o.KeepGoing = 1000, 1000, true
	sw := dsttest.Sweep(t, o, twoRareUnmarked)
	o.Explore.By = []string{"markers"}
	byMarkers := dsttest.Explore(t, o, twoRareUnmarked)
	o.Explore.By = []string{"pairs"}
	byPairs := dsttest.Explore(t, o, twoRareUnmarked)
	t.Logf("failing runs: by pairs %d, by markers %d, sweep %d", len(byPairs.Failed), len(byMarkers.Failed), len(sw.Failed))
	if n := len(byPairs.Failed); n < 3 || n < 3*len(sw.Failed) || n < 3*len(byMarkers.Failed) {
		t.Fatalf("by pairs %d failing runs, by markers %d, sweep %d: want several times more by pairs",
			n, len(byMarkers.Failed), len(sw.Failed))
	}
	f := byPairs.Failed[0]
	if len(f.Path.Forks) == 0 || f.Path.Forks[len(f.Path.Forks)-1].Step == 0 {
		t.Errorf("the failure %v isn't a fork at a step", f.Path)
	}
	if r := dsttest.RunPath(f.Path, o, twoRareUnmarked, nil); r.Err == nil {
		t.Errorf("path %v passed on replay", f.Path)
	}
}

// twoRareHidden is twoRare visible only through an abstract state: no
// marker, and the goroutine waits at the same line either way, so neither
// markers nor interleaving pairs can tell a run that had A.
func twoRareHidden(h *dsttest.Harness) {
	a := false
	h.State(func() uint64 {
		if a {
			return 1
		}
		return 0
	})
	h.Go(func(w *dst.World) {
		for round := range 120 {
			switch round {
			case 10:
				a = w.Rand().IntN(100) == 0
			case 100:
				if a && w.Rand().IntN(10) == 0 {
					h.Fail(errors.New("A, then B"))
				}
			}
			w.Rand().Uint64()
			w.Sleep(time.Millisecond)
		}
	})
}

// Verifies: [states-explored]
// With the rare event visible only as an abstract state, exploring by
// states finds the bug after it in far fewer runs than a sweep, and than
// exploring by markers and pairs (which see nothing): 8 explorations by
// states take under half the runs to their first failures that 8 sweeps
// and 8 blind explorations do (about a third). The sweep's report counts
// the two states. Fails if exploring by states doesn't win that clearly,
// if a first failure isn't a fork at a step, if its path doesn't replay,
// or if the state count is off.
func TestExploreByStates(t *testing.T) {
	o := exploreOpts
	o.Seeds = 300
	if sw := dsttest.Sweep(t, o, twoRareHidden); sw.States != 2 {
		t.Errorf("the sweep reached %d distinct states, want 2 (A or not)", sw.States)
	}
	sweep, _ := toFirstFailure(t, o, "sweep", twoRareHidden)
	blind, _ := toFirstFailure(t, o, "markers,order,pairs", twoRareHidden)
	byStates, firsts := toFirstFailure(t, o, "states", twoRareHidden)
	t.Logf("runs to %d first failures: by states %d, by markers/order/pairs %d, sweeps %d", firsts8(), byStates, blind, sweep)
	if 2*byStates > sweep || 2*byStates > blind {
		t.Fatalf("by states %d runs to %d first failures, by the other signals %d, sweeps %d: want under half", byStates, firsts8(), blind, sweep)
	}
	forks := 0
	for _, f := range firsts {
		if len(f.Path.Forks) == 0 {
			continue // a fresh run can fail on its own
		}
		forks++
		if f.Path.Forks[len(f.Path.Forks)-1].Step == 0 {
			t.Errorf("the failure %v isn't a fork at a step", f.Path)
		}
	}
	if 2*forks < len(firsts) {
		t.Errorf("%d of %d first failures are forks, want most", forks, len(firsts))
	}
	if r := dsttest.RunPath(firsts[0].Path, o, twoRareHidden, nil); r.Err == nil {
		t.Errorf("path %v passed on replay", firsts[0].Path)
	}
}

// decoys: a twentieth of root seeds are dead ends rich in rare states (30
// states of their own, which no other root reaches, then nothing), and a hundredth reach a rare
// state A after which a 1-in-10 event fails. Forks of a dead end find
// nothing new. Each run notes whether its root is a dead end ("dead end").
func decoys() func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		dead := h.World().Rand().Stream("kind").IntN(20) == 0
		h.Note("dead end", dead)
		state, a := uint64(0), false
		h.State(func() uint64 { return state })
		h.Go(func(w *dst.World) {
			for round := range 120 {
				switch {
				case dead && round >= 10 && round < 40:
					state = h.Seed()<<8 | uint64(round) // states of this root's own
				case round == 10 && w.Rand().IntN(100) == 0:
					a, state = true, 1
				case round == 100 && a && w.Rand().IntN(10) == 0:
					h.Fail(errors.New("A, then B"))
				}
				w.Rand().Uint64()
				w.Sleep(time.Millisecond)
			}
		})
	}
}

// Verifies: [explore-spreads]
// Exploration doesn't dig into one root seed for long: forks of a root
// that find nothing new are capped (Explore.RootBudget), so dead-end roots
// rich in rare states don't soak up the forks, and the bug behind the
// rare state A is found several times more often than without the cap
// (2000 runs: expected about 15 failing runs against 2). Fails if a dead-end root is
// forked more than the budget, if the cap doesn't win clearly, or if a
// failing path doesn't replay.
func TestExploreSpreadsOverRoots(t *testing.T) {
	// In-process: two explorations of 2000 runs are a statistic of the
	// search, as toFirstFailure's are. [exec-same] covers the workers.
	o := dsttest.InProcessForTest(exploreOpts)
	o.Explore.Runs, o.KeepGoing, o.Explore.By = 2000, true, []string{"states"}
	explore := func(rootBudget int) (rep dsttest.Report, most int, noted error) {
		o.Explore.RootBudget = rootBudget
		rep = dsttest.Explore(t, o, decoys())
		perRoot, runs := map[uint64]int{}, 0
		for _, r := range rep.Results {
			for _, n := range r.Notes {
				if n.Key != "dead end" {
					continue
				}
				runs++
				if n.Value == true && len(r.Path.Forks) > 0 {
					perRoot[r.Path.Seed]++
				}
			}
		}
		if runs != len(rep.Results) || len(perRoot) == 0 {
			noted = fmt.Errorf("%d of %d runs noted their root, and %d dead-end roots were forked: want every run, and some", runs, len(rep.Results), len(perRoot))
		}
		for _, n := range perRoot {
			most = max(most, n)
		}
		return rep, most, noted
	}
	// Both explorations first, then the checks (see dsttest's "Worker processes").
	capped, most, err := explore(0) // the default, 8
	uncapped, mostUncapped, errUncapped := explore(1 << 30)
	if err = errors.Join(err, errUncapped); err != nil {
		t.Fatal(err)
	}
	t.Logf("failing runs: capped %d (a dead-end root forked at most %d times), uncapped %d (%d)",
		len(capped.Failed), most, len(uncapped.Failed), mostUncapped)
	if most > 8 {
		t.Errorf("a dead-end root was forked %d times, want at most 8 (forks finding nothing new)", most)
	}
	if n := len(capped.Failed); n < 5 || n < 3*len(uncapped.Failed) {
		t.Fatalf("capped %d failing runs, uncapped %d: want several times more with root budgets", n, len(uncapped.Failed))
	}
	f := capped.Failed[0]
	if r := dsttest.RunPath(f.Path, o, decoys(), nil); r.Err == nil {
		t.Errorf("path %v passed on replay", f.Path)
	}
}

// gates is a bug behind six gates in a row (moonpool's dungeon): every ten
// rounds the run tries the next gate, passing it with probability 1/4; a
// run that fails a gate is doomed (it tries no more), and passing the
// sixth fails: 1 run in 4096. The abstract state carries the level and
// noise (64 values drawn each round), so states are many and each rare;
// the level alone is a progress quantity.
func gates(h *dsttest.Harness) {
	level, noise, doomed := int64(0), uint64(0), false
	h.State(func() uint64 { return uint64(level)<<8 | noise })
	h.Progress("level", func() int64 { return level })
	h.Go(func(w *dst.World) {
		for round := range 80 {
			if round%10 == 9 && !doomed {
				if w.Rand().IntN(4) != 0 {
					doomed = true
				} else if level++; level == 6 {
					h.Fail(errors.New("past the sixth gate"))
				}
			}
			noise = uint64(w.Rand().IntN(64))
			w.Sleep(time.Millisecond)
		}
	})
}

// Verifies: [progress-explored]
// Exploring by progress climbs a high-water mark: past six gates of 1 in 4
// each, over five roots of 600 runs (where a sweep expects 0.15 failures
// per root), it fails at least 20 times in all, alone and alongside states
// (whose noise would spread the forks), and at least four times as often
// as by states alone and as a sweep (main and this version: about 46 and
// 52 failures against 3 by states and 1 by sweeps). Fails if it doesn't,
// if a failure isn't a fork at a step for a level, if its path doesn't
// replay, or if the sweep's report doesn't carry the highest level
// reached.
func TestExploreByProgress(t *testing.T) {
	// In-process: the sweeps and explorations are statistics of the search
	// (under -short, 2 roots x 4 sweeps of 600 runs), as toFirstFailure's
	// are; a worker process per seed would spend more starting than
	// running. [exec-same] covers the workers.
	o0 := dsttest.InProcessForTest(exploreOpts)
	n := map[string]int{}
	var first dsttest.Result
	var fo dsttest.Options
	roots := []uint64{1, 1001, 2001, 3001, 4001}
	least := 20 // failing runs by progress, over the roots
	if testing.Short() {
		roots, least = roots[:2], 8
	}
	for _, root := range roots {
		o := o0
		o.Seeds, o.Explore.Runs, o.KeepGoing, o.FirstSeed = 600, 600, true, root
		sw := dsttest.Sweep(t, o, gates)
		if top := sw.Progress["level"]; top < 3 || top > 6 {
			t.Errorf("root %d: the sweep's highest level is %d, want 3 to 6", root, top)
		}
		for _, r := range sw.Results {
			if dsttest.ViaOf(r) != "" {
				t.Errorf("a sweep's run %v has Via %q", r.Path, dsttest.ViaOf(r))
				break
			}
		}
		n["sweep"] += len(sw.Failed)
		for _, by := range []string{"states", "progress", "states,progress"} {
			o.Explore.By = strings.Split(by, ",")
			rep := dsttest.Explore(t, o, gates)
			n[by] += len(rep.Failed)
			if by == "progress" && first.Err == nil && len(rep.Failed) > 0 {
				first, fo = rep.Failed[0], o
			}
		}
	}
	t.Logf("failing runs over %d roots: by progress %d, by states and progress %d, by states %d, sweep %d",
		len(roots), n["progress"], n["states,progress"], n["states"], n["sweep"])
	for _, by := range []string{"progress", "states,progress"} {
		if n[by] < least || n[by] < 4*n["states"] || n[by] < 4*n["sweep"] {
			t.Fatalf("by %s %d failing runs, by states %d, sweep %d: want at least 20, and four times the others'", by, n[by], n["states"], n["sweep"])
		}
	}
	f := first
	if len(f.Path.Forks) == 0 || f.Path.Forks[len(f.Path.Forks)-1].Step == 0 {
		t.Errorf("the failure %v isn't a fork at a step", f.Path)
	}
	if !strings.HasPrefix(dsttest.ViaOf(f), "g:level") {
		t.Errorf("the failure %v was forked for %q, want a level of \"level\"", f.Path, dsttest.ViaOf(f))
	}
	if r := dsttest.RunPath(f.Path, fo, gates, nil); r.Err == nil {
		t.Errorf("path %v passed on replay", f.Path)
	}
}

// shallowAndDeep: a quarter of runs are doomed early (round 5) to a shallow
// bug that fires late (round 90); a hundredth reach the rare state A, and
// after it a 1-in-10 event is the deep bug (round 100). Forks of a doomed
// run, after its markers, fail the shallow way again.
func shallowAndDeep(h *dsttest.Harness) {
	h.Go(func(w *dst.World) {
		doomed, a := false, false
		for round := range 120 {
			switch round {
			case 5:
				doomed = w.Rand().IntN(4) == 0
			case 10:
				h.Mark("started")
				if w.Rand().IntN(100) == 0 {
					a = true
					h.Mark("A happened")
				}
			case 90:
				if doomed {
					h.Fail(errors.New("shallow"))
				}
			case 100:
				if a && w.Rand().IntN(10) == 0 {
					h.Fail(errors.New("deep"))
				}
			}
			w.Rand().Uint64()
			w.Sleep(time.Millisecond)
		}
	})
}

// Verifies: [explore-known-failures]
// A run that fails the way an earlier one did closes its root, so forks
// don't keep re-finding a bug decided before their fork point (or re-find
// any known bug from the same root): in 1000 runs few forks re-find the
// shallow bug (4; without closing, 62) and the deep one is still found.
// Fails if forks keep re-finding the shallow bug or the deep one isn't
// found.
func TestExploreClosesKnownFailures(t *testing.T) {
	// In-process: a statistic of the search, as toFirstFailure's are.
	// [exec-same] covers the workers.
	o := dsttest.InProcessForTest(exploreOpts)
	o.Explore.Runs, o.KeepGoing, o.Explore.By = 1000, true, []string{"markers"}
	rep := dsttest.Explore(t, o, shallowAndDeep)
	shallowForks, deep := 0, 0
	for _, r := range rep.Failed {
		switch {
		case r.Err.Error() == "deep" || strings.HasSuffix(r.Err.Error(), "deep"):
			deep++
		case len(r.Path.Forks) > 0:
			shallowForks++
		}
	}
	t.Logf("deep %d, shallow failures among forks %d, failing runs %d", deep, shallowForks, len(rep.Failed))
	if deep == 0 || shallowForks > 30 {
		t.Fatalf("deep found %d times (want some), forks re-finding the shallow bug %d (want at most 30)", deep, shallowForks)
	}
}

// crashInA: a machine that, 1 run in 50, enters a rare 30ms section A; a
// crash inside it is the bug (the next boot finds the section unfinished).
// Plain fault timing crashes it there about 1 run in 2500; a fork that
// strikes just after "entered A" crashes it there whenever it picks a
// crash.
func crashInA(h *dsttest.Harness) {
	inA, boots := false, 0
	h.Host("svc", func(w *dst.World) {
		boots++
		if boots > 1 && inA {
			h.Fail(errors.New("crashed inside A"))
			return
		}
		for round := 0; ; round++ {
			if boots == 1 && round == 10 && w.Rand().IntN(50) == 0 {
				inA = true
				h.Mark("entered A")
				w.Sleep(30 * time.Millisecond)
				inA = false
			}
			w.Rand().Uint64()
			w.Sleep(time.Millisecond)
		}
	})
}

// Verifies: [fork-strike]
// A fork that strikes injects a fault just after its fork point, of the
// classes the seed has on: exploring with strikes finds a crash inside a
// rare 30ms section several times in 600 runs, several times more than
// exploring without strikes and than a sweep. Fails if not, if the first
// failure's last fork doesn't strike, if its path (strike included)
// doesn't replay, or if a path's text loses the strike.
func TestExploreForkStrike(t *testing.T) {
	// In-process: a statistic of the search, as toFirstFailure's are.
	// [exec-same] covers the workers.
	o := dsttest.InProcessForTest(dsttest.Options{Faults: fault.Enable("host.power-loss", "points.latency"), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1})
	o.Seeds, o.Explore.Runs, o.KeepGoing, o.Explore.By = 600, 600, true, []string{"markers"}
	if testing.Short() { // strikes 33 failing runs in 600, without 0, the sweep 0
		o.Seeds, o.Explore.Runs = 200, 200
	}
	sw := dsttest.Sweep(t, o, crashInA)
	o.Explore.Strike = -1
	noStrike := dsttest.Explore(t, o, crashInA)
	o.Explore.Strike = 0
	strikes := dsttest.Explore(t, o, crashInA)
	t.Logf("failing runs: with strikes %d, without %d, sweep %d", len(strikes.Failed), len(noStrike.Failed), len(sw.Failed))
	if n := len(strikes.Failed); n < 5 || n < 3*len(noStrike.Failed) || n < 3*len(sw.Failed) {
		t.Fatalf("with strikes %d failing runs, without %d, sweep %d: want several times more with strikes", n, len(noStrike.Failed), len(sw.Failed))
	}
	f := strikes.Failed[0]
	if k := len(f.Path.Forks); k == 0 || !f.Path.Forks[k-1].Strike {
		t.Errorf("the first failure %v doesn't end in a strike", f.Path)
	}
	back, err := dsttest.ParsePath(f.Path.String())
	if err != nil || back.String() != f.Path.String() || !back.Forks[len(back.Forks)-1].Strike {
		t.Errorf("path %v doesn't survive its text form: %v, %v", f.Path, back, err)
	}
	if r := dsttest.RunPath(back, o, crashInA, nil); r.Err == nil {
		t.Errorf("path %v passed on replay", back)
	}
}

// lateDoomed: 1 run in 30 reaches the marker A at a random round of 110;
// the bug is a 1-in-4 event 90 rounds after A, so only a run that reached
// A in its first 30 rounds can still have it: a late arrival is doomed.
func lateDoomed(h *dsttest.Harness) {
	h.Go(func(w *dst.World) {
		hasA, rA := w.Rand().IntN(30) == 0, w.Rand().IntN(110)
		for round := range 125 {
			if hasA && round == rA {
				h.Mark("A")
			}
			if hasA && round == rA+90 && w.Rand().IntN(4) == 0 {
				h.Fail(errors.New("A, then 90 rounds, then B"))
			}
			w.Rand().Uint64()
			w.Sleep(time.Millisecond)
		}
	})
}

// Verifies: [carriers-earliest]
// A feature's carriers are the runs that reached it earliest, not the
// first to arrive: with late arrivals doomed, exploring forks the early
// ones and finds the bug many times in 1500 runs (20; first arrivals
// alone, 2). Fails if it finds it fewer than 12 times.
func TestExploreKeepsEarliestCarriers(t *testing.T) {
	// In-process: a statistic of the search, as toFirstFailure's are.
	// [exec-same] covers the workers.
	o := dsttest.InProcessForTest(exploreOpts)
	o.Explore.Runs, o.KeepGoing, o.Explore.By = 1500, true, []string{"markers"}
	rep := dsttest.Explore(t, o, lateDoomed)
	t.Logf("failing runs %d", len(rep.Failed))
	if len(rep.Failed) < 12 {
		t.Fatalf("%d failing runs in 1500, want 12+: carriers should be the earliest arrivals", len(rep.Failed))
	}
}

// An exploration is the same whatever the parallelism: the same paths, in
// the same order, by markers and by every signal. By markers, each of the
// two markers is forked from its budget's worth of times. Fails if they
// differ, or the fork count is off.
func TestExploreDeterministic(t *testing.T) {
	all := func(par int) ([]string, int) {
		o := exploreOpts
		o.Explore.Runs, o.Parallel, o.KeepGoing = 200, par, true
		var out []string
		stepForks := 0
		for _, r := range dsttest.Explore(t, o, twoRareUnmarked).Results {
			out = append(out, r.Path.String())
			for _, f := range r.Path.Forks {
				if f.Marker == "" && f.Step > 0 {
					stepForks++
				}
			}
		}
		return out, stepForks
	}
	a1, stepForks := all(1)
	if a8, _ := all(8); !slices.Equal(a1, a8) {
		t.Fatalf("explorations by every signal differ with 1 and 8 at once")
	}
	// Not vacuous: with no markers, it forked at steps (pairs).
	if stepForks < 50 {
		t.Errorf("exploring by every signal forked at a step %d times in 200 runs, want most of the non-fresh ones", stepForks)
	}
	run := func(par int) []string {
		o := exploreOpts
		o.Explore.Runs, o.Parallel, o.KeepGoing, o.Explore.By = 200, par, true, []string{"markers"}
		o.Explore.RootBudget = 1 << 30 // feature budgets alone (TestExploreSpreadsOverRoots has root budgets)
		var out []string
		for _, r := range dsttest.Explore(t, o, twoRare).Results {
			out = append(out, r.Path.String())
		}
		return out
	}
	a, b := run(1), run(8)
	if !slices.Equal(a, b) {
		t.Fatalf("explorations differ with 1 and 8 at once")
	}
	forked := 0
	for _, p := range a {
		if len(p) > 0 && slices.Contains([]byte(p), '/') {
			forked++
		}
	}
	// Two markers, each forked at most Explore.Budget (20) times.
	if forked != 40 {
		t.Errorf("%d of %d runs were forks, want 40 (two markers' budgets)", forked, len(a))
	}
}

// Verifies: [fork-strike]
// A strike can lose a server, when the seed has losses on: a strike fork
// at step 30 loses one within 60ms of the start in most seeds that have
// losses (step 30 is about 10ms in), where without the strike the first
// loss comes much later. Fails
// if strikes lose no server early, or the unstruck path does too.
func TestStrikeLosesAServer(t *testing.T) {
	// In-process: 40 single-seed replays are a statistic, as
	// toFirstFailure's sweeps are. [exec-same] covers the workers.
	o := dsttest.InProcessForTest(dsttest.Options{Faults: fault.Enable("host.lose"), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1})
	setup := func(first *time.Duration) func(h *dsttest.Harness) {
		return func(h *dsttest.Harness) {
			*first = -1
			h.OnLoss(func(*dsttest.Host) bool { return true }, func(*dsttest.Host) {
				if *first < 0 {
					*first = h.Elapsed()
				}
			})
			for _, n := range []string{"a", "b", "c"} {
				h.Host(n, func(w *dst.World) {
					for {
						w.Rand().Uint64()
						w.Sleep(time.Millisecond)
					}
				})
			}
		}
	}
	early := map[bool]int{}
	for seed := uint64(1); seed <= 20; seed++ {
		for _, strike := range []bool{false, true} {
			var first time.Duration
			p := dsttest.Path{Seed: seed, Forks: []dsttest.Fork{{Step: 30, Seed: 7, Strike: strike}}}
			dsttest.RunPath(p, o, setup(&first), nil)
			if first >= 0 && first < 60*time.Millisecond {
				early[strike]++
			}
		}
	}
	t.Logf("seeds with a loss in the first 60ms: with a strike %d, without %d (of 20)", early[true], early[false])
	if early[true] < 8 || early[false] > 2 {
		t.Fatalf("with a strike %d seeds lost a server early, without %d: want most with, almost none without", early[true], early[false])
	}
}

// Verifies: [faults-numbered] (the built-ins' markers)
// Each built-in fault the injector injects marks "fault: NAME": a sweep
// with power losses, losses, pauses and cuts on covers all four, and one
// with only power losses covers only its marker. Fails if a fault's
// marker is missing, or present when the fault is off.
func TestFaultsMarked(t *testing.T) {
	setup := func(h *dsttest.Harness) {
		h.OnLoss(func(*dsttest.Host) bool { return true }, func(*dsttest.Host) {})
		for _, n := range []string{"a", "b", "c", "d"} {
			h.Host(n, func(w *dst.World) {
				for {
					w.Sleep(time.Millisecond)
				}
			})
		}
	}
	marks := []string{"fault: host.power-loss", "fault: host.lose", "fault: host.pause", "fault: link.cut"}
	// In-process: two coverage statistics of 20 seeds, as toFirstFailure's
	// are. [exec-same] covers the workers.
	o := dsttest.InProcessForTest(dsttest.Options{Seeds: 20, FaultPhase: 3 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1, KeepGoing: true,
		Faults: fault.Enable("host.power-loss", "host.lose", "host.pause", "link.cut", "points.latency")})
	all := dsttest.Sweep(t, o, setup)
	for _, m := range marks {
		if all.Coverage[m] == 0 {
			t.Errorf("no seed with every class on marked %q (coverage %v)", m, all.Coverage)
		}
	}
	o.Faults = fault.Enable("host.power-loss", "points.latency")
	crashes := dsttest.Sweep(t, o, setup)
	for i, m := range marks {
		if (crashes.Coverage[m] > 0) != (i == 0) {
			t.Errorf("crashes only: %q covered %d times", m, crashes.Coverage[m])
		}
	}
}

// Verifies: [fork-strike]
// A strike fork applied after the fault phase injects nothing and leaves
// the recovery phase its length: forked at a marker first reached in the
// recovery phase, the run reaches its Final checks a full recovery phase
// after the fault phase, with Strike as without, and passes. Fails if
// the strike wakes the runner early (Final runs at the fork, and the
// workload's last step, due near the end of the recovery phase, never
// ran).
func TestStrikeAfterFaultPhaseIsInert(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable("host.power-loss", "points.latency"), FaultPhase: 200 * time.Millisecond, RecoveryPhase: 300 * time.Millisecond, DeterminismChecks: -1}
	setup := func(h *dsttest.Harness) {
		late, done := false, false
		h.Host("a", func(w *dst.World) {})
		h.Go(func(w *dst.World) {
			for h.Phase() == dsttest.Faulty {
				w.Sleep(time.Millisecond)
			}
			if !late {
				late = true
				h.Mark("recovery started")
			}
			w.Sleep(250 * time.Millisecond)
			done = true
		})
		h.Final("the workload ran through the recovery phase", func(w *dst.World) error {
			if !done {
				return fmt.Errorf("Final ran at %v, before the workload's last step", h.Elapsed())
			}
			return nil
		})
	}
	for _, strike := range []bool{false, true} {
		for seed := uint64(1); seed <= 5; seed++ {
			p := dsttest.Path{Seed: seed, Forks: []dsttest.Fork{{Marker: "recovery started", N: 1, Seed: 7, Strike: strike}}}
			if r := dsttest.RunPath(p, o, setup, nil); r.Err != nil {
				t.Errorf("seed %d, strike %v: %v", seed, strike, r.Err)
			}
		}
	}
}

// Verifies: [fork-strike-prefix]
// A fork that strikes replays its parent's run up to the fork: with
// crashes, partitions and pauses on, a path forked at step 400 logs the
// same lines up to and including the fork (each step's random draw, the
// fork's time) with Strike as without, in each of 20 seeds; and the strike
// does change what follows in some. Fails on any difference before the
// fork, or if no strike changed anything (vacuous).
func TestForkStrikeKeepsPrefix(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable("host.power-loss", "link.cut", "host.pause", "points.latency"), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	setup := func(h *dsttest.Harness) {
		for _, n := range []string{"a", "b", "c"} {
			h.Host(n, func(w *dst.World) {
				for {
					h.Logf("draw %s %d", n, w.Rand().Uint64())
					w.Sleep(time.Millisecond)
				}
			})
		}
	}
	run := func(seed uint64, strike bool) (prefix, rest []string) {
		forked := false
		dsttest.RunPath(dsttest.Path{Seed: seed, Forks: []dsttest.Fork{{Step: 400, Seed: 7, Strike: strike}}}, o, setup, func(f string, a ...any) {
			l := fmt.Sprintf(f, a...)
			if forked {
				rest = append(rest, l)
				return
			}
			prefix = append(prefix, l)
			forked = strings.Contains(l, "fork 1:")
		})
		if !forked {
			t.Fatalf("seed %d: the fork at step 400 was never applied", seed)
		}
		return prefix, rest
	}
	changed := 0
	seeds := uint64(20)
	if testing.Short() {
		seeds = 5
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		p0, r0 := run(seed, false)
		p1, r1 := run(seed, true)
		if !slices.Equal(p0, p1) {
			i := 0
			for i < min(len(p0), len(p1)) && p0[i] == p1[i] {
				i++
			}
			t.Errorf("seed %d: the strike fork's prefix differs from its parent's at line %d of %d/%d", seed, i, len(p0), len(p1))
			continue
		}
		if !slices.Equal(r0, r1) {
			changed++
		}
	}
	if changed == 0 {
		t.Errorf("no strike changed the run after its fork: vacuous")
	}
	t.Logf("strikes changed the rest of the run in %d of %d seeds", changed, seeds)
}

// Verifies: [timeline-periods]
// The timeline has the stalls the swarm injects: across 40 Gray seeds, a
// machine's Stalled entries exist exactly when the run marked "fault:
// disk.stall", each named disk.stall with its event's number, each
// starting in the fault phase. Fails otherwise, or if no seed stalled a
// disk (vacuous).
func TestTimelineDiskStalls(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable(faults.Gray()...), FaultPhase: 20 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	stalledSeeds := 0
	for seed := uint64(1); seed <= 40; seed++ {
		var stalls []dsttest.Interval
		var start time.Time
		r := dsttest.RunPath(dsttest.Path{Seed: seed}, o, func(h *dsttest.Harness) {
			start = h.World().Now()
			m := h.Host("a", func(w *dst.World) {
				for {
					w.FS().Stat(".")
					w.Sleep(10 * time.Millisecond)
				}
			})
			h.Go(func(w *dst.World) {
				w.Sleep(o.FaultPhase)
				tl := h.Timeline().For(m.Name()).Of(dsttest.Stalled)
				for _, e := range tl {
					if e.Fault != "disk.stall" || e.N == 0 {
						t.Errorf("seed %d: a stall named %q, event %d: want disk.stall's", seed, e.Fault, e.N)
					}
				}
				stalls = tl.Intervals()
			})
		}, nil)
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
		marked := r.Coverage["fault: disk.stall"] > 0
		if marked != (len(stalls) > 0) {
			t.Errorf("seed %d: marked a stall %v, the timeline's stalls %v", seed, marked, stalls)
		}
		for _, s := range stalls {
			if s.From.Before(start) || s.From.After(start.Add(o.FaultPhase)) {
				t.Errorf("seed %d: stall %v outside the fault phase", seed, s)
			}
		}
		if marked {
			stalledSeeds++
		}
	}
	if stalledSeeds == 0 {
		t.Fatal("no seed stalled a disk: vacuous")
	}
	t.Logf("%d of 40 seeds stalled the disk", stalledSeeds)
}

// Host.Waiting names each live goroutine with what it waits for: one
// blocked on a channel nobody sends on says so, one sleeping says when it
// wakes, one that finished isn't listed. Fails otherwise.
func TestMachineWaiting(t *testing.T) {
	var got []string
	o := dsttest.Options{FaultPhase: 100 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	r := dsttest.RunPath(dsttest.Path{Seed: 1}, o, func(h *dsttest.Harness) {
		var m *dsttest.Host
		m = h.Host("a", func(w *dst.World) {
			ch := dst.MakeChan[int](w, 0)
			w.Go(func() { ch.Recv() })          // stuck for good
			w.Go(func() { w.Sleep(time.Hour) }) // asleep
			w.Go(func() {})                     // done
			for {
				w.Sleep(time.Millisecond)
			}
		})
		h.Go(func(w *dst.World) {
			w.Sleep(50 * time.Millisecond)
			got = m.Waiting()
		})
	}, nil)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	all := strings.Join(got, "\n")
	var recv, sleep int
	for _, g := range got {
		if strings.Contains(g, ": receive from chan") {
			recv++
		}
		if strings.Contains(g, "sleep until") {
			sleep++
		}
	}
	if recv != 1 || sleep < 2 || len(got) != 3 {
		t.Errorf("want 3 live goroutines, one blocked on a receive and two asleep; got:\n%s", all)
	}
	t.Logf("%s", all)
}

// Verifies: [via-readable]
// Fails if: a forked run's Via holds a NUL (the internal separator of
// an order's two markers, or a progress level's name and level), or
// isn't one of the documented forms; or, non-vacuous, exploring by order
// and progress never forks for an order or a level.
func TestViaReadable(t *testing.T) {
	o := exploreOpts
	o.Seeds, o.Explore.Runs, o.KeepGoing, o.Explore.By = 200, 200, true, []string{"order", "progress"}
	rep := dsttest.Explore(t, o, func(h *dsttest.Harness) {
		gates(h)
		h.Go(func(w *dst.World) {
			a, b := "first one", "second one"
			if w.Rand().IntN(2) == 0 {
				a, b = b, a
			}
			w.Sleep(time.Millisecond)
			h.Mark(a)
			w.Sleep(time.Millisecond)
			h.Mark(b)
		})
	})
	form := regexp.MustCompile(`^(m:.+|o:.+ then .+|p:[0-9a-f]+|s:[0-9a-f]+|g:.+ at level [0-9]+)$`)
	seen := map[byte]int{}
	for _, r := range rep.Results {
		if dsttest.ViaOf(r) == "" {
			continue
		}
		if strings.ContainsRune(dsttest.ViaOf(r), 0) || !form.MatchString(dsttest.ViaOf(r)) {
			t.Fatalf("run %v: Via %q", r.Path, dsttest.ViaOf(r))
		}
		seen[dsttest.ViaOf(r)[0]]++
	}
	if seen['o'] == 0 || seen['g'] == 0 {
		t.Fatalf("vacuous: forks by kind %v", seen)
	}
	for _, r := range rep.Results {
		got, want, names := dsttest.ProgressLevelsOf(r)
		for i := range got {
			if got[i] != want[i] || names[i] != "level" {
				t.Fatalf("a progress level reads %q, want %q", got[i], want[i])
			}
		}
	}
}
