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
// at its end. A kept report stops the run at once (errRaceStop), so a hot
// race costs the rest of one seed, not a sweep.
type raceWatch struct {
	m      raceMark
	readTo int64 // the log is read up to here: every report before it is in reps
	reps   []racereport.Report
	err    error // the log couldn't be read
}

// errRaceStop is the run's failure when the filter kept a report: the
// seed's result is the RaceError raceWatch.check then builds.
var errRaceStop = errors.New("dsttest: the race filter kept a report")

// read parses the reports written since the last read: whole reports
// only (one being written is left for the next read). Once all is read
// the log is truncated (the race runtime writes its next report at its
// own offset: a hole, no disk).
func (w *raceWatch) read() {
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
	defer f.Close()
	buf, err := readFrom(f, w.readTo)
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
	w.reps = append(w.reps, racereport.Parse(text)...)
}

const raceSep = "=================="

// checker is the run's RaceCheck: nil unless the switch is on in a worker.
func (w *raceWatch) checker(h *Harness) func() error {
	if !w.m.on {
		return nil
	}
	return func() error { return w.poll(h) }
}

// poll is the sink's RaceCheck: errRaceStop once a report is kept.
func (w *raceWatch) poll(h *Harness) error {
	from := len(w.reps)
	w.read()
	if w.err != nil {
		return errRaceStop
	}
	ru := raceRules(h)
	for _, r := range w.reps[from:] {
		if ru.Classify(r).Keep {
			return errRaceStop
		}
	}
	return nil
}

// kitModule is the kit's module path (this package's, less "/dsttest").
var kitModule = strings.TrimSuffix(reflect.TypeOf(Harness{}).PkgPath(), "/dsttest")

// raceRules are the filter's rules for h's run: the kit's packages, and
// its devices' packages, read from their types.
func raceRules(h *Harness) racereport.Rules {
	ru := racereport.Rules{Kit: kitModule, KitUser: []string{"examples", "site"}, Devices: map[string]bool{}, DeviceTypes: map[string]bool{},
		KeepHarness: os.Getenv(raceHarnessEnv) == "1"}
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
	w.read()
	if w.err != nil {
		return &RaceError{Seed: seed, Report: "[race] the race log couldn't be read: " + w.err.Error()}
	}
	reps := w.reps
	ru := raceRules(h)
	s := h.sim.S
	counted := sched.RaceErrors() - m.count
	// The race detector's goroutine numbers aren't Go's: name them by who
	// held the baton when each report was made (its current access).
	owner := func(k int) string {
		if counted != len(reps) {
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
	byGoroutine := map[int][]struct {
		k    int
		name string
	}{}
	for k, r := range reps {
		if r.Err == nil {
			g := r.Accesses[0].Goroutine
			byGoroutine[g] = append(byGoroutine[g], struct {
				k    int
				name string
			}{k, owner(k)})
		}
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
		for _, e := range byGoroutine[a.Goroutine] {
			if e.k < k {
				best = e.name
			} else if best == "" && r.Goroutines[a.Goroutine].State == "running" {
				best = e.name + " (named by a later report)"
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
	stats := os.Getenv(raceStatsEnv)
	var statLines []string
	for k, r := range reps {
		v := ru.Classify(r)
		key := v.Sides[0].Frame.String() + " vs " + v.Sides[1].Frame.String()
		if stats != "" {
			verdict := "drop"
			if v.Keep {
				verdict = "KEEP"
			}
			statLines = append(statLines, fmt.Sprintf("seed=%d %s %s | %s", seed, verdict, key, v.Why))
		}
		if !v.Keep || seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, describeRace(r, v, func(side int) string { return nameOf(k, side, r) }))
	}
	if stats != "" && len(statLines) > 0 {
		if sf, err := os.OpenFile(stats, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			sf.WriteString(strings.Join(statLines, "\n") + "\n")
			sf.Close()
		}
	}
	if len(kept) == 0 {
		return nil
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
