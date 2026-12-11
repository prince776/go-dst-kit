package sched

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// The stall watcher: when a task holds the baton for StallWarn of wall
// time without a World operation, it finds that task's goroutine in a
// goroutine profile (by the run's label, which every task's goroutine
// carries, and by being the only one of the run's tasks not parked in the
// scheduler) and tells blocked from busy.
//
// Verified:
//   - [stall-warns-blocked] A task blocked outside the World (time.Sleep,
//     a select or channel receive on a real channel or timer, a raw lock
//     or WaitGroup, I/O) for StallWarn of wall time gets a warning naming
//     what it waits on and where; under StrictEscapes the run fails then.
//     It is seen within a fifth of StallWarn more (the watcher's tick).
//     Scope: a shorter real wait (a 10ms time.Sleep) slips under it;
//     dstlint is the static net for those, this the one for the waits
//     that stall.
//   - [stall-counts-from-the-baton] A step's held time (the stall
//     warnings', the watchdog's) counts from when its goroutine takes the
//     baton, not from the handoff: a goroutine handed the baton that the
//     OS hasn't run yet (a loaded machine) is neither warned of nor
//     failed, and a goroutine waiting in the scheduler's own wait for the
//     baton is never sampled as blocked outside the World.
//   - [watchdog-counts-cpu] A holder computing (or not found by the
//     sample) fails at Watchdog of wall time only if this process used
//     at least half the Watchdog in CPU while it held the baton, or once
//     it has held it watchdogBackstop (6) times the Watchdog: a goroutine
//     starved on a loaded machine isn't failed as looping, and one that
//     never yields still is. A holder blocked outside the World or in C
//     fails at the Watchdog as before, as does every holder where the
//     platform gives no CPU reading (js, wasip1, plan9). The CPU is the
//     process's: other runs in it (-dst.inprocess) and the garbage
//     collector count as the holder's, so it may fail as early as wall
//     time alone would, never earlier, and never later than the backstop.
//     Every watchdog failure says how much CPU the process used.
//   - [watchdog-race-scaled] The default Watchdog is raceSlowdown (5)
//     times longer in a -race build; one a caller sets is kept.
//   - [watchdog-names-kit-code] A watchdog failure whose holder computes
//     in go-dst-kit's own code (a device's crash, the injector) says so
//     and asks for a report, rather than blaming the test's code; its
//     time still counts (a loop in the kit must fail too).
//   - [busy-is-not-escape] A task computing (running or runnable in two
//     samples) is never called blocked; after BusyAfter it gets a "busy"
//     warning, which StrictEscapes never fails on: busy depends on the
//     machine's speed, and failing on it would make CI flaky.
//   - [in-c-is-escape] A task in a C call (cgo) for StallWarn gets an
//     "in C" warning, not a busy one, and under StrictEscapes the run
//     fails: C waits and computes in real time the seed doesn't control.
//   - [sample-is-the-step] A sample is taken as the stalled step's only
//     if that step is still holding the baton when the sample is done: a
//     slow sample (a process with many goroutines parked for good) never
//     warns of a step that ended meanwhile. Where this run is the only one
//     running in the process, the sample is a plain goroutine profile, a
//     tenth of a labelled one's cost (100ms vs 1s at 72000 goroutines).

// runIDs numbers schedulers, for their goroutines' profile label.
var runIDs atomic.Uint64

const runLabel = "dst.run"

// Warning is something a run did that may be an escape from the World,
// but isn't certainly one: the run went on.
type Warning struct {
	// Kind is "blocked" (waiting outside the World: an escape), "in C"
	// (in a cgo call: an escape the World can't see into) or "busy"
	// (computing for long, without a World operation).
	Kind string
	// What it waits on ("time.Sleep", "select", "chan receive", "lock or
	// WaitGroup", "I/O wait", "syscall"); "" for busy.
	What string
	// Task is the goroutine; Site the first frame of the program's (not
	// the runtime's or std's) it was in; Held how long it had the baton.
	Task  string
	Site  string
	Held  time.Duration
	Stack string
}

func (w Warning) String() string {
	if w.Kind == "in C" {
		return fmt.Sprintf("%s was in a C call (cgo) for %v of wall time, at %s: C code waits and computes in real time, which the seed doesn't control (an escape the World can't see into)", w.Task, w.Held.Round(time.Millisecond), w.Site)
	}
	if w.Kind == "busy" {
		return fmt.Sprintf("%s was busy for %v of wall time without a World operation, in %s (not an escape: a slow step)", w.Task, w.Held.Round(time.Millisecond), w.Site)
	}
	return fmt.Sprintf("%s was blocked outside the World for %v of wall time, in %s at %s: it waits in real time, which the seed doesn't control (an escape)", w.Task, w.Held.Round(time.Millisecond), w.What, w.Site)
}

// StallError fails a run under StrictEscapes: a task blocked outside the
// World, or in C.
type StallError struct{ Warning Warning }

func (e *StallError) Error() string { return e.Warning.String() + "\n" + e.Warning.Stack }

// stalls is a scheduler's stall-watch state.
type stalls struct {
	mu       sync.Mutex
	warnings []Warning
	seen     map[string]bool // Kind+Site already warned of
	labels   context.Context
	id       string
}

func (s *Scheduler) initStalls() {
	s.st.id = strconv.FormatUint(runIDs.Add(1), 10)
	s.st.labels = pprof.WithLabels(context.Background(), pprof.Labels(runLabel, s.st.id))
	s.st.seen = map[string]bool{}
}

// Warnings are the run's warnings, each site once.
func (s *Scheduler) Warnings() []Warning {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	return append([]Warning(nil), s.st.warnings...)
}

func (s *Scheduler) warn(w Warning) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	if k := w.Kind + " " + w.Site; !s.st.seen[k] {
		s.st.seen[k] = true
		s.st.warnings = append(s.st.warnings, w)
	}
}

// sample is the holder's goroutine as a profile sees it.
type sample struct {
	found   bool
	blocked bool
	inC     bool // in a cgo call
	kit     bool // site is go-dst-kit's own code, not the program's
	what    string
	site    string
	stack   string
}

// sampleHook, set by tests only, runs as a sample begins (to make one
// slow).
var sampleHook func()

// holderHook, set by tests only, replaces the holder's sample.
var holderHook func() sample

// cpuNow is the process's CPU time (processCPU; tests replace it).
var cpuNow = processCPU

// watchdogBackstop is how many times the Watchdog a computing holder may
// hold the baton while the process hardly uses CPU (starved, not looping)
// before it fails anyway ([watchdog-counts-cpu]). A variable for tests.
var watchdogBackstop = 6

// kitFrame reports whether fn is go-dst-kit's own code: its packages', but
// not its examples' or a test package's, which are programs under test.
func kitFrame(fn string) bool {
	const kit = "github.com/prince776/go-dst-kit/"
	return strings.HasPrefix(fn, kit) && !strings.HasPrefix(fn, kit+"examples/") && !strings.Contains(fn, "_test.")
}

// profBuf is the plain goroutine profile's buffer, kept between samples.
var (
	profMu  sync.Mutex
	profBuf []runtime.StackRecord
)

// sampleRequests, for tests: how many labelled samples watchers asked
// for, to set against how many profiles the sampler took.
var sampleRequests atomic.Int32

// sampleHolder finds the holder's goroutine: where this run is the only
// one running in the process, as the one task goroutine of any run
// outside the scheduler in a plain goroutine profile (cheap: no labels,
// no text); else, or when that isn't one goroutine (another run's
// holder the watchdog left running), by the run's label in a labelled
// one ([sample-is-the-step]).
func (s *Scheduler) sampleHolder() sample {
	if sampleHook != nil {
		sampleHook()
	}
	if holderHook != nil {
		return holderHook()
	}
	if loopsRunning.Load() == 1 {
		if sm, ok := plainSample(); ok {
			return sm
		}
	}
	sampleRequests.Add(1)
	return s.sharedLabelledSample()
}

// The shared sampler. A labelled goroutine profile is process-wide and
// costs the same however many runs read it (a stop-the-world and a stack
// walk of every goroutine, text with labels), so when several runs share
// the process (dst.inprocess, a test that runs seeds itself) their
// watchers take one profile between them, not one each: three concurrent
// runs at StallWarn would otherwise serialize three walks a tick on the
// stop-the-world, each amplifying the others, until a sample outlasts
// the step it was for and is dropped ([sample-is-the-step]) and a real
// stall is never warned of.
//
// One sampler goroutine exists while at least one watcher wants samples.
// A watcher registers (samplerRegister), which starts it on the first,
// and unregisters when its Run returns; the sampler stops when the last
// is gone. Each watcher requests a profile when its step crosses
// StallWarn; concurrent requests share the profile then in flight. A
// watcher reads only a profile whose stop-the-world started after its
// request (an earlier one may predate its step), and parses it for its
// own run's label.
var sampler = struct {
	mu       sync.Mutex
	serving  int  // watchers registered
	running  bool // the sampler goroutine is up
	inflight bool // a profile is being taken
	pending  int  // requests waiting for the in-flight profile
	seq      uint64
	latest   labelledProfile
	changed  *sync.Cond
}{}

// labelledProfile is one shared profile: the goroutine profile's text
// (labels and PCs, re-symbolized a stack at a time by its reader) and
// when its stop-the-world started.
type labelledProfile struct {
	text  string
	start time.Time
	seq   uint64
}

func init() {
	sampler.changed = sync.NewCond(&sampler.mu)
}

// samplerRegister adds a watcher, starting the sampler on the first, and
// returns how to unregister (the sampler stops when the last is gone).
//
//go:norace
func samplerRegister() func() {
	sampler.mu.Lock()
	sampler.serving++
	if !sampler.running {
		sampler.running = true
		raceGoing(unsafe.Pointer(&sampler))
		go samplerRun()
	}
	sampler.mu.Unlock()
	return samplerUnregister
}

// samplerUnregister is samplerRegister's undo. (go:norace, as
// samplerRegister: the race spike hides the watcher's sync, sampler.mu's
// edges with it, so its accesses to the sampler's fields would be races
// with the sampler's that sampler.mu orders. Design D's POC: D has no
// filter rule for the kit's goroutines.)
//
//go:norace
func samplerUnregister() {
	sampler.mu.Lock()
	sampler.serving--
	if sampler.serving == 0 {
		sampler.changed.Broadcast() // no one to serve: the sampler stops
	}
	sampler.mu.Unlock()
}

// profileHook, set by tests only, runs when the sampler has taken a
// profile (to count them).
var profileHook func()

// holdProfiles, set by tests only, holds the sampler before each profile
// until the channel is closed or sent on (to gather concurrent requests).
var holdProfiles chan struct{}

// samplerRun takes profiles as watchers ask for them, one at a time,
// until no watcher is served.
func samplerRun() {
	raceFirst(unsafe.Pointer(&sampler))
	sampler.mu.Lock()
	defer func() {
		sampler.running = false
		sampler.mu.Unlock()
	}()
	for sampler.serving > 0 {
		for sampler.serving > 0 && !sampler.inflight {
			sampler.changed.Wait()
		}
		if sampler.serving == 0 {
			return
		}
		sampler.mu.Unlock()
		if holdProfiles != nil {
			<-holdProfiles
		}
		start := time.Now()
		var buf bytes.Buffer
		pprof.Lookup("goroutine").WriteTo(&buf, 1)
		if profileHook != nil {
			profileHook()
		}
		sampler.mu.Lock()
		sampler.seq++
		sampler.latest = labelledProfile{text: buf.String(), start: start, seq: sampler.seq}
		sampler.inflight = false
		sampler.changed.Broadcast()
	}
}

// samplerGet returns the latest profile taken after reqTime, requesting
// one if none is in flight or current enough. It never returns a profile
// whose stop-the-world started before reqTime (such a profile may predate
// the caller's step). A caller with no sampler running (a Scheduler whose
// Run never started: a test sampling directly) takes its own.
func samplerGet(reqTime time.Time) labelledProfile {
	sampler.mu.Lock()
	for {
		if p := sampler.latest; p.seq != 0 && p.start.After(reqTime) {
			sampler.mu.Unlock()
			return p
		}
		if sampler.serving == 0 { // no sampler: serve myself
			sampler.mu.Unlock()
			start := time.Now()
			var buf bytes.Buffer
			pprof.Lookup("goroutine").WriteTo(&buf, 1)
			if profileHook != nil {
				profileHook()
			}
			sampler.mu.Lock()
			sampler.seq++
			sampler.latest = labelledProfile{text: buf.String(), start: start, seq: sampler.seq}
			p := sampler.latest
			sampler.mu.Unlock()
			return p
		}
		if !sampler.inflight {
			sampler.inflight = true
			sampler.changed.Broadcast() // wake the sampler to take one
		}
		sampler.pending++
		sampler.changed.Wait()
		sampler.pending--
	}
}

// sharedLabelledSample is labelledSample from the shared profile: this
// run's watcher requests one (taken after now, so after its step's gen
// was first seen) and parses it for its own label.
func (s *Scheduler) sharedLabelledSample() sample {
	p := samplerGet(time.Now())
	return s.parseLabelled(p.text)
}

// plainSample is sampleHolder from a plain goroutine profile: ok if
// exactly one task goroutine is outside the scheduler.
func plainSample() (sample, bool) {
	profMu.Lock()
	defer profMu.Unlock()
	for {
		n, ok := runtime.GoroutineProfile(profBuf)
		if ok {
			var out sample
			for i := range profBuf[:n] {
				if sm, ok := classify(framesOf(profBuf[i].Stack())); ok {
					if out.found {
						return sample{}, false // two: tell them apart by label
					}
					out = sm
				}
			}
			return out, out.found
		}
		profBuf = make([]runtime.StackRecord, n+n/4+16)
	}
}

// parseLabelled finds the run's one task goroutine not parked in the
// scheduler, by the run's label, in a goroutine profile's text. The
// profile's text hides the runtime's frames (gopark, selectgo), which
// tell blocked from busy, so each stack is read from its PCs instead.
func (s *Scheduler) parseLabelled(text string) sample {
	want := `"` + runLabel + `":"` + s.st.id + `"`
	var out sample
	var pcs []uintptr
	label := false
	flush := func() {
		if label && len(pcs) > 0 && !out.found {
			if sm, ok := classify(framesOf(pcs)); ok {
				out = sm
			}
		}
		pcs, label = nil, false
	}
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "# labels:"):
			label = strings.Contains(line, want)
		case strings.HasPrefix(line, "#"):
		case strings.Contains(line, " @ "):
			flush()
			_, list, _ := strings.Cut(line, " @ ")
			for _, f := range strings.Fields(list) {
				if pc, err := strconv.ParseUint(strings.TrimPrefix(f, "0x"), 16, 64); err == nil {
					pcs = append(pcs, uintptr(pc))
				}
			}
		}
	}
	flush()
	return out
}

// frame is one stack frame: its function and "file:line".
type frame struct{ fn, at string }

// framesOf symbolizes a profile's stack (return PCs, top first).
func framesOf(pcs []uintptr) []frame {
	var out []frame
	fs := runtime.CallersFrames(pcs)
	for {
		f, more := fs.Next()
		out = append(out, frame{f.Function, f.File + ":" + strconv.Itoa(f.Line)})
		if !more {
			return out
		}
	}
}

// classify reads one goroutine's frames (top first): ok if it is a task's
// goroutine outside the scheduler's own waits.
func classify(frames []frame) (sample, bool) {
	const schedPkg = "go-dst-kit/internal/sched."
	isTask := false
	for _, f := range frames {
		if strings.Contains(f.fn, schedPkg) {
			if strings.Contains(f.fn, schedPkg+"(*Task).main") || strings.Contains(f.fn, schedPkg+"(*executor).call") { // Design D: a task's executor running its device call
				isTask = true
				continue
			}
			if strings.Contains(f.fn, schedPkg+"(*executor).run") || strings.Contains(f.fn, schedPkg+"(*executor).serve") { // an idle one has only this
				continue
			}
			return sample{}, false // parked in the scheduler, or in its own code
		}
	}
	if !isTask {
		return sample{}, false // a raw goroutine a task started (it inherits the label)
	}
	sm := sample{found: true}
	var b strings.Builder
	for _, f := range frames {
		fmt.Fprintf(&b, "%s\n\t%s\n", f.fn, f.at)
	}
	sm.stack = b.String()
	top := frames[0].fn
	sm.inC = top == "runtime.cgocall" || top == "runtime.asmcgocall" || top == "runtime.asmcgocall_landingpad"
	sm.blocked = top == "runtime.gopark" || top == "runtime.goparkunlock" || strings.HasPrefix(top, "syscall.") || strings.HasPrefix(top, "runtime.syscall") || top == "runtime.notetsleepg"
	for _, f := range frames {
		name := f.fn
		switch {
		case sm.what != "":
		case name == "time.Sleep":
			sm.what = "time.Sleep"
		case name == "runtime.selectgo" || name == "runtime.block":
			sm.what = "select"
		case strings.HasPrefix(name, "runtime.chanrecv"):
			sm.what = "chan receive"
		case strings.HasPrefix(name, "runtime.chansend"):
			sm.what = "chan send"
		case strings.HasPrefix(name, "sync.") || strings.HasPrefix(name, "internal/sync."):
			sm.what = "lock or WaitGroup"
		case strings.HasPrefix(name, "internal/poll."):
			sm.what = "I/O wait"
		case strings.HasPrefix(name, "syscall."):
			sm.what = "syscall"
		}
		if sm.site == "" && !stdFrame(name) {
			sm.site = name + " (" + f.at + ")"
			sm.kit = kitFrame(name)
		}
	}
	if sm.blocked && sm.what == "" {
		sm.what = "a runtime wait"
	}
	return sm, true
}

// stdFrame reports whether a function is the runtime's or the standard
// library's: its import path's first element has no dot ("time.Sleep",
// "net.(*conn).Read", "internal/poll.(*FD).Read"), and it isn't main.
func stdFrame(name string) bool {
	slash := strings.LastIndexByte(name, '/')
	path := name
	if dot := strings.IndexByte(name[slash+1:], '.'); dot >= 0 {
		path = name[:slash+1+dot]
	}
	first, _, _ := strings.Cut(path, "/")
	return path != "main" && !strings.Contains(first, ".")
}
