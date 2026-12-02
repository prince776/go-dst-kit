package sched

import (
	"math/rand/v2"
	"slices"
	"strings"
	"syscall"
)

// A process's identity and environment, per incarnation, as the
// operating system gives each process its own (dst's Getpid, Hostname,
// Getenv and the rest), and its exit (World.Exit).
//
// Verified:
//   - [pid-per-incarnation] Each incarnation of each process of a run has
//     its own pid, the same for all its goroutines, drawn from the run's
//     own stream: no two incarnations in the run share one, and a replay
//     draws the same.
//   - [env-per-incarnation] A process's environment starts, at every
//     incarnation, as its host's setup gave it (EnvInit), and Setenv,
//     Unsetenv and Clearenv change that incarnation's alone, as the
//     operating system's calls do (the same errors for an invalid name).
//   - [exit-is-a-kill] Exit ends the process as a kill does (no deferred
//     function runs; the caller, if one of its goroutines, never returns),
//     and Exited reports its code until the process restarts.

// pidState is a run's pid draws.
type pidState struct {
	r    *rand.Rand
	used map[int]bool
}

// pidMax is Linux's default pid_max: pids are drawn from [300, pidMax),
// above the kernel's own.
const pidMax = 1 << 22

// Pid is the process's pid for this incarnation, drawn at first use from
// the run's "process/pids" stream, distinct from every other
// incarnation's in the run ([pid-per-incarnation]).
func (m *Machine) Pid() int {
	if m.pidInc != m.Incarnation+1 {
		s := m.s
		if s.pids.r == nil {
			s.pids = pidState{r: s.Rand("process/pids"), used: map[int]bool{}}
		}
		for {
			p := 300 + s.pids.r.IntN(pidMax-300)
			if !s.pids.used[p] {
				s.pids.used[p] = true
				m.pid, m.pidInc = p, m.Incarnation+1
				break
			}
		}
	}
	return m.pid
}

// Hostname is the name of the process's host (the machine's own for one
// with no host).
func (m *Machine) Hostname() string {
	if m.host != nil {
		return m.host.Name
	}
	return m.Name
}

// environ is this incarnation's environment ("KEY=value" entries), made
// from EnvInit at its first use ([env-per-incarnation]); of entries with
// one key, the first is kept, as Go's syscall package does at start.
func (m *Machine) environ() *[]string {
	if m.envInc != m.Incarnation+1 {
		m.env, m.envInc = nil, m.Incarnation+1
		seen := map[string]bool{}
		for _, kv := range m.EnvInit {
			if k := envKey(kv); !seen[k] {
				seen[k] = true
				m.env = append(m.env, kv)
			}
		}
	}
	return &m.env
}

func envKey(kv string) string { k, _, _ := strings.Cut(kv, "="); return k }

// LookupEnv is os.LookupEnv for the process: the first entry for key.
func (m *Machine) LookupEnv(key string) (string, bool) {
	for _, kv := range *m.environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

// Setenv is os.Setenv for the process: an empty key, or one with "=" or
// a NUL, or a value with a NUL, is syscall.EINVAL.
func (m *Machine) Setenv(key, value string) error {
	if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
		return syscall.EINVAL
	}
	env := m.environ()
	kv := key + "=" + value
	if i := slices.IndexFunc(*env, func(e string) bool { return envKey(e) == key }); i >= 0 {
		(*env)[i] = kv
	} else {
		*env = append(*env, kv)
	}
	return nil
}

// Unsetenv is os.Unsetenv for the process.
func (m *Machine) Unsetenv(key string) {
	env := m.environ()
	*env = slices.DeleteFunc(*env, func(e string) bool { return envKey(e) == key })
}

// Clearenv is os.Clearenv for the process.
func (m *Machine) Clearenv() { *m.environ() = nil }

// Environ is os.Environ for the process: a copy, in order.
func (m *Machine) Environ() []string { return slices.Clone(*m.environ()) }

// Exit ends m as os.Exit ends a process: as Kill does (its goroutines
// stop where they are, running no deferred functions, and its crash hooks
// run with Killed true), with Exited reporting code until it restarts
// ([exit-is-a-kill]). Called by a goroutine of m, it doesn't return.
func (s *Scheduler) Exit(m *Machine, code int) {
	if m.dead {
		return
	}
	m.exit, m.exitInc = code, m.Incarnation+1
	s.Logf("exit %s (code %d)", m.Name, code)
	s.Kill(m)
}

// Exited reports whether the process's last end was an Exit, and its code,
// until it restarts.
func (m *Machine) Exited() (code int, ok bool) {
	if m.dead && m.exitInc == m.Incarnation+1 {
		return m.exit, true
	}
	return 0, false
}
