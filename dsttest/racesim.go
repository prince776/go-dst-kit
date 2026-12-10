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

// raceSimCheck reads the reports the seed's run added and returns the
// program's as a RaceError (nil if none).
func raceSimCheck(h *Harness, m raceMark, seed uint64) error {
	if !m.on {
		return nil
	}
	f, err := os.Open(m.file)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // no report yet in this process
		}
		return &RaceError{Seed: seed, Report: "[race] the race log couldn't be read: " + err.Error()}
	}
	defer f.Close()
	buf, err := readFrom(f, m.offset)
	if err != nil {
		return &RaceError{Seed: seed, Report: "[race] the race log couldn't be read: " + err.Error()}
	}
	// Keep the log small: the seed's reports are read. (The race runtime
	// may write its next report at its old offset: a hole, no disk.)
	os.Truncate(m.file, 0)
	reps := racereport.Parse(buf)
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
			return "the scheduler"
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
