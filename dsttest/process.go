package dsttest

import (
	"strconv"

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
}

// Process adds a process named name to host on, running start (again
// after each restart), and boots it. Its full name is "HOST/name": the
// name its disks' handles and its sockets are owned by, and fault targets
// name.
func (h *Harness) Process(on *Host, name string, start func(w *dst.World)) *Process {
	nilFunc(start == nil, "Harness.Process("+strconv.Quote(name)+")")
	sp := on.m.AddProcess(name)
	sp.Start = start
	p := &Process{h: h, host: on, p: sp}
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
func (p *Process) Dead() bool { return p.p.M.Dead() }

// Kill kills the process alone (kill -9): its host stays up, its disks
// release its files and locks, and its sockets close as the kernel closes
// them. Other processes on the host carry on.
func (p *Process) Kill() {
	if !p.Dead() {
		p.h.Sometimes("process killed")
		p.p.Kill()
	}
}

// Restart starts a dead process again, if its host is up.
// On a frozen host it starts frozen, held by the freeze ([freeze-holds]).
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
		p.h.Sometimes("process paused")
		p.h.sim.S.Pause(p.p.M)
	}
}
func (p *Process) Resume()      { p.h.sim.S.Resume(p.p.M) }
func (p *Process) Paused() bool { return p.p.M.Paused() }

// Goroutines and Waiting are Host's, for this process alone.
func (p *Process) Goroutines() []string { return p.p.M.Live() }
func (p *Process) Waiting() []string    { return p.p.M.Waiting() }

// terminating reports whether the process has been sent SIGTERM and
// hasn't exited yet (it goes down at its exit or grace: MaxDown counts it).
func (p *Process) terminating() bool {
	return p.term != 0 && p.term == p.p.M.Incarnation+1 && !p.Dead()
}
