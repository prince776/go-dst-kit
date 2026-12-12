package dsttest

// The race spike (Design A's filter), on in a -race build with
// DST_RACESIM=1, in worker processes only: each worker's race detector
// writes to a log file of its own (GORACE log_path, set by the
// coordinator), and after each seed the worker reads what that seed added.
// A report is the program's, and fails the seed as a RaceError ("[race]"),
// only when both accesses' first frames outside the standard library are
// outside the kit and the run's devices, and neither goroutine is the
// scheduler's own. Dropped reports never fail a seed; the coordinator
// doesn't count the worker's races itself under the switch.

import (
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// raceMark is where a seed's run began in the worker's race log.
type raceMark struct {
	on     bool
	file   string
	offset int64
	count  int // the process's report count then
}

func raceSimStart() raceMark {
	if !sched.RaceSim() || !execution.IsWorker() {
		return raceMark{}
	}
	if os.Getenv("DST_RACESIM_NOVERDICT") == "1" {
		// The race POC's seed-stability measurement: the switch's
		// execution, no race verdict (a seed ends as it would without it).
		return raceMark{}
	}
	base := os.Getenv(execution.RaceLogEnv)
	if base == "" {
		return raceMark{}
	}
	m := raceMark{on: true, file: base + "." + strconv.Itoa(os.Getpid()), count: sched.RaceErrors()}
	if fi, err := os.Stat(m.file); err == nil {
		m.offset = fi.Size()
	}
	return m
}

// raceWatch reads a seed's reports as the run goes (the sink polls it
// whenever the detector wrote one: sched.Options.RaceCheck) and once more
// at its end, classifying each as it is read. A kept report stops the run
// at once (errRaceStop), so a hot race costs the rest of one seed, not a
// sweep. It keeps only the kept reports and each report's current
// goroutine (to name the other side): a raft seed writes thousands.
//
// Nothing here may use fmt or anything else that keeps a sync.Pool: the
// poll runs on the sink, with its sync hidden, and a pooled buffer put
// back there is taken by a task with no edge, a race the detector reports
// (and pays for) in the task's fmt.Sprintf.
type raceWatch struct {
	m      raceMark
	readTo int64 // the log is read up to here
	n      int   // reports read
	gs     []int // each report's current access's detector goroutine (-1: unread)
	kept   []keptRace
	stop   bool  // a kept report was read
	err    error // the log couldn't be read
	stats  *os.File
	seed   uint64
	dumped int
}

type keptRace struct {
	k int // the report's number in the seed
	r racereport.Report
	v racereport.Verdict
}

// errRaceStop is the run's failure when the filter kept a report: the
// seed's result is the RaceError raceWatch.check then builds.
var errRaceStop = errors.New("dsttest: the race filter kept a report")

// read parses and classifies the reports written since the last read:
// whole reports only (one being written is left for the next read). Once
// all is read the log is truncated (the race runtime writes its next
// report at its own offset: a hole, no disk).
func (w *raceWatch) read(h *Harness) {
	if w.err != nil {
		return
	}
	if w.readTo == 0 {
		w.readTo = w.m.offset
	}
	f, err := os.Open(w.m.file)
	if err != nil {
		if !os.IsNotExist(err) {
			w.err = err
		}
		return // no report yet in this process
	}
	buf, err := readFrom(f, w.readTo)
	f.Close()
	if err != nil {
		w.err = err
		return
	}
	z := len(buf) - len(strings.TrimLeft(buf, "\x00")) // the hole a truncation left
	n := len(buf)
	if strings.Count(buf[z:], raceSep)%2 == 1 {
		n = z + strings.LastIndex(buf[z:], raceSep) // it opens a report still being written
	}
	text := buf[z:n]
	w.readTo += int64(n)
	if n == len(buf) {
		os.Truncate(w.m.file, 0)
	}
	reps := racereport.Parse(text)
	if len(reps) == 0 {
		return
	}
	ru := raceRules(h)
	var stat strings.Builder
	for _, r := range reps {
		k := w.n
		w.n++
		g := -1
		if r.Err == nil {
			g = r.Accesses[0].Goroutine
		}
		w.gs = append(w.gs, g)
		v := ru.Classify(r)
		if v.Keep {
			w.kept = append(w.kept, keptRace{k, r, v})
			w.stop = true
		}
		if w.stats != nil {
			verdict := "drop "
			if v.Keep {
				verdict = "KEEP "
			}
			stat.WriteString("seed=" + strconv.FormatUint(w.seed, 10) + " " + verdict + v.Sides[0].Frame.String() + " vs " + v.Sides[1].Frame.String() + " | " + v.Why + "\n")
			if d := os.Getenv(raceDumpEnv); d != "" && w.dumped < 3 && strings.Contains(r.Text, d) {
				w.dumped++
				stat.WriteString("=== full report\n" + r.Text + "\n===\n")
			}
		}
	}
	if w.stats != nil {
		w.stats.WriteString(stat.String())
	}
}

const raceSep = "=================="

// checker is the run's RaceCheck: nil unless the switch is on in a worker.
func (w *raceWatch) checker(h *Harness, seed uint64) func() error {
	if !w.m.on {
		return nil
	}
	w.seed = seed
	if p := os.Getenv(raceStatsEnv); p != "" {
		w.stats, _ = os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	}
	return func() error {
		w.read(h)
		if w.err != nil || w.stop {
			return errRaceStop
		}
		return nil
	}
}

// kitModule is the kit's module path (this package's, less "/dsttest").
var kitModule = strings.TrimSuffix(reflect.TypeOf(Harness{}).PkgPath(), "/dsttest")

// raceRules are the filter's rules for h's run: the kit's packages, and
// its devices' packages, read from their types.
func raceRules(h *Harness) racereport.Rules {
	ru := racereport.Rules{Kit: kitModule, KitUser: []string{"examples", "site"}, Devices: map[string]bool{}, DeviceTypes: map[string]bool{},
		KeepHarness: os.Getenv(raceHarnessEnv) == "1", Marked: os.Getenv("DST_AW_FILTER") != "pkg", Beside: os.Getenv("DST_AW_BESIDE") == "1", Loops: os.Getenv("DST_AW_LOOPSEEN") == "1", StdShared: os.Getenv("DST_AW_STDRULE") == "1"}
	if ru.Marked {
		return ru // race POC AW: device code is told by its marker frames, not its package
	}
	for _, v := range h.sim.DeviceValues() {
		t := reflect.TypeOf(v)
		for t != nil && t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t != nil && t.PkgPath() != "" {
			ru.Devices[t.PkgPath()] = true
			name, _, _ := strings.Cut(t.Name(), "[")
			ru.DeviceTypes[t.PkgPath()+"."+name] = true
		}
	}
	return ru
}

// check reads the rest of the seed's reports and returns the program's
// as a RaceError (nil if none).
func (w *raceWatch) check(h *Harness, seed uint64) error {
	m := w.m
	if !m.on {
		return nil
	}
	w.read(h)
	if w.stats != nil {
		w.stats.Close()
		w.stats = nil
	}
	if w.err != nil {
		return &RaceError{Seed: seed, Report: "[race] the race log couldn't be read: " + w.err.Error()}
	}
	if len(w.kept) == 0 {
		return nil
	}
	s := h.sim.S
	counted := sched.RaceErrors() - m.count
	// The race detector's goroutine numbers aren't Go's: name them by who
	// held the baton when each report was made (its current access).
	owner := func(k int) string {
		if counted != w.n {
			return "?"
		}
		t, loop, ok := s.RaceOwner(m.count + k + 1)
		switch {
		case !ok:
			return "?"
		case loop:
			return "the scheduler (its loop or a callback between steps)"
		}
		return t.String()
	}
	nameOf := func(k, side int, r racereport.Report) string {
		a := r.Accesses[side]
		if a.Main {
			return "the main goroutine"
		}
		if side == 0 {
			return owner(k)
		}
		// The previous access: the latest report before this one whose
		// current access was by the same goroutine; else a later one, if
		// the goroutine was still running (the detector reuses a finished
		// goroutine's number).
		best := ""
		for j, g := range w.gs {
			if g != a.Goroutine {
				continue
			}
			if j < k {
				best = owner(j)
			} else if best == "" && r.Goroutines[a.Goroutine].State == "running" {
				best = owner(j) + " (named by a later report)"
				break
			}
		}
		if best == "" {
			return "?"
		}
		return best
	}
	var kept []string
	seen := map[string]bool{}
	for _, kr := range w.kept {
		key := kr.v.Sides[0].Frame.String() + " vs " + kr.v.Sides[1].Frame.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, describeRace(kr.r, kr.v, func(side int) string { return nameOf(kr.k, side, kr.r) }))
	}
	note := "\n(races between two accesses in _test.go files, the harness's own, are dropped; " + raceHarnessEnv + "=1 keeps them)"
	if os.Getenv(raceHarnessEnv) == "1" {
		note = "\n(" + raceHarnessEnv + "=1: races between two accesses in _test.go files are kept)"
	}
	return &RaceError{Seed: seed, Report: strings.Join(kept, "\n") + note}
}

// replayVerbose: in a worker under the switch, the job is a replay with
// -dst.v (the worker has the test process's flags), whose event log goes
// back with the result.
func replayVerbose() bool {
	return sched.RaceSim() && execution.IsWorker() && *flagVerbose && (*flagSeed != 0 || *flagPath != "")
}

// raceHarnessEnv keeps races between two test-file accesses (the
// harness's own), which the filter drops by default.
const raceHarnessEnv = "DST_RACESIM_HARNESS"

// raceDumpEnv (spike measurement): the stats file also gets the full text
// of the first three reports of a seed that contain this text.
const raceDumpEnv = "DST_RACESIM_DUMP"

// raceStatsEnv names a file each worker appends one line per report to
// (kept or dropped, and why): the spike's measurements.
const raceStatsEnv = "DST_RACESIM_STATS"

func readFrom(f *os.File, off int64) (string, error) {
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if fi.Size() <= off {
		return "", nil
	}
	b := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(b, off); err != nil {
		return "", err
	}
	return string(b), nil
}

// describeRace is a kept report: each side's goroutine (host, process,
// task) and its stack, the program's frames and the kit's above them.
func describeRace(r racereport.Report, v racereport.Verdict, name func(side int) string) string {
	var b strings.Builder
	if r.Err != nil {
		fmt.Fprintf(&b, "[race] a race report the filter couldn't read (%v): kept\n%s", r.Err, r.Text)
		return b.String()
	}
	fmt.Fprintf(&b, "[race] data race at %s:", r.Accesses[0].Addr)
	for side, a := range r.Accesses {
		fmt.Fprintf(&b, "\n  %s by %s (race detector goroutine %d):", strings.ToLower(a.Op), name(side), a.Goroutine)
		if a.Unrestored {
			b.WriteString("\n    [the race detector couldn't restore this stack]")
		}
		for _, fr := range a.Frames {
			if strings.HasSuffix(fr.Func, "(*Task).main") {
				break
			}
			fmt.Fprintf(&b, "\n    %s\n        %s:%d", fr.Func, fr.File, fr.Line)
		}
	}
	return b.String()
}

// raceSimQuietT stops the testing package counting the race detector's
// reports against tb and its parents, in a worker under the switch: the
// worker's verdict on its races is the filter's (raceSimCheck), and
// testing's own check (Failed calls checkRaces, which fails the test on
// any new report) would turn the kit's dropped reports into a failed T,
// which dsttest takes for the seed's ([outer-tb-flip]). It sets
// testing.common.lastRaceErrors to the most it can hold; a testing
// package without that field panics, loudly.
func raceSimQuietT(tb testing.TB) {
	if !sched.RaceSim() {
		return
	}
	v := reflect.ValueOf(realTB(tb))
	if v.Kind() != reflect.Pointer || v.IsNil() {
		panic("dsttest: the race spike can't reach the test's testing.common")
	}
	cur := v.Elem().FieldByName("common")
	for cur.IsValid() && cur.Kind() == reflect.Struct {
		f := cur.FieldByName("lastRaceErrors")
		if !f.IsValid() || f.Type() != reflect.TypeOf(atomic.Int64{}) {
			panic("dsttest: the race spike needs testing.common.lastRaceErrors (an atomic.Int64); this Go's testing package has none")
		}
		(*atomic.Int64)(unsafe.Pointer(f.UnsafeAddr())).Store(math.MaxInt64)
		p := cur.FieldByName("parent")
		if !p.IsValid() || p.IsNil() {
			return
		}
		cur = p.Elem()
	}
}
