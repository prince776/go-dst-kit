package dsttest

import (
	"fmt"
	"runtime"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
)

// leakJoins joins a seed's own failure to the leak findings that travel
// with it in a joined LeakError's text. The seed's own failure goes
// first, so the joined failure's first line -- its Signature -- is the
// seed's own failure's: exploration, shrinking and dstbench count
// signatures, and a finding must not hijack the seed's.
const leakJoins = "\nThe seed also made leak findings:\n"

// LeakError fails a seed whose leak detection (Options.Leaks, -dst.leaks;
// Options.LeaksAtExit, -dst.leaksatexit) found handles: files, locks,
// connections, listeners or packet connections a process opened through
// its World and then dropped while still open, so that nobody can ever
// close them (Leaks), or that were still open when their process exited
// cleanly (LeaksAtExit). Message is the report: each finding on its line
// with its kind, the name the program asked for, the host and incarnation
// and the open site, in an order that doesn't vary between runs of the
// seed.
//
// When the seed also failed on its own (a deadlock, a check, a panic),
// that failure decides the Kind and stays the seed's story: Unwrap
// returns it, the message shows both with the seed's own failure first,
// and the failure's Signature stays its own. Only an otherwise clean
// seed's Kind is "leak".
type LeakError struct {
	Message string
	err     error // the seed's own failure, if it had one
}

func (e *LeakError) Error() string {
	if e.err == nil {
		return e.Message
	}
	return e.err.Error() + leakJoins + e.Message
}

func (e *LeakError) Unwrap() error { return e.err }

// leakStats are one seed's leak-detection numbers, for the seed's record
// and the sweep's summary line. They cross the worker pipe in a
// resultRecord.
type leakStats struct {
	On     bool // the seed ran with leak detection
	AtExit bool // ... including LeaksAtExit
	Leaked int  // handles dropped while open
	Exit   int  // handles left open at a clean exit (LeaksAtExit only)
	Open   int  // handles tracked as open at the run's end (one leaked at the seed's end included; one leaked at an incarnation's end is no longer open)
	Closed int  // handles closed over the run
	Capped bool // the registry hit its cap: handles past it went unregistered, so findings past it may be missed
	Cap    int  // the cap
}

// leakCapNote is the report's closing line when the registry hit its cap.
const leakCapNote = "note: the run's handle registry hit its cap (%d): handles opened past it were not tracked, so leaks among them may be missed"

// leakCheck is the end-of-run leak detection ([leaks-unreachable-while-open]):
// after the run, runtime.GC twice (a sync.Pool's victim cache survives one
// collection), then every registry entry still open whose handle is no
// longer reachable is a leak, and with atExit every entry a clean exit
// left open is one too. It returns the report ("" for none) and the
// numbers. The run is over but not yet released (Release drops the
// scheduler's pending timers, and a handle only a timer callback reaches
// is not a leak): the collections can't change what the run did.
//
// The report is a pure function of the findings, sorted by open site,
// name, kind, host and incarnation -- never by address or registration
// order -- so one seed gives one text, in this process or a worker's.
func leakCheck(reg *resourcetrack.Registry, atExit bool) (string, leakStats) {
	st := leakStats{On: true, AtExit: atExit}
	if reg == nil {
		return "", st
	}
	runtime.GC()
	runtime.GC()
	rs := reg.Stats()
	st.Open, st.Closed, st.Capped, st.Cap = rs.Open, rs.Closed, rs.Capped, rs.Cap
	// The entries judged at incarnation ends, and the open ones now.
	unreachable := resourcetrack.Unreachable(append(reg.LeakedEntries(), reg.OpenEntries()...))
	var exits []resourcetrack.Finding
	if atExit {
		exits = resourcetrack.OpenAtExit(reg.ExitedEntries())
	}
	for _, f := range unreachable {
		st.Leaked += f.Count
	}
	for _, f := range exits {
		st.Exit += f.Count
	}
	note := ""
	if st.Capped {
		note = fmt.Sprintf(leakCapNote, st.Cap)
	}
	return resourcetrack.Report(unreachable, exits, note), st
}
