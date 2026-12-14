package sched

import (
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/prince776/go-dst-kit/internal/goid"
)

// The registry is the one record of which goroutines are a simulation's:
// it maps goroutine identities (goid) to tasks, so zero-value primitives
// (dst.Mutex, dst.WaitGroup) can find their scheduler without being
// handed a World, and holds each running scheduler's loop goroutine. The
// escape detectors read it, and keep no record of their own: Foreign (a
// goroutine started outside the World touching a simulated context), the
// stall watcher (the goroutine holding the baton, found in a stack dump
// by its goid), and Current's misuse check.
//
// A goid is a g pointer, and the runtime reuses a finished goroutine's g
// for a new one, so a task's entry must be gone before its goroutine can
// exit: unregister runs in the task's deferred function.
//
// Verified:
//   - [registry-forgets-finished] Once a task's goroutine has exited, no
//     other goroutine (raw, or a new task) is identified as that task,
//     even one running on the same g.
//   - [one-registry] Foreign is false for a task's goroutine and a
//     running scheduler's loop, true for any other goroutine while a
//     simulation runs (a raw go statement's, the test's own).
var (
	registry sync.Map // goid.Cheap() -> *Task
	loops    sync.Map // goid.Cheap() -> *Scheduler, while its Run runs
	// active counts the tasks and running loops in the process. A plain
	// int32 read with atomic.LoadInt32 (not an atomic.Int64's method):
	// Active is inlined into every dst primitive's real-World path, the
	// typed atomics' among them, which must stay within the inliner's
	// budget.
	active int32
)

// Foreign reports whether the calling goroutine is none of a running
// simulation's: not a task's, not a scheduler loop's. Safe from any
// goroutine; cheap (no load) when no simulation runs.
//
// Under race detection its sync (the maps' and the atomic's) is the
// kit's, hidden from the race detector (raceOff, raceOn before each
// return; nothing without it).
func Foreign() bool {
	raceOff()
	if atomic.LoadInt32(&active) == 0 {
		raceOn()
		return false // no task anywhere: nothing it could be foreign to
	}
	g := goid.Cheap()
	if _, ok := registry.Load(g); ok {
		raceOn()
		return false
	}
	_, ok := loops.Load(g)
	raceOn()
	return !ok
}

// enterLoop records g as s's loop while Run runs. A loop counts in
// active: its callbacks are within the simulation (CurrentLoop).
func enterLoop(g uint64, s *Scheduler) {
	atomic.AddInt32(&active, 1)
	loopsRunning.Add(1)
	loops.Store(g, s)
}

func leaveLoop(g uint64) {
	loops.Delete(g)
	loopsRunning.Add(-1)
	atomic.AddInt32(&active, -1)
}

// loopsRunning counts the schedulers whose Run runs now.
var loopsRunning atomic.Int64

// CurrentLoop returns the scheduler whose Run loop is the calling
// goroutine (a callback between steps), or nil.
func CurrentLoop() *Scheduler {
	raceOff() // the kit's sync, hidden under race detection (Foreign)
	if atomic.LoadInt32(&active) == 0 {
		raceOn()
		return nil
	}
	if v, ok := loops.Load(goid.Cheap()); ok {
		raceOn()
		return v.(*Scheduler)
	}
	raceOn()
	return nil
}

func register(t *Task) {
	atomic.AddInt32(&active, 1)
	if t.s != nil {
		t.s.live.Add(1)
	}
	registry.Store(t.goid, t)
}

func unregister(t *Task) {
	registry.Delete(t.goid)
	if t.s != nil {
		t.s.live.Add(-1)
	}
	atomic.AddInt32(&active, -1)
}

// CurrentTask returns the task running on this goroutine, or nil if the
// goroutine isn't a simulated one.
func CurrentTask() *Task {
	raceOff() // the kit's sync, hidden under race detection (Foreign)
	if atomic.LoadInt32(&active) == 0 {
		raceOn()
		return nil
	}
	v, ok := registry.Load(goid.Cheap())
	raceOn()
	if !ok {
		return nil
	}
	return v.(*Task)
}

// userStack is the stack of a panicking task, starting at the frame that
// panicked, with the scheduler's and the World's own frames removed.
func userStack() string {
	lines := strings.Split(strings.TrimSpace(string(debug.Stack())), "\n")
	// Skip to just after the "panic(" frame.
	start := 1
	for i := 1; i+1 < len(lines); i += 2 {
		if strings.HasPrefix(lines[i], "panic(") {
			start = i + 2
			break
		}
	}
	var out []string
	for i := start; i+1 < len(lines); i += 2 {
		fn := lines[i]
		if len(out) == 0 && isLibraryFrame(fn) {
			continue // library frames above the user's code
		}
		if strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/internal/sched.(*Task).main") {
			break
		}
		out = append(out, fn, lines[i+1])
	}
	return strings.Join(out, "\n")
}

// goexitStack is userStack for a goroutine ending by runtime.Goexit,
// called from its deferred function: the frames from Goexit's caller,
// library frames above the user's code left out.
func goexitStack() string {
	lines := strings.Split(strings.TrimSpace(string(debug.Stack())), "\n")
	start := 1
	for i := 1; i+1 < len(lines); i += 2 {
		if strings.HasPrefix(lines[i], "runtime.Goexit(") {
			start = i + 2
			break
		}
	}
	var out []string
	for i := start; i+1 < len(lines); i += 2 {
		fn := lines[i]
		if len(out) == 0 && (isLibraryFrame(fn) || strings.HasPrefix(fn, "testing.")) {
			continue // the kit's or testing's frames above the user's code (FailNow's)
		}
		if strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/internal/sched.(*Task).main") {
			break
		}
		out = append(out, fn, lines[i+1])
	}
	return strings.Join(out, "\n")
}

// libraryPackages are the packages whose frames are hidden above the
// user's code in a panic report.
var libraryPackages = []string{
	"github.com/prince776/go-dst-kit/internal/sched.",
	"github.com/prince776/go-dst-kit/dst.",
	"github.com/prince776/go-dst-kit/internal/simworld.",
}

func isLibraryFrame(fn string) bool {
	for _, p := range libraryPackages {
		if strings.HasPrefix(fn, p) {
			return true
		}
	}
	return false
}

// callerStack is the current goroutine's stack from the first frame
// outside this library (for misuse reports).
func callerStack() string {
	lines := strings.Split(strings.TrimSpace(string(debug.Stack())), "\n")
	var out []string
	for i := 1; i+1 < len(lines); i += 2 {
		fn := lines[i]
		if len(out) == 0 && (isLibraryFrame(fn) || strings.HasPrefix(fn, "runtime/debug.") || strings.HasPrefix(fn, "runtime.")) {
			continue
		}
		out = append(out, fn, lines[i+1])
	}
	return strings.Join(out, "\n")
}

// Active reports whether any simulated goroutine (or a scheduler's loop)
// exists in this process: zero-value primitives check it before paying
// for a goroutine lookup.
func Active() bool { return activeNow() }

// goroot is where the standard library is: its frames aren't the program's.
var goroot = runtime.GOROOT()

// ProgramFrames is a goroutine's stack as runtime.Stack prints it (the
// frame lines after its "goroutine N [state]:" header), cut to the
// program's frames: the kit's own and the runtime's left out, and
// everything from the task's start ((*Task).main) on. Each frame is
// "function (file:line)".
func ProgramFrames(stack string) []string {
	lines := strings.Split(strings.TrimSpace(stack), "\n")
	var out []string
	for i := 0; i+1 < len(lines); i += 2 {
		fn := lines[i]
		if strings.HasPrefix(fn, "goroutine ") {
			i-- // the header: one line, not a frame
			continue
		}
		if strings.HasPrefix(fn, "created by ") {
			break
		}
		if strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/internal/sched.(*Task).main") {
			break
		}
		if j := strings.LastIndexByte(fn, '('); j > 0 {
			fn = fn[:j]
		}
		loc := strings.TrimSpace(lines[i+1])
		if k := strings.LastIndex(loc, " +0x"); k > 0 {
			loc = loc[:k]
		}
		file, _, _ := strings.Cut(loc, ":")
		if isLibrary(fn) && !strings.HasSuffix(file, "_test.go") { // a test file's frames are the program's, as in the sites
			continue
		}
		if goroot != "" && strings.HasPrefix(file, goroot+"/") {
			continue // the standard library's
		}
		out = append(out, fn+" ("+loc+")")
	}
	return out
}

// CodeFrame is the frame a debugger stopped in a goroutine should show: the
// innermost program frame of the stack (see ProgramFrames), and where there
// is none (a goroutine the kit starts, such as the runner's own check
// phase) the innermost frame outside the scheduler, the World layer and the
// runtime. skip names function prefixes to pass over besides (the frames of
// the caller's own hook). The frame is "function (file:line)", as
// ProgramFrames gives them; "" if the stack has none.
func CodeFrame(stack string, skip ...string) string {
	if f := ProgramFrames(stack); len(f) > 0 {
		return f[0]
	}
	lines := strings.Split(strings.TrimSpace(stack), "\n")
frames:
	for i := 0; i+1 < len(lines); i += 2 {
		fn := lines[i]
		if strings.HasPrefix(fn, "goroutine ") {
			i--
			continue
		}
		if strings.HasPrefix(fn, "created by ") || strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/internal/sched.(*Task).main") {
			break
		}
		if j := strings.LastIndexByte(fn, '('); j > 0 {
			fn = fn[:j]
		}
		if isLibraryFrame(fn) || strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "github.com/prince776/go-dst-kit/internal/") {
			continue
		}
		for _, p := range skip {
			if strings.HasPrefix(fn, p) {
				continue frames
			}
		}
		loc := strings.TrimSpace(lines[i+1])
		if k := strings.LastIndex(loc, " +0x"); k > 0 {
			loc = loc[:k]
		}
		return fn + " (" + loc + ")"
	}
	return ""
}
