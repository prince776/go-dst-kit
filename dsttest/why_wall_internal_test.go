package dsttest

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/why"
)

// fakeTime is a clock a test moves by hand.
type fakeTime struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeTime) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}
func (f *fakeTime) add(d time.Duration) { f.mu.Lock(); f.t = f.t.Add(d); f.mu.Unlock() }

// slowRunner is a whyRunner whose every run takes per of fake time.
type slowRunner struct {
	whyRunner
	clock *fakeTime
	per   time.Duration
	runs  int
}

func (s *slowRunner) Run(paths []Path, v variant) []Result {
	s.runs += len(paths)
	s.clock.add(time.Duration(len(paths)) * s.per)
	return s.whyRunner.Run(paths, v)
}
func (s *slowRunner) RunSteps(paths []Path, v variant) []Result {
	s.runs += len(paths)
	s.clock.add(time.Duration(len(paths)) * s.per)
	return s.whyRunner.RunSteps(paths, v)
}

// wallFixture is the event plant's failing seed, run through a slow
// runner (100ms of fake time a run) under a wall budget; it returns the
// answer and the progress lines.
func wallFixture(t *testing.T, wall time.Duration) (why.Answer, []string, *slowRunner) {
	t.Helper()
	for seed := uint64(1); seed <= 200; seed++ {
		o, setup := poisonRun("event", nil)
		if runSeed(seed, o, setup, nil).Err == nil {
			continue
		}
		run := newRunner(t, o, setup)
		t.Cleanup(run.Close)
		clock := &fakeTime{t: time.Unix(1000, 0)}
		sr := &slowRunner{whyRunner: run, clock: clock, per: 100 * time.Millisecond}
		var lines []string
		a := answerWhyAt(sr, why.Request{Path: fmt.Sprint(seed), WallNS: int64(wall)}, func(f string, args ...any) { lines = append(lines, fmt.Sprintf(f, args...)) }, clock.now)
		if a.Error != "" {
			t.Fatalf("seed %d: %s", seed, a.Error)
		}
		return a, lines, sr
	}
	t.Fatal("no failing seed of the event plant in 200")
	return why.Answer{}, nil, nil
}

// sameAnswer compares what two answers say, not how long they took.
func sameAnswer(a, b why.Answer) bool {
	for _, x := range []*why.Answer{&a, &b} {
		x.WallNS, x.WallBudgetNS = 0, 0
		if x.Changes != nil {
			c := *x.Changes
			c.WallNS = 0
			x.Changes = &c
		}
	}
	return reflect.DeepEqual(a, b)
}

func sectionOf(a why.Answer, name string) why.Section {
	for _, s := range a.Sections {
		if s.Name == name {
			return s
		}
	}
	return why.Section{Name: "(missing " + name + ")"}
}

// Verifies: [why-wall-budget]
// Fails if: a search of hundreds of runs that takes minutes prints no
// progress line about every 5 s (stage, runs done of expected, elapsed,
// an estimate); runs on after its wall budget (it starts no run once the
// budget is spent, beyond the chunk in flight); doesn't mark the part it
// stopped in as not complete, with what it did ("after the grid and N
// bisections", "in the grid"), or marks a part complete that never ran;
// a part that finished before the budget isn't the answer an unbudgeted
// search gives (the same curve, needs and changes); or a budget big enough
// changes any answer at all (seeds and answers for runs that fit stay).
func TestWhyWallBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("about 1000 runs")
	}
	full, lines, sr := wallFixture(t, 0)
	for _, s := range full.Sections {
		if !s.Complete {
			t.Errorf("no budget, yet %+v is not complete", s)
		}
	}
	progress := 0
	for _, l := range lines {
		if strings.Contains(l, "runs done") && strings.Contains(l, "elapsed") {
			progress++
		}
	}
	minutes := float64(sr.runs) * 0.1 / 5
	if progress < int(minutes*0.5) || progress < 5 || !slicesContain(lines, "of 272 runs done") || !slicesContain(lines, "left in this stage") {
		t.Errorf("%d runs took %.0fs of fake time: %d progress lines, want about %.0f, with the stage's runs done of 272 and an estimate:\n%s", sr.runs, float64(sr.runs)*0.1, progress, minutes, strings.Join(lines, "\n"))
	}
	// A budget that fits changes nothing.
	big, _, _ := wallFixture(t, time.Hour)
	if !sameAnswer(big, full) {
		t.Errorf("a big wall budget changed the answer:\n%+v\n%+v", big, full)
	}
	// Stopped in the grid.
	a, _, sr := wallFixture(t, 3*time.Second)
	if s := sectionOf(a, "when"); s.Complete || !strings.Contains(s.Note, "in the grid") {
		t.Errorf("stopped in the grid: %+v", s)
	}
	if a.Needs != nil || a.Changes != nil || sectionOf(a, "needs").Complete || sectionOf(a, "changes").Complete || sr.runs > 100 {
		t.Errorf("stopped in the grid: needs %v changes %v, %d runs (budget 3s of 0.1s runs)", a.Needs != nil, a.Changes != nil, sr.runs)
	}
	// Stopped among the bisections: the grid took about 27s.
	a, _, _ = wallFixture(t, 30*time.Second)
	s := sectionOf(a, "when")
	if s.Complete || !strings.Contains(s.Note, "after the grid and") || a.Curve.Verdict == "" {
		t.Errorf("stopped among the bisections: %+v verdict %q", s, a.Curve.Verdict)
	}
	if a.Needs != nil || sectionOf(a, "needs").Complete {
		t.Errorf("needs ran after the budget: %+v", sectionOf(a, "needs"))
	}
	// Stopped among the single changes: everything before them fits.
	for _, w := range []time.Duration{36 * time.Second, 38 * time.Second} {
		a, _, _ = wallFixture(t, w)
		cs := a.Changes
		if cs == nil || !cs.Wall || sectionOf(a, "changes").Complete || cs.Verdict == why.NeedsMore || cs.Verdict == why.ThisPathOnly {
			t.Errorf("%v: stopped among the single changes: %+v, section %+v", w, cs, sectionOf(a, "changes"))
			continue
		}
		if !sectionOf(a, "needs").Complete || !reflect.DeepEqual(a.Needs, full.Needs) {
			t.Errorf("%v: needs finished before the budget, and differs from the unbudgeted one: %+v", w, sectionOf(a, "needs"))
		}
		for _, ch := range cs.Changes {
			if ch.Outcome == why.Passes && ch.Label != "" {
				t.Errorf("%v: a pass was labelled after the budget: %+v", w, ch)
			}
		}
	}
}

func slicesContain(lines []string, sub string) bool {
	for _, l := range lines {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}
