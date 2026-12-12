//go:build race

package corpus

// The corpus runner ([race-corpus]). Each case runs in child processes of
// this test binary, one per mode and seed, each with its own race log
// (the race detector reports a pair of places once per process):
//
//   - the reference, seed 1: the program on the real World under plain
//     -race ("real"), or its plain-Go analog ("plain") where the real
//     World can't run it (a user-style device), or the simulation with
//     race detection off ("plainsim": the kit's own goroutines, with a
//     planted kit race). A racy case must report its planted race, a safe
//     one nothing. A reference that disagrees is retried once (the race
//     detector's own noise) before the case is called invalid;
//   - the simulation with race detection on, seeds 1-3, GOMAXPROCS 1 as
//     the workers run: each report the race filter keeps
//     (racereport.KitRules, as dsttest's verdict) is "caught" when it is
//     the case's planted race, and a false alarm otherwise.
//
// Run: go test -race -run '^TestRaceCorpus$' ./internal/racecorpus/corpus
// (-v prints the table; -run 'TestRaceCorpus/<case>' runs some cases,
// without the totals).

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/hubnet"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

const corpusEnv = "DST_RACECORPUS_CASE"

// corpusSeeds are the seeds each case runs under race detection.
var corpusSeeds = []uint64{1, 2, 3}

// rules is the race filter, as dsttest's worker verdict applies it.
var rules = racereport.KitRules()

// result is one case's outcome.
type result struct {
	c             corpusCase
	refMode       string
	refOK         bool
	refRuns       int
	caught, seeds int
	falseAlarms   map[string]int
	reports, kept int
}

// verdict is the result as the expect table and the pair checks read it:
// "caught 3/3", "missed 0/3" or "quiet", and " FA" with a false alarm.
func (r *result) verdict() string {
	s := "quiet"
	if r.c.racy {
		s = fmt.Sprintf("caught %d/%d", r.caught, r.seeds)
		if r.caught < r.seeds {
			s = fmt.Sprintf("missed %d/%d", r.caught, r.seeds)
		}
	}
	if len(r.falseAlarms) > 0 {
		s += " FA"
	}
	return s
}

// Verifies: [race-corpus]
// Verifies: [callback-program-code]
// Fails if: a case's verdict under race detection (caught in every
// seed, missed, a false alarm) differs from its pin, or holds in only some
// seeds; a reference disagrees with its racy/safe label under plain -race
// after one retry; or a built-in/user or fake/device twin pair differs
// unless pinned with its reason. (Hand-broken: see GO-STAGE6's report.)
func TestRaceCorpus(t *testing.T) {
	if spec := os.Getenv(corpusEnv); spec != "" {
		runChild(spec)
		return
	}
	dir := t.TempDir()
	var results []*result
	for _, c := range allCases() {
		t.Run(c.name, func(t *testing.T) {
			r := runCase(t, dir, c)
			results = append(results, r)
			e, ok := expect[c.name]
			if !ok {
				t.Errorf("no expected outcome pinned for %s (%s)", c.name, r.verdict())
				return
			}
			if e.tsanMay {
				if r.caught == 0 {
					t.Errorf("%s: caught in no seed; pinned caught in at least one (%s)", c.name, tsanMayMiss)
				} else if r.caught != r.seeds {
					t.Logf("%s: caught in %d of %d seeds, as pinned: %s", c.name, r.caught, r.seeds, tsanMayMiss)
				}
			} else if c.racy && (r.caught != 0 && r.caught != r.seeds) {
				t.Errorf("%s: caught in %d of %d seeds: a verdict must hold in every seed", c.name, r.caught, r.seeds)
			}
			if got := c.racy && (r.caught == r.seeds || e.tsanMay && r.caught > 0); got != e.caught {
				t.Errorf("%s: caught=%v, pinned %v (%s)", c.name, got, e.caught, r.verdict())
			}
			if got := len(r.falseAlarms) > 0; got != e.fa {
				t.Errorf("%s: false alarm=%v, pinned %v (%s)", c.name, got, e.fa, r.verdict())
			}
		})
	}
	report(t, results)
}

// since: a case added after the 164 outside kind 1e (stage 7's device
// capabilities).
func since(c corpusCase) bool { return strings.HasPrefix(c.name, "cap/") }

// report logs the table and, when every case ran, checks the pairs and
// logs the totals.
func report(t *testing.T, results []*result) {
	byName := map[string]*result{}
	racy, caught, fa := 0, 0, 0
	for _, r := range results {
		byName[r.c.name] = r
		if r.c.racy {
			racy++
			if r.caught == r.seeds {
				caught++
			}
		}
		if len(r.falseAlarms) > 0 {
			fa++
		}
		t.Logf("%-56s ref=%-9s %-14s reports=%d kept=%d", r.c.name, refLabel(r), r.verdict(), r.reports, r.kept)
		keys := make([]string, 0, len(r.falseAlarms))
		for k := range r.falseAlarms {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			t.Logf("      false alarm x%d: %s", r.falseAlarms[k], k)
		}
	}
	t.Logf("corpus: %d cases, %d racy: caught %d/%d, cases with a false alarm %d/%d", len(results), racy, caught, racy, fa, len(results))
	for _, g := range []struct {
		name string
		in   func(c corpusCase) bool
	}{{"the 164 (race POC AW3's)", func(c corpusCase) bool { return c.kind != "fake" && c.kind != "1e" && !since(c) }}, {"the fake twins", func(c corpusCase) bool { return c.kind == "fake" }}, {"the edges added since (stage 8: dst.Pool, timer channels, the audit; the review's fixes; stage 7: device capabilities)", func(c corpusCase) bool { return c.kind == "1e" || since(c) }}} {
		n, r, k, f := 0, 0, 0, 0
		for _, x := range results {
			if !g.in(x.c) {
				continue
			}
			n++
			if x.c.racy {
				r++
				if x.caught == x.seeds {
					k++
				}
			}
			if len(x.falseAlarms) > 0 {
				f++
			}
		}
		t.Logf("corpus, %s: %d cases, caught %d/%d, cases with a false alarm %d/%d", g.name, n, k, r, f, n)
	}
	if len(results) != len(allCases()) {
		return // a subset (-run): no pair checks
	}
	// Built-in vs user-written device twins, and fake twins: the same
	// verdict, except the pairs the table lists.
	pairs, fakePairs, differ := 0, 0, 0
	for _, r := range results {
		var twins []*result
		for _, u := range twinsOf(r.c.name, byName) {
			pairs++
			twins = append(twins, u)
		}
		for _, f := range results {
			if f.c.twin == r.c.name {
				fakePairs++
				twins = append(twins, f)
			}
		}
		for _, u := range twins {
			a, b := r.verdict(), u.verdict()
			if a == b || expect[r.c.name].tsanMay && expect[u.c.name].tsanMay && r.caught > 0 && u.caught > 0 {
				continue
			}
			if why, ok := pairDiffers[r.c.name+" | "+u.c.name]; ok {
				t.Logf("pair %s (%s) vs %s (%s) differs, as pinned: %s", r.c.name, a, u.c.name, b, why)
				continue
			}
			differ++
			t.Errorf("pair %s (%s) vs %s (%s): the verdicts differ", r.c.name, a, u.c.name, b)
		}
	}
	t.Logf("corpus: %d built-in = user pairs, %d fake = device pairs, %d differ unpinned", pairs, fakePairs, differ)
}

func refLabel(r *result) string {
	if r.refRuns == 0 {
		return "n/a"
	}
	if r.refOK {
		return r.refMode
	}
	return r.refMode + "!"
}

// twinsOf are name's twins: the user-written device's case (the first
// of name+"+user", "-on-builtin" -> "-on-user", "-builtin" -> "-user"
// that exists) and its fake twins (cases whose twin is name: fakes.go).
func twinsOf(name string, byName map[string]*result) []*result {
	var out []*result
	for _, u := range []string{name + "+user", strings.Replace(name, "-on-builtin", "-on-user", 1), strings.TrimSuffix(name, "-builtin") + "-user"} {
		if r, ok := byName[u]; ok && u != name && (u != strings.TrimSuffix(name, "-builtin")+"-user" || strings.HasSuffix(name, "-builtin")) {
			out = append(out, r)
			break
		}
	}
	return out
}

func runCase(t *testing.T, dir string, c corpusCase) *result {
	r := &result{c: c, falseAlarms: map[string]int{}}
	r.refMode = "real"
	switch {
	case c.plant != "":
		r.refMode = "plainsim"
	case !c.real:
		r.refMode = "plain"
	}
	if r.refMode != "plain" || c.plain != nil {
		for try := range 2 { // retried once: the race detector's own noise
			r.refRuns++
			hit, other := false, 0
			reps, _ := runChildProc(t, dir, c, r.refMode, 1, try)
			for _, rep := range reps {
				if isPlanted(c, rep, racereport.Verdict{}) {
					hit = true
				} else {
					other++
				}
			}
			r.refOK = c.racy == hit && other == 0
			if r.refOK {
				break
			}
			t.Logf("%s: reference (%s) try %d: planted reported %v, %d other reports", c.name, r.refMode, try+1, hit, other)
		}
		if !r.refOK {
			t.Errorf("%s: invalid under plain -race (%s): racy=%v, after a retry", c.name, r.refMode, c.racy)
		}
	}
	// A tsanMay case the race detector missed in every seed gets two more
	// rounds of the same seeds, fresh processes, before it counts as
	// missed (tsanMayMiss: its catch rate per run moves with unrelated
	// changes, as low as 1 in 3).
	rounds := 1
	if c.racy && expect[c.name].tsanMay {
		rounds = 3
	}
	for round := 0; round < rounds && (round == 0 || r.caught == 0); round++ {
		r.runSeeds(t, dir, c)
	}
	return r
}

// runSeeds runs c under race detection in each of corpusSeeds, adding to r.
func (r *result) runSeeds(t *testing.T, dir string, c corpusCase) {
	for _, seed := range corpusSeeds {
		r.seeds++
		hit := false
		reps, ru := runChildProc(t, dir, c, "sim", seed, 0)
		for _, rep := range reps {
			r.reports++
			v := ru.Classify(rep)
			if !v.Keep {
				continue
			}
			r.kept++
			if c.racy && isPlanted(c, rep, v) {
				hit = true
				continue
			}
			r.falseAlarms[reportKey(rep, v)]++
		}
		if hit {
			r.caught++
		}
	}
}

// runChildProc runs one child and returns its reports, removing its log.
func runChildProc(t *testing.T, dir string, c corpusCase, mode string, seed uint64, try int) ([]racereport.Report, racereport.Rules) {
	base := filepath.Join(dir, fmt.Sprintf("%s-%s-%d-%d", strings.NewReplacer("/", "_", "+", "_").Replace(c.name), mode, seed, try))
	cmd := exec.Command(os.Args[0], "-test.run=^TestRaceCorpus$", "-test.count=1")
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, sched.RaceEnv+"=") && !strings.HasPrefix(e, "GORACE=") && !strings.HasPrefix(e, "GOMAXPROCS=") {
			env = append(env, e)
		}
	}
	env = append(env, corpusEnv+"="+c.name+"@"+mode+"@"+fmt.Sprint(seed),
		"GORACE=log_path="+base+" halt_on_error=0 history_size=7 atexit_sleep_ms=50")
	if mode == "sim" {
		env = append(env, sched.RaceEnv+"=1", "GOMAXPROCS=1") // one P, as the workers run
	}
	cmd.Env = env
	out, _ := cmd.CombinedOutput() // a child that reported a race exits 66
	ru := rules
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "CORPUSERR") {
			t.Errorf("%s %s seed %d: %s", c.name, mode, seed, l)
		}
		if p, ok := strings.CutPrefix(l, "CORPUSDEV "); ok {
			ru.DeviceTypes = append(ru.DeviceTypes, p)
		}
	}
	files, _ := filepath.Glob(base + ".*")
	var reps []racereport.Report
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		reps = append(reps, racereport.Parse(string(b))...)
		os.Remove(f)
	}
	return reps, ru
}

func runChild(spec string) {
	parts := strings.Split(spec, "@")
	name, mode := parts[0], parts[1]
	var seed uint64
	fmt.Sscan(parts[2], &seed)
	var c *corpusCase
	for _, x := range allCases() {
		if x.name == name {
			c = &x
			break
		}
	}
	if c == nil {
		fmt.Printf("CORPUSERR no case %q\n", name)
		return
	}
	switch mode {
	case "real":
		dir, _ := os.MkdirTemp("", "racecorpus")
		defer os.RemoveAll(dir)
		c.prog(realworld.New(realworld.Options{Dir: dir}))
	case "plain":
		c.plain()
	case "sim", "plainsim":
		if c.fake != nil {
			r := dsttest.RunSeed(seed, fakeOpts, c.fake, nil)
			if r.Err != nil {
				fmt.Printf("CORPUSERR %v\n", strings.ReplaceAll(r.Err.Error(), "\n", " | "))
			}
			return
		}
		if c.plant != "" {
			plant(c.plant)
		}
		run := func() {
			opts := simworld.Options{Seed: seed}
			if c.userNet {
				opts.NewNet = func(env *devenv.Env) device.Network { return hubnet.New(env, hubnet.Bugs{}) }
			}
			if c.check != nil && mode == "plainsim" {
				opts.AfterStep = c.check
			}
			// Under race detection the verdict is the race pass's: dsttest
			// runs it without the callbacks between steps (betweenSteps,
			// [race-two-pass]), so a check (kind 2c) doesn't run in it.
			s := simworld.New(opts)
			var mo simworld.MachineOptions
			if c.mo != nil {
				c.mo(&mo)
			}
			s.AddMachine("main", mo)
			r := s.Run(c.prog)
			if r.Err != nil {
				fmt.Printf("CORPUSERR %v\n", strings.ReplaceAll(r.Err.Error(), "\n", " | "))
			}
			for _, p := range s.DeviceTypes() { // the filter's device types, as dsttest's race pass records them
				fmt.Printf("CORPUSDEV %s\n", p)
			}
			s.Release()
		}
		if c.parallel {
			var wg sync.WaitGroup
			for range 2 {
				wg.Add(1)
				go func() { defer wg.Done(); run() }()
			}
			wg.Wait()
		} else {
			run()
		}
	}
}

// Planted kit races (kind 3-conc), through the scheduler's test-only
// hooks (sched.RacePlant):
//
//   - watch: the stall watcher reads a word the loop writes after every
//     step, with nothing ordering them (a kit bug); watch-atomic: the
//     same through an atomic (its safe twin);
//   - global: every run's loop bumps a package-level counter as it
//     starts and after each step, unlocked, so two runs in parallel race
//     (a kit bug); global-locked: under a mutex (its safe twin).
var (
	plantSteps, plantSeen uint64
	plantStepsA           atomic.Uint64
	plantMu               sync.Mutex
	plantGlobal           int
	plantKind             string
)

func plant(kind string) {
	plantKind = kind
	sched.RacePlant.RunStart = plantRun
	sched.RacePlant.LoopStep = plantLoopStep
	sched.RacePlant.Watch = plantWatch
}

//go:noinline
func plantLoopStep() {
	switch plantKind {
	case "watch":
		plantSteps++
	case "watch-atomic":
		plantStepsA.Add(1)
	case "global", "global-locked":
		plantRun()
	}
}

//go:noinline
func plantWatch() {
	switch plantKind {
	case "watch":
		plantSeen += plantSteps
	case "watch-atomic":
		plantSeen += plantStepsA.Load()
	}
}

//go:noinline
func plantRun() {
	switch plantKind {
	case "global":
		plantGlobal++
	case "global-locked":
		plantMu.Lock()
		plantGlobal++
		plantMu.Unlock()
	}
}

// isPlanted reports whether rep is c's planted race: any pair of the two
// sides' names matches (c.planted, or both in the corpus's program files
// by default). A side's names: its attribution (attribute), and for
// device code (v, the filter's reading, when there is one) the device's
// own frame and the program's call it was made in.
func isPlanted(c corpusCase, rep racereport.Report, v racereport.Verdict) bool {
	if rep.Err != nil {
		return false
	}
	names := func(k int) []racereport.Frame {
		out := []racereport.Frame{attribute(rep.Accesses[k], rep.Goroutines)}
		if s := v.Sides[k]; s.Device {
			out = append(out, s.Top, s.Call)
		}
		return out
	}
	for _, a := range names(0) {
		for _, b := range names(1) {
			if c.planted != nil && c.planted(a, b) || c.planted == nil && isProgram(a) && isProgram(b) {
				return true
			}
		}
	}
	return false
}

// attribute is a race side's place: its first frame outside the standard
// library; for a hand-off (a range annotation recorded on the caller), the
// first frame past it that is neither the kit's nor a device's (the
// program's call), or, when the caller shows no frame, where its
// goroutine was created in the program.
func attribute(a racereport.Access, gs map[int]racereport.Goroutine) racereport.Frame {
	handoff, adapter := false, false
	for i, f := range a.Frames {
		if i == 0 && racereport.HandOff(f) {
			handoff = true
			continue
		}
		if rules.Adapter(f) {
			adapter = true // passed over as net/http's would be (racereport's [race-adapter-frames])
			continue
		}
		if f.Std() || f.File == "<autogenerated>" {
			// <autogenerated>: a method value's or an interface's
			// wrapper (Deposit-fm), no code of anyone's own. Go 1.27's
			// single-result map read reports its access at
			// mapaccess2's caller pc inside mapaccess1, so the method
			// doing the read is missing and its wrapper is next.
			continue
		}
		if handoff && (rules.KitFrame(f) || isDev(f)) || adapter && rules.KitFrame(f) {
			continue
		}
		return f
	}
	if handoff {
		for _, f := range gs[a.Goroutine].Created {
			if isProgram(f) || isDev(f) {
				return f
			}
		}
	}
	return racereport.Frame{}
}

// reportKey names a kept report by its two sides.
func reportKey(rep racereport.Report, v racereport.Verdict) string {
	if rep.Err != nil {
		return "unparsed report"
	}
	side := func(k int) string {
		s := v.Sides[k]
		out := rep.Accesses[k].Op + " " + s.Top.Short()
		if s.Device {
			out += " (device code, call " + s.Call.Short() + ")"
		}
		if g := rep.Goroutines[rep.Accesses[k].Goroutine]; len(g.Created) > 0 {
			out += " [g created at " + g.Created[0].Func + "]"
		}
		return out
	}
	return side(0) + "  vs  " + side(1)
}

// Verifies: [race-pool-edge]
// Fails if: a dst.Pool Put isn't ordered before the Get that returns the
// object on another goroutine under race detection (the safe case reports
// a race: a false alarm), or a write after Put isn't reported (the racy
// case missed); either case's plain -race reference (the real World's
// sync.Pool) disagrees. (Hand-broken: the two annotations in dst/pool.go
// off -> the safe case's false alarm, 3 of 3 seeds.)
func TestRacePoolEdge(t *testing.T) {
	edgeCases(t, func(name string) bool { return strings.Contains(name, "/pool-") })
}

// Verifies: [race-timer-chan-edge]
// Fails if: the receive of a timer's or ticker's value (plain, select)
// isn't ordered after its Reset under race detection (a safe case's
// false alarm), or a write after the arming (Reset, After, Tick) isn't
// reported (a racy case missed); or a plain -race reference disagrees.
// (Hand-broken: TrySendTimer's token dropped -> the safe cases' false
// alarms.)
func TestRaceTimerChanEdge(t *testing.T) {
	edgeCases(t, func(name string) bool {
		for _, k := range []string{"/timer-", "/ticker-", "/after-write", "/tick-write"} {
			if strings.Contains(name, k) {
				return true
			}
		}
		return false
	})
}

// edgeCases runs the kind-1 cases picked by name: racy ones caught in
// every seed, none with a false alarm.
func edgeCases(t *testing.T, pick func(name string) bool) {
	dir := t.TempDir()
	n := 0
	for _, c := range allCases() {
		if c.kind != "1e" || !pick(c.name) {
			continue
		}
		n++
		r := runCase(t, dir, c)
		if c.racy && r.caught != r.seeds {
			t.Errorf("%s: %s, want caught in every seed", c.name, r.verdict())
		}
		if len(r.falseAlarms) > 0 {
			t.Errorf("%s: %s: %v", c.name, r.verdict(), r.falseAlarms)
		}
	}
	if n == 0 {
		t.Fatal("no case picked")
	}
}

// Verifies: [race-loop-no-task-clock] (the corpus's deadline cases)
// Fails if: a task that used a deadline context (Done, Cause, AfterDone, a
// std child) before its deadline has its write unreported against a later
// task's read; or a plain -race reference disagrees. (Hand-broken: the
// deadline's cancel back on the loop -> all four missed.)
func TestRaceDeadlineRuleL(t *testing.T) {
	edgeCases(t, func(name string) bool { return strings.Contains(name, "/deadline-") })
}

// Verifies: [race-afterdone-edge]
// Fails if: an AfterDone callback isn't ordered after its registration
// (the safe cases' false alarm: the registrar's earlier write) or after
// another task's registration made before the cancel; or a write after
// the registration, or by the canceller after the cancel with a
// registration after it, isn't reported; or a plain -race reference
// disagrees. (Hand-broken: the spawned callback acquiring the context's
// token at its first act, as round 2 had it -> racy/afterdone-
// registration-after-cancel missed 0/3; a fresh token per registration in
// place of the context's -> safe/afterdone-other-registrar-before-cancel's
// false alarm, 3 of 3 seeds.)
func TestRaceAfterDoneEdge(t *testing.T) {
	edgeCases(t, func(name string) bool {
		return strings.Contains(name, "/afterdone-registrar") || strings.Contains(name, "/afterdone-registration") || strings.Contains(name, "/afterdone-other-registrar")
	})
}

// Verifies: [race-wg-add-wait]
// Fails if: a WaitGroup's Add from 0 unordered with a Wait that blocks
// isn't reported, or an Add ordered before the Wait is; or a plain -race
// reference disagrees. (Hand-broken: Add's read of the sema word off ->
// the racy case missed.)
func TestRaceWaitGroupAddWait(t *testing.T) {
	edgeCases(t, func(name string) bool { return strings.Contains(name, "/wg-") })
}

// Verifies: [race-chan-close-send]
// Fails if: a close unordered with a send (plain or a select's send arm)
// isn't reported, or a send ordered before the close is; or a plain -race
// reference disagrees. (Hand-broken: Close's write of the channel's word
// off -> both racy cases missed.)
func TestRaceChanCloseSend(t *testing.T) {
	edgeCases(t, func(name string) bool {
		return strings.Contains(name, "/chan-close-vs") || strings.Contains(name, "/chan-send-then-close")
	})
}

// Verifies: [race-zero-size-slots]
// Fails if: on a buffered channel of a zero-size element, a send isn't
// ordered after every earlier send (the semaphore idiom's false alarm,
// which plain -race doesn't report), or a write after a send isn't
// reported; or a plain -race reference disagrees. (Hand-broken: per-slot
// edges for zero-size elements -> the safe case's false alarm.)
func TestRaceZeroSizeSlots(t *testing.T) {
	edgeCases(t, func(name string) bool { return strings.Contains(name, "/structchan-") })
}

// Verifies: [race-iosync-eof]
// Fails if: a ReadAt at a file's tail (shorter than its buffer: io.EOF
// with bytes read) doesn't acquire ioSync, so a write ordered before the
// WriteAt it reads is reported (the safe case's false alarm), on the
// built-in disk or a user's; or a write after the WriteAt isn't reported;
// or a plain -race reference disagrees. (Hand-broken: the acquire for
// err == nil only -> both safe cases' false alarms.)
func TestRaceIOSyncEOF(t *testing.T) {
	edgeCases(t, func(name string) bool { return strings.Contains(name, "/iosync-readat-tail") })
}

// Verifies: [race-adapter-frames]
// Fails if: a handler's goroutine writing its ResponseWriter after the
// handler returned isn't reported against the server finishing the
// response (dsthttp's code read as the kit's and dropped), as plain
// -race reports it with net/http; or its twin, the write before the
// handler returns, is. (Hand-broken: adapter frames read as the kit's ->
// the racy case missed.)
func TestRaceAdapterFrames(t *testing.T) {
	edgeCases(t, func(name string) bool { return strings.Contains(name, "/http-handler-") })
}

// Verifies: [race-corpus] (production's setup), [race-retire-kept]
// Fails if: run as a user's sweep runs it (dsttest.Options.Race: worker
// processes with history_size=0, the two passes, the worker's log reader
// and its per-seed verdict, one worker at a time for every case in turn),
// a program case of the corpus (kinds 1, 1e and 2a on the default
// devices, no false alarm pinned) doesn't get its pinned verdict: a racy
// case caught must fail its seed with a RaceError, any other must pass.
// (The corpus gate above runs each case in a child of its own, at
// history_size=7, in one pass: it can't see what the production path
// loses. Hand-broken: no retirement after a kept race ->
// racy/tick-write-after-arm passes, its stacks those of an earlier
// case's race in the same worker.)
func TestRaceCorpusProduction(t *testing.T) {
	var cases []corpusCase
	for _, c := range allCases() {
		switch {
		case c.kind != "1" && c.kind != "1e" && c.kind != "2a":
		case c.mo != nil || c.userNet || c.check != nil || c.plant != "" || c.parallel || c.fake != nil:
		case expect[c.name].fa:
		default:
			cases = append(cases, c)
		}
	}
	opts := dsttest.Options{Race: true, Seeds: len(cases), FirstSeed: 1, Parallel: 1, KeepGoing: true,
		FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	rep := dsttest.Sweep(t, opts, func(h *dsttest.Harness) {
		c := cases[h.Seed()-1]
		h.Host("dut", func(w *dst.World) { c.prog(w) })
	})
	failed := map[uint64]error{}
	for _, r := range rep.Failed {
		failed[r.Seed] = r.Err
	}
	caught, quiet := 0, 0
	for i, c := range cases {
		err := failed[uint64(i+1)]
		var re *dsttest.RaceError
		want := c.racy && expect[c.name].caught
		switch got := errors.As(err, &re); {
		case got != want:
			t.Errorf("%s (seed %d): race failure %v, want %v (the seed's error: %v)", c.name, i+1, got, want, err)
		case err != nil && !got:
			t.Errorf("%s (seed %d): failed otherwise: %v", c.name, i+1, err)
		case got:
			caught++
		default:
			quiet++
		}
	}
	t.Logf("production's setup: %d program cases in one worker: %d failed by their race, %d quiet", len(cases), caught, quiet)
}
