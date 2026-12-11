package sched

// Race POC "AW": the device boundary is a frame, not a goroutine.
//
// A device runs on the goroutine that calls it, as it does without the
// race switch. What the race filter needs to know is whether an access
// was made by device code; it reads that from the access's stack: the
// first marker frame below the access, scanning from the top, says whose
// code it is.
//
//   - DevCall: a call into a device (the World layer's wrappers around
//     the program's FS, files and network; the kit's own calls into a
//     device: fault injection, lifecycle hooks, the harness's network
//     calls; a device's timer on the loop). Device code.
//   - devGo: the body of a device's own goroutine (one started on a
//     device's World, or from inside a device call). Device code.
//   - ProgCall: the program's code called back from inside a device call
//     (a WalkDir callback). The program's again.
//
// The markers are ordinary, instrumented, never inlined functions: the
// race runtime shows a frame only for a function that enters it
// (racefuncenter), and go:norace or inlining would hide it. They do
// nothing else: no yield, no draw, no log, so nothing a seed sees moves.

// DevCall runs fn as device code (see above).
//
//go:noinline
func (s *Scheduler) DevCall(fn func()) {
	if !raceSim {
		fn()
		return
	}
	t := devEnter(s)
	defer devLeave(t)
	fn()
}

// DevBody is fn as device code for a goroutine fn will run in, when it
// is registered from inside a device call (a context's AfterDone set by
// a device's dial on the caller's context); else fn.
func (s *Scheduler) DevBody(fn func()) func() {
	if !raceSim || !devInside(s) {
		return fn
	}
	return devBody(fn)
}

// ProgCall runs fn as the program's code, called back from inside a
// device call.
//
//go:noinline
func ProgCall(fn func()) { fn() }

func devBody(fn func()) func() { return func() { devGo(fn) } }

//go:noinline
func devGo(fn func()) { fn() }

// devEnter and devLeave keep the running task's device-call depth (the
// scheduler's state: go:norace, as the rest of it under the switch).
//
//go:norace
func devEnter(s *Scheduler) *Task {
	t := s.cur
	if t != nil {
		t.devDepth++
	}
	return t
}

//go:norace
func devLeave(t *Task) {
	if t != nil {
		t.devDepth--
	}
}

//go:norace
func devInside(s *Scheduler) bool { return s.cur != nil && s.cur.devDepth > 0 }
