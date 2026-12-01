package dst

// ProcessName is the name of the process w belongs to: in a simulation
// its host's main process ("db1") or another of the host's ("db1/sidecar"),
// the test's own goroutines' "test"; in the real World the name
// realworld.Options.Process gave it, "" by default. For logs and
// metrics: code that behaves differently by it diverges from production.
//
// It is a function, not a method, so World's method set stays what
// production code uses.
//
// Verified:
//   - [process-name] ProcessName is the process's full name in a
//     simulation (a host's main process, a second process, the test's),
//     the same for every goroutine of that process and after a restart;
//     in the real World, realworld.Options.Process ("" by default).
func ProcessName(w *World) string {
	if w.s != nil {
		return w.m.Name
	}
	return w.process
}
