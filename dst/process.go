package dst

import "os"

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

// Getpid is os.Getpid. In a simulation it is the process incarnation's
// own pid: every process of a run, and every restart of one, has a
// distinct one, drawn by the seed (sched's [pid-per-incarnation]), where
// os.Getpid would give every simulated process the test binary's.
func (w *World) Getpid() int {
	if w.s == nil {
		return os.Getpid()
	}
	if !w.s.Owns() {
		return 0
	}
	return w.m.Pid()
}

// Getppid is os.Getppid. In a simulation every process's parent is its
// host's init (1), as for a service a supervisor starts.
func (w *World) Getppid() int {
	if w.s == nil {
		return os.Getppid()
	}
	return 1
}

// Hostname is os.Hostname. In a simulation it is the name of the
// process's host ("db1", for db1's processes), never an error.
func (w *World) Hostname() (string, error) {
	if w.s == nil {
		return os.Hostname()
	}
	return w.m.Hostname(), nil
}

// Getenv is os.Getenv. In a simulation each process has an environment
// of its own, which starts at each restart as its host's setup gives it
// (dsttest.Env), where os's is one for every simulated process and seed
// (sched's [env-per-incarnation]).
func (w *World) Getenv(key string) string {
	v, _ := w.LookupEnv(key)
	return v
}

// LookupEnv is os.LookupEnv, per process in a simulation (Getenv).
func (w *World) LookupEnv(key string) (string, bool) {
	if w.s == nil {
		return os.LookupEnv(key)
	}
	if !w.s.Owns() {
		return "", false
	}
	return w.m.LookupEnv(key)
}

// Setenv is os.Setenv, per process in a simulation (Getenv), with os's
// error for an invalid name or value.
func (w *World) Setenv(key, value string) error {
	if w.s == nil {
		return os.Setenv(key, value)
	}
	if !w.s.Owns() {
		return nil
	}
	if err := w.m.Setenv(key, value); err != nil {
		return os.NewSyscallError("setenv", err)
	}
	return nil
}

// Unsetenv is os.Unsetenv, per process in a simulation (Getenv).
func (w *World) Unsetenv(key string) error {
	if w.s == nil {
		return os.Unsetenv(key)
	}
	if w.s.Owns() {
		w.m.Unsetenv(key)
	}
	return nil
}

// Clearenv is os.Clearenv, per process in a simulation (Getenv).
func (w *World) Clearenv() {
	if w.s == nil {
		os.Clearenv()
		return
	}
	if w.s.Owns() {
		w.m.Clearenv()
	}
}

// Environ is os.Environ, per process in a simulation (Getenv).
func (w *World) Environ() []string {
	if w.s == nil {
		return os.Environ()
	}
	if !w.s.Owns() {
		return nil
	}
	return w.m.Environ()
}

// ExpandEnv is os.ExpandEnv, from the process's environment (Getenv).
func (w *World) ExpandEnv(s string) string {
	if w.s == nil {
		return os.ExpandEnv(s)
	}
	return os.Expand(s, w.Getenv)
}

// Exit is os.Exit for w's process: it ends at once, running no deferred
// functions, and the caller, if one of its goroutines, never returns. In
// a simulation the process ends as a kill ends it, and its host's
// supervisor hears of the exit and its code (dsttest restarts it after a
// downtime, and reports the code: Process.LastExit). A process doesn't
// end when its start function returns (a start function is an init, not
// main): it ends by Exit, a kill or a power loss.
func (w *World) Exit(code int) {
	if w.s == nil {
		os.Exit(code)
	}
	if w.s.Owns() {
		w.s.Exit(w.m, code)
	}
}
