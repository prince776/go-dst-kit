package dsttest

// Race detection's verdict (Options.Race, -dst.race; DESIGN-RACE §4.8,
// §4.9), in a worker process of a -race build. Each worker's race
// detector writes its reports to a log of its own (execution's
// Spawn.RaceLog: GORACE log_path, history_size=0). Each seed runs twice
// in its worker:
//
//   - the race pass, with no callbacks between steps (Always checks,
//     State and Progress functions, the heap check): a check reading the
//     program's state between steps spends the race detector's memory of
//     the words it reads, and the program's later race on them goes
//     unreported. After it the worker reads the reports the pass added,
//     classifies each (internal/racereport), and the reports the filter
//     keeps fail the seed with a RaceError;
//   - the invariant pass, the run as without race detection, whose
//     checks, failures and exploration signals are the seed's. The race
//     reports it adds are skipped.
//
// The seed fails if either pass does: its own failure first, the race
// joined after it as a detector's findings are ([race-two-pass]).

import (
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// raceRules are the filter's rules.
var raceRules = racereport.KitRules()

// raceRulesFor are the filter's rules for a run whose devices are in
// pkgs: their packages are device code ([race-device-package]), except
// the package under test (and its external test package), whose code is
// the program's whatever device it also holds.
func raceRulesFor(pkgs []string) racereport.Rules {
	ru := raceRules
	for _, p := range pkgs {
		if p != testPkg && p != testPkg+"_test" {
			ru.Devices = append(ru.Devices, p)
		}
	}
	return ru
}

// testPkg is the package under test: a test binary's build information
// names it as its path, with ".test" appended.
var testPkg = func() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		return strings.TrimSuffix(bi.Path, ".test")
	}
	return ""
}()

// raceStats is a seed's race-detection numbers: its race pass's reports,
// how many the filter kept, and the dropped ones by class. It crosses the
// worker pipe in the result record.
type raceStats struct {
	On      bool
	Reports int
	Kept    int
	Dropped map[string]int // by racereport.Class
	Lost    int            // reports one of whose stacks was lost (kept or dropped)
}

// raceLog is a worker's race log (execution.RaceLogFile), read up to
// readTo.
type raceLog struct {
	file   string
	readTo int64
}

// workerRaceLog is this process's race log: nil unless it is a worker
// with race detection on and a log.
var workerRaceLog = func() *raceLog {
	if !sched.RaceSim() {
		return nil
	}
	if f := execution.RaceLogFile(); f != "" {
		return &raceLog{file: f}
	}
	return nil
}()

// raceVerdictOn reports whether seeds run here get the race verdict.
func raceVerdictOn() bool { return workerRaceLog != nil }

// raceSep opens and closes each report in the log.
const raceSep = "==================\n"

// skip moves past what the log holds: those reports are no seed's
// verdict (an invariant pass's, a recording rerun's, a run the test
// made before its sweep).
func (l *raceLog) skip() {
	l.read(func(r racereport.Report) {
		if raceRules.Classify(r).Keep {
			raceRetire.Store(true) // its stacks would hide a later seed's same race
		}
	})
}

// raceRetire: a report the filter keeps was made in this worker, which
// must not serve another seed ([race-retire-kept]): the race runtime
// reports a pair of access stacks once per process (GORACE
// suppress_equal_stacks, kept on for its cost), so a later seed's same
// race would go unreported. A dropped pair needs nothing: its stacks
// decide its verdict, which would be the same.
var raceRetire atomic.Bool

// read hands each whole report written since the last read to each (nil:
// discards them), reading the log in pieces. Once all is read the log is
// truncated: the race runtime writes its next report at its own offset (a
// hole before it, no disk), so readTo stays right.
func (l *raceLog) read(each func(racereport.Report)) error {
	f, err := os.Open(l.file)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // no report yet in this process
		}
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	// A size below readTo is the log as read() truncated it, with nothing
	// written since: the race runtime writes at its own offset, which is
	// at least readTo, so readTo stays. (Resetting it to 0 here made the
	// next read scan the whole hole before that offset: a per-seed cost
	// growing with the worker's age, REVIEW-B F8.)
	if each == nil {
		l.readTo = max(l.readTo, fi.Size())
	} else {
		const piece = 8 << 20
		buf := make([]byte, piece)
		var pending string
		off := l.readTo
		for {
			n, rerr := f.ReadAt(buf, off)
			off += int64(n)
			pending += strings.TrimLeft(string(buf[:n]), "\x00")
			// Whole reports: each between an opening and a closing line.
			for {
				i := strings.Index(pending, raceSep)
				if i < 0 {
					pending = ""
					break
				}
				j := strings.Index(pending[i+len(raceSep):], raceSep)
				if j < 0 {
					pending = pending[i:]
					break
				}
				block := pending[i : i+len(raceSep)+j+len(raceSep)]
				for _, r := range racereport.Parse(block) {
					each(r)
				}
				pending = pending[i+len(raceSep)+j+len(raceSep):]
			}
			if rerr == io.EOF || n == 0 {
				break
			}
			if rerr != nil {
				return rerr
			}
		}
		l.readTo = off - int64(len(pending)) // a report still being written: next time
	}
	if fi2, err := f.Stat(); err == nil && fi2.Size() == l.readTo && l.readTo > 0 {
		os.Truncate(l.file, 0)
	}
	return nil
}

// raceVerdict reads the reports a seed's race pass added and returns its
// numbers and, when the filter kept any, the RaceError's report ("" when
// it kept none).
func (l *raceLog) verdict(rules racereport.Rules) (raceStats, string) {
	st := raceStats{On: true, Dropped: map[string]int{}}
	type kept struct {
		r racereport.Report
		v racereport.Verdict
	}
	var keep []kept
	seen := map[string]bool{}
	distinct := 0
	err := l.read(func(r racereport.Report) {
		st.Reports++
		v := rules.Classify(r)
		if v.Lost {
			st.Lost++
		}
		if !v.Keep {
			st.Dropped[string(v.Class)]++
			return
		}
		st.Kept++
		raceRetire.Store(true)
		key := v.Sides[0].Top.String() + " " + v.Sides[0].Call.String() + " vs " + v.Sides[1].Top.String() + " " + v.Sides[1].Call.String()
		if seen[key] {
			return
		}
		seen[key] = true
		distinct++
		if len(keep) < raceShown {
			keep = append(keep, kept{r, v})
		}
	})
	if err != nil {
		st.Kept++
		return st, "race detection couldn't read this worker's race log (" + err.Error() + "): the seed's races are unknown\n" + raceVerdictLine(st)
	}
	if st.Kept == 0 {
		return st, ""
	}
	var b strings.Builder
	for i, k := range keep {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(describeRace(k.r, k.v))
	}
	if distinct > len(keep) {
		fmt.Fprintf(&b, "\n... and %d more races (distinct pairs of places) not shown", distinct-len(keep))
	}
	b.WriteString("\n" + raceVerdictLine(st))
	return st, b.String()
}

// raceShown is the most kept races a RaceError shows.
const raceShown = 8

// raceVerdictLine is the verdict's last line: the race pass's reports,
// those kept, those dropped by class, and lost stacks.
func raceVerdictLine(st raceStats) string {
	line := fmt.Sprintf("race detection: %d race reports in the seed's race pass, %d kept", st.Reports, st.Kept)
	if d := droppedList(st.Dropped); d != "" {
		line += "; dropped: " + d
	}
	if st.Lost > 0 {
		line += fmt.Sprintf("; %d with a stack the race detector lost (re-run with a larger history: GORACE=history_size=N, N up to 7)", st.Lost)
	}
	return line
}

// droppedClasses are the classes a report is dropped for, in the rules'
// order, with what the verdict line calls them.
var droppedClasses = []struct {
	class racereport.Class
	what  string
}{
	{racereport.DevicePair, "device code on both sides"},
	{racereport.KitGoroutine, "on the scheduler's goroutines"},
	{racereport.KitCode, "in the kit's code"},
	{racereport.Harness, "between test files"},
}

func droppedList(d map[string]int) string {
	var parts []string
	for _, c := range droppedClasses {
		if n := d[string(c.class)]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, c.what))
		}
	}
	return strings.Join(parts, ", ")
}

// describeRace is a kept report: a line naming its two sides (a device
// side by its own first frame, placed at the program's call), then each
// access's stack.
func describeRace(r racereport.Report, v racereport.Verdict) string {
	var b strings.Builder
	if r.Err != nil {
		fmt.Fprintf(&b, "data race (a report the filter couldn't read, kept: %v):\n%s", r.Err, r.Text)
		return b.String()
	}
	side := func(k int) string {
		a, s := r.Accesses[k], v.Sides[k]
		op := strings.ToLower(strings.TrimPrefix(a.Op, "Previous "))
		switch {
		case s.Owner == "lost":
			return op + " (its stack lost)"
		case s.Device && s.Call.Func != "":
			return op + " by device code " + s.Top.Short() + ", called from " + s.Call.Short()
		case s.Device:
			return op + " by device code " + s.Top.Short()
		}
		return op + " by " + s.Top.Short()
	}
	fmt.Fprintf(&b, "data race: %s vs %s", side(0), side(1))
	for _, a := range r.Accesses {
		who := fmt.Sprintf("goroutine %d", a.Goroutine)
		if a.Main {
			who = "the main goroutine"
		}
		fmt.Fprintf(&b, "\n  %s at %s by %s:", a.Op, a.Addr, who)
		if a.Lost {
			b.WriteString("\n    [the race detector couldn't restore this stack: re-run with a larger history, GORACE=history_size=N, N up to 7]")
		}
		for i, f := range a.Frames {
			if f.Func == raceRules.Kit+"/internal/sched.(*Task).main" || i == 40 {
				break
			}
			fmt.Fprintf(&b, "\n    %s\n        %s:%d", f.Func, f.File, f.Line)
		}
	}
	return b.String()
}

// raceSeed runs one seed's two passes in a worker with the race verdict
// (raceVerdictOn), and returns the invariant pass's result with the race
// pass's verdict joined to its failure.
func raceSeed(run func(o Options) Result, o Options) Result {
	l := workerRaceLog
	l.skip()
	ro := o
	ro.racePass = true
	rp := run(ro)
	st, report := l.verdict(raceRulesFor(rp.devPkgs))
	res := run(o)
	l.skip()
	res.race = st
	own := res.Err
	if own == nil && rp.Err != nil {
		// The passes differ: the run without the callbacks between steps
		// failed and the run with them didn't.
		own = fmt.Errorf("dsttest: the seed's race pass (race detection runs each seed twice, the first time without the callbacks between steps: Always, State, Progress, the heap check) failed, and its invariant pass didn't: %w", rp.Err)
	}
	if report != "" {
		own = &RaceError{Seed: res.Seed, Report: report, err: own, filtered: true}
	}
	res.Err = own
	if res.Err != nil {
		res.Kind = failureOf(res.Err).Kind
	}
	return res
}

// raceJoins joins a seed's own failure to the data races race detection
// kept (Options.Race).
const raceJoins = "\nThe seed also made data races (race detection):\n"

// withoutRace is err less race detection's findings (a filtered
// RaceError's): a rerun's verdict on races may differ, the race detector
// reporting a pair of places once per process.
func withoutRace(err error) error {
	parts, own := peelFindings(err)
	if len(parts) == 0 {
		return err
	}
	var kept error = own
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i].Kind != "race" {
			kept = joinFinding(kept, parts[i].Kind, parts[i].Message)
		}
	}
	return kept
}

// raceQuietT stops the testing package counting the race detector's
// reports against tb and its parents, in a worker with the race verdict:
// the verdict on its races is the filter's, and testing's own check
// (Failed calls checkRaces, which fails the test on any new report)
// would turn the kit's dropped reports into a failed T, which dsttest
// takes for the seed's ([outer-tb-flip]). It sets
// testing.common.lastRaceErrors to the most it can hold. A testing
// package without that field never gets here: the sweep failed before
// any seed (raceConfigErr, [race-testing-field]); the error is for a tb
// that isn't a test's own (it never is in a worker).
func raceQuietT(tb testing.TB) error {
	if !raceVerdictOn() {
		return nil
	}
	if why := raceTestingErr(raceTestingType); why != "" {
		return raceUnsupported(why)
	}
	v := reflect.ValueOf(realTB(tb))
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("race detection can't reach the test's testing.common (a %T)", tb)
	}
	cur := v.Elem().FieldByName("common")
	for cur.IsValid() && cur.Kind() == reflect.Struct {
		f := cur.FieldByName("lastRaceErrors")
		(*atomic.Int64)(unsafe.Pointer(f.UnsafeAddr())).Store(math.MaxInt64)
		p := cur.FieldByName("parent")
		if p.IsNil() {
			return nil
		}
		cur = p.Elem()
	}
	return nil
}

// raceTestingType is the testing package's T, whose common raceQuietT
// reaches (a variable for the tests of raceConfigErr).
var raceTestingType = reflect.TypeOf((*testing.T)(nil)).Elem()

// raceTestingErr is why the testing package's T (ty) can't host race
// detection's verdict, "" if it can: raceQuietT needs testing.common's
// unexported lastRaceErrors (an atomic.Int64) and parent (a *common),
// which a Go release may rename or drop ([race-testing-field]).
func raceTestingErr(ty reflect.Type) string {
	if ty.Kind() != reflect.Struct {
		return "testing.T isn't a struct"
	}
	c, ok := ty.FieldByName("common")
	if !ok || c.Type.Kind() != reflect.Struct {
		return "testing.T has no field common (a struct)"
	}
	if f, ok := c.Type.FieldByName("lastRaceErrors"); !ok || f.Type != reflect.TypeOf(atomic.Int64{}) {
		return "testing.common has no field lastRaceErrors (an atomic.Int64)"
	}
	if f, ok := c.Type.FieldByName("parent"); !ok || f.Type != reflect.PointerTo(c.Type) {
		return "testing.common has no field parent (a *testing.common)"
	}
	return ""
}

func raceUnsupported(why string) error {
	return fmt.Errorf("race detection (-dst.race) isn't supported with this Go version's testing package: %s", why)
}

// raceConfigErr is why a sweep asking for race detection can't have it
// in its workers, checked before any seed or worker starts (newRunner),
// so an unsupported testing package fails the sweep once, never a worker
// with a panic ([race-testing-field]). nil without race detection in the
// workers (not asked for, or no -race build: raceNote says so).
func raceConfigErr(o Options) error {
	if !raceInWorkers(o) {
		return nil
	}
	if why := raceTestingErr(raceTestingType); why != "" {
		return raceUnsupported(why)
	}
	return nil
}

// raceSummary is a sweep's race-detection numbers over its seeds.
type raceSummary struct {
	On      bool
	Seeds   int
	Reports int
	Kept    int
	Failed  int // seeds the filter's kept reports failed
	Dropped map[string]int
	Lost    int
}

// raceLines is Run's race-detection line for a sweep when its seeds had
// it: the seeds, their race passes' reports, kept, dropped by class, and
// lost stacks ([race-verdict]). nil when none had it.
func raceLines(rep Report) []string {
	s := raceSummary{Dropped: map[string]int{}}
	for _, r := range rep.Results {
		if !r.race.On {
			continue
		}
		s.On = true
		s.Seeds++
		s.Reports += r.race.Reports
		s.Kept += r.race.Kept
		if r.race.Kept > 0 {
			s.Failed++
		}
		s.Lost += r.race.Lost
		for _, k := range slices.Sorted(maps.Keys(r.race.Dropped)) {
			s.Dropped[k] += r.race.Dropped[k]
		}
	}
	if !s.On {
		return nil
	}
	line := fmt.Sprintf("race detection: %d seeds, %d race reports in their race passes, %d kept (%d seeds failed by them)", s.Seeds, s.Reports, s.Kept, s.Failed)
	if d := droppedList(s.Dropped); d != "" {
		line += "; dropped: " + d
	}
	if s.Lost > 0 {
		line += fmt.Sprintf("; %d with a stack the race detector lost (re-run with a larger history: GORACE=history_size=N, N up to 7)", s.Lost)
	}
	return []string{line}
}

// betweenSteps is the run's callback between steps, f: none in a seed's
// race pass ([race-two-pass]).
func betweenSteps(o Options, f func() error) func() error {
	if o.racePass {
		return nil
	}
	return f
}
