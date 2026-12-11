// Package devmark holds the race POC AW's marker frames: functions that
// do nothing but call fn, so that the race filter can tell, from an
// access's stack, whose code made it. The first marker below the access,
// scanning from the top, decides:
//
//   - Call: a call into a device (the World layer's wrappers around the
//     program's FS, files and network; the kit's own calls into a device:
//     fault injection, lifecycle hooks, construction, the harness's
//     network calls; a device's timer on the loop). Device code.
//   - Go: the body of a device's own goroutine (one started on a device's
//     World, or from inside a device call). Device code.
//   - Prog: the program's code called back from inside a device call (a
//     WalkDir callback). The program's again.
//
// They are ordinary, instrumented, never-inlined functions: the race
// runtime shows a frame only for a function that enters it
// (racefuncenter), which go:norace or inlining would hide. They live in
// a package of their own, so nothing that reads stacks for the
// scheduler's frames (the stall sampler, dst explain) takes them for the
// scheduler. No yield, draw or log: nothing a seed sees moves.
package devmark

// Depth is told when a device call starts and ends (the scheduler counts
// the running task's depth).
type Depth interface {
	DevEnter() any
	DevLeave(any)
}

// Call runs fn as device code, telling d (if not nil) when it starts and
// ends, also when fn panics or its goroutine exits.
//
//go:noinline
func Call(d Depth, fn func()) {
	if d != nil {
		t := d.DevEnter()
		defer d.DevLeave(t)
	}
	fn()
}

// Go runs fn as a device goroutine's body.
//
//go:noinline
func Go(fn func()) { fn() }

// Prog runs fn as the program's code, called back from inside a device
// call.
//
//go:noinline
func Prog(fn func()) { fn() }
