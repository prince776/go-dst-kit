package dst

// Unwrapper is a wrapper (a filesystem that encrypts or counts, a device
// that adds metrics) that gives what it wraps, so As, the dst helpers
// and the runner find capabilities the wrapper doesn't have itself
// (FileLocker, Linker, a disk's Staller, ...).
type Unwrapper interface{ Unwrap() any }

// asSeenForTest, set by the internal tests, observes every value As is
// called with. TestNetHelpersDirectFirst uses it to assert the net.go
// helpers never reach As for values carrying the methods directly: on
// such a value As behaves identically (its first step is the direct
// assertion) and allocates identically, so no behaviour or allocation
// count can tell the helpers' direct-first order from an As-first one --
// only this observation point can.
var asSeenForTest func(any)

// As reports whether v, or what it wraps, is a T, and returns the first
// T in v's Unwrap chain (an Unwrapper's Unwrap, or an Unwrap() FS or
// Unwrap() File, followed until it ends). The dst helpers that use an
// optional interface (LockFile, Link, Chmod, Fdatasync, ...) find it
// this way, so a wrapper keeps what it wraps can do ([as-unwraps]).
//
// Verified:
//   - [as-unwraps] As finds a T in v itself first, else along v's Unwrap
//     chain through each kind of Unwrap, and stops at the first (the
//     outermost) T, as errors.As does: a wrapper that implements an
//     optional interface (a Crasher, a Staller, a FileLocker) is responsible
//     for delegating inward. The dst helpers using an optional interface,
//     and the runner's calls to a component's, find it this way.
func As[T any](v any) (T, bool) {
	if asSeenForTest != nil {
		asSeenForTest(v)
	}
	for range 64 { // a cycle can't hang it
		if t, ok := v.(T); ok {
			return t, true
		}
		switch u := v.(type) {
		case Unwrapper:
			v = u.Unwrap()
		case interface{ Unwrap() FS }:
			v = u.Unwrap()
		case interface{ Unwrap() File }:
			v = u.Unwrap()
		default:
			v = nil
		}
		if v == nil {
			break
		}
	}
	var zero T
	return zero, false
}
