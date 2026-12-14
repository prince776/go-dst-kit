// Package devmark holds race detection's marker frames (DESIGN-RACE
// §4.3): functions that do nothing but call fn, so that the race report
// filter can tell, from an access's stack, whose code made it. The first
// marker below the access, scanning from the top, decides:
//
//   - Call: a call into a device (the World layer's wrappers around the
//     program's FS, files and network; the kit's own calls into a
//     device: fault injection, lifecycle hooks, construction and attach,
//     Release, the harness's network calls). Device code.
//   - Go: the body of a device's own goroutine (one started on a device's
//     World, or from inside a device call). Device code.
//   - Prog: the program's code called back from inside a device call (a
//     WalkDir callback, the reader a device's ReadFrom reads). The
//     program's again.
//
// Position in the stack, never package or type: a user-written device and
// the built-in ones are judged the same.
//
// The kit calls these only with race detection on (sched.RaceSim); with
// it off every caller calls the device directly, so no frame of this
// package is ever in a stack, and the caller's function has main's
// closures.
//
// They are ordinary, instrumented, never-inlined functions: the race
// runtime shows a frame only for a function that enters it
// (racefuncenter), which go:norace or inlining would hide. They live in
// a package of their own, so nothing that reads stacks for the
// scheduler's frames (the stall sampler, dst explain) takes them for the
// scheduler's. They yield, draw and log nothing: no seed moves.
package devmark

// Depth is told when a device call starts and ends: the scheduler counts
// the running task's device-call depth (sched.Scheduler's DevEnter and
// DevLeave), so a goroutine started inside one is device code.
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
// call. The caller resets the task's device-call depth around it
// (sched.Scheduler's ProgEnter and ProgLeave).
//
//go:noinline
func Prog(fn func()) { fn() }

// Body is fn as a device goroutine's body: a function that runs fn in
// Go. (A closure of this package, so the goroutine's stack holds no
// frame of its starter's package that main's doesn't.)
//
//go:noinline
func Body(fn func()) func() { return func() { Go(fn) } }

// Bind is fn as device code to run later, as a callback (a device's
// timer): a function that runs fn in Call. (A closure of this package,
// as Body is: the caller adds none of its own.)
//
//go:noinline
func Bind(d Depth, fn func()) func() { return func() { Call(d, fn) } }

// Call1, Call2 and the RetN and RetNxM helpers (N arguments, M results)
// are Call for a function with its arguments and results. The kit's call sites pass a method or
// function value, not a closure of their own: a closure added to a
// function renumbers its other closures (their names in a stack), and
// with race detection off the call site calls the device directly, with
// main's closures. None is inlined: inlined, its closure would become
// one of the caller's, and renumber the caller's own.
//
//go:noinline
func Call1[A any](d Depth, f func(A), a A) { Call(d, func() { f(a) }) }

//go:noinline
func Call2[A, B any](d Depth, f func(A, B), a A, b B) { Call(d, func() { f(a, b) }) }

//go:noinline
func Ret0[R any](d Depth, f func() R) (r R) {
	Call(d, func() { r = f() })
	return
}

//go:noinline
func Ret1[A, R any](d Depth, f func(A) R, a A) (r R) {
	Call(d, func() { r = f(a) })
	return
}

//go:noinline
func Ret2[A, B, R any](d Depth, f func(A, B) R, a A, b B) (r R) {
	Call(d, func() { r = f(a, b) })
	return
}

//go:noinline
func Ret3[A, B, C, R any](d Depth, f func(A, B, C) R, a A, b B, c C) (r R) {
	Call(d, func() { r = f(a, b, c) })
	return
}

//go:noinline
func Ret0x2[R, S any](d Depth, f func() (R, S)) (r R, s S) {
	Call(d, func() { r, s = f() })
	return
}

//go:noinline
func Ret1x2[A, R, S any](d Depth, f func(A) (R, S), a A) (r R, s S) {
	Call(d, func() { r, s = f(a) })
	return
}

//go:noinline
func Ret2x2[A, B, R, S any](d Depth, f func(A, B) (R, S), a A, b B) (r R, s S) {
	Call(d, func() { r, s = f(a, b) })
	return
}

//go:noinline
func Ret3x2[A, B, C, R, S any](d Depth, f func(A, B, C) (R, S), a A, b B, c C) (r R, s S) {
	Call(d, func() { r, s = f(a, b, c) })
	return
}

//go:noinline
func Ret0x3[R, S, T any](d Depth, f func() (R, S, T)) (r R, s S, t T) {
	Call(d, func() { r, s, t = f() })
	return
}

//go:noinline
func Ret1x3[A, R, S, T any](d Depth, f func(A) (R, S, T), a A) (r R, s S, t T) {
	Call(d, func() { r, s, t = f(a) })
	return
}
