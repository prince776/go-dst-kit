package dsttest

import (
	"slices"
	"strconv"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Process is one process on a host: its main one (named as the host) or
// one added with Harness.Process ("db1/sidecar"). The processes of a host
// share its clock, its disks (each holding its own files and locks) and
// its network address; they talk over loopback, which no link fault
// touches. A kill or a termination ends one process; a power loss ends
// them all.
type Process struct {
	h       *Harness
	host    *Host
	p       *simworld.Process
	term    int              // the incarnation (+1) sent SIGTERM, until it goes down (terminating)
	endTerm func(how string) // ends that termination: the process goes down (a kill)
	exit    int              // the code of its last World.Exit
	exited  bool             // it has exited (World.Exit) at least once
	dir     string           // Dir: its start directory
}

// ProcessOption configures a process of a host (Harness.Process). All
// options are this package's constructors'; Dir is one.
type ProcessOption interface{ applyProcess(*Process) }

// LastExit is the code of the process's last World.Exit, and whether it
// has ever exited, across its restarts.
func (p *Process) LastExit() (code int, ok bool) { return p.exit, p.exited }

// supervise gives p its host's environment (Env) and is its supervisor
// for exits ([exit-restarts]): a process that calls World.Exit is down as
// after a kill, its exit and code are logged and counted (the markers
// "process exited (code 0)" and "process exited (non-zero code)", and
// LastExit), and it is restarted after a downtime exponential around the
// run's SelfCrashRestart, from a stream of its own, unless it is up again
// by then or its host is down or lost. A start function returning
// doesn't end a process; only Exit, a kill or a power loss does.
func (h *Harness) supervise(p *Process) {
	sm := p.p.M
	sm.EnvInit = slices.Clone(p.host.env)
	sm.OnCrash(func() {
		code, ok := sm.Exited()
		if !ok {
			return
		}
		p.exit, p.exited = code, true
		h.Logf("supervisor: %s exited with code %d", p.Name(), code)
		if code == 0 {
			h.Mark("process exited (code 0)")
		} else {
			h.Mark("process exited (non-zero code)")
		}
		if h.exitRand == nil {
			h.exitRand = h.sim.S.Rand("supervisor/exit")
		}
		down := time.Duration(h.exitRand.ExpFloat64() * float64(h.settings.SelfCrashRestart))
		inc := sm.Incarnation
		w := h.test.World
		h.sim.S.Spawn(h.test.M, "inject/exit-restart", func() {
			w.Sleep(down)
			if p.Dead() && sm.Incarnation == inc && !p.host.lost {
				h.Logf("supervisor: restart %s", p.Name())
				p.Restart()
			}
		})
	})
}

// Process adds a process named name to host on, running start (again
// after each restart), and boots it. Its full name is "HOST/name": the
// name its disks' handles and its sockets are owned by, and fault targets
// name. Options configure it (Dir its start directory).
func (h *Harness) Process(on *Host, name string, start func(w *dst.World), opts ...ProcessOption) *Process {
	nilFunc(start == nil, "Harness.Process("+strconv.Quote(name)+")")
	p := &Process{h: h, host: on}
	for _, o := range opts {
		o.applyProcess(p)
	}
	sp := on.m.AddProcess(name, p.dir)
	sp.Start = start
	p.p = sp
	h.supervise(p)
	on.procs = append(on.procs, p)
	if !on.m.Down() {
		sp.Boot()
	}
	return p
}

// Processes are the host's processes, its main one first.
func (m *Host) Processes() []*Process { return m.procs }

// Name is the process's full name ("db1" for db1's main process,
// "db1/sidecar").
func (p *Process) Name() string { return p.p.Name }

// Host is the host the process runs on.
func (p *Process) Host() *Host { return p.host }

// World is the process's World.
func (p *Process) World() *dst.World { return p.p.World }

// Dead reports whether the process is down (killed, or its host off).
func (p *Process) Dead() bool { return p.h.sim.S.Reads() && p.p.M.Dead() } // [foreign-reads-fail]

// Kill kills the process alone (kill -9): its host stays up, its disks
// release its files and locks, and its sockets close as the kernel closes
// them. Other processes on the host carry on.
func (p *Process) Kill() {
	if !p.Dead() {
		p.h.Mark("process killed")
		p.p.Kill()
	}
}

// Restart starts a dead process again, if its host is up.
// On a frozen host it starts frozen, held by the freeze ([host-pause-holds]).
func (p *Process) Restart() {
	if p.Dead() && !p.host.m.Down() {
		p.p.Restart()
		if m := p.host; m.frozen {
			m.h.sim.S.Pause(p.p.M)
			m.held = append(m.held, p)
		}
	}
}

// Pause freezes the process alone (SIGSTOP, a GC pause); Resume thaws it.
func (p *Process) Pause() {
	if !p.Dead() && !p.Paused() {
		p.h.Mark("process paused")
		p.h.sim.S.Pause(p.p.M)
	}
}

// Resume thaws a process Pause paused.
func (p *Process) Resume() { p.h.sim.S.Resume(p.p.M) }

// Paused reports whether the process is paused (by Pause, its host's
// freeze, or a fault).
func (p *Process) Paused() bool { return p.h.sim.S.Reads() && p.p.M.Paused() }

// Goroutines is Host's Goroutines, for this process alone.
func (p *Process) Goroutines() []string { return p.p.M.Live() }

// Waiting is Host's Waiting, for this process alone.
func (p *Process) Waiting() []string { return p.p.M.Waiting() }

// terminating reports whether the process has been sent SIGTERM and
// hasn't exited yet (it goes down at its exit or grace: MaxDown counts it).
func (p *Process) terminating() bool {
	return p.term != 0 && p.term == p.p.M.Incarnation+1 && !p.Dead()
}
