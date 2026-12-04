package simworld

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
	"github.com/prince776/go-dst-kit/sim"
)

// Process is one process on a host: its goroutines and its World.
type Process struct {
	Name  string // the host's for its main process, else "host/name"
	M     *sched.Machine
	World *dst.World
	Start func(w *dst.World)
	Host  *Machine
}

// AddProcess adds a process to the host, named "host/name". The caller
// sets its Start and boots it.
func (m *Machine) AddProcess(name string) *Process {
	return m.newProcess(m.sim.S.NewProcess(m.M.Host(), m.Name+"/"+name), m.Name+"/"+name)
}

func (m *Machine) newProcess(sm *sched.Machine, name string) *Process {
	s := m.sim
	p := &Process{Name: name, M: sm, Host: m}
	p.World = worldhook.NewWorld(worldhook.Spec{Sched: s.S, Machine: sm, Epoch: s.start, FS: m.fs, Net: m.Net, Devices: m.devices, Procs: s.procs, CPUs: s.cpus}).(*dst.World)
	sm.OnCrash(func() {
		if !sm.Killed() {
			return // a power loss: the host's devices hear of it from Crash
		}
		for _, c := range m.parts {
			if w, ok := dst.As[sim.ProcessWatcher](c.Value); ok {
				w.ProcessGone(name)
			}
		}
		s.Net.ProcessGone(name)
	})
	m.Procs = append(m.Procs, p)
	return p
}

// Boot starts the process's Start in its main goroutine.
func (p *Process) Boot() {
	p.Host.sim.S.SpawnRoot(p.M, p.Name+".main", func() { p.Start(p.World) })
}

// Kill kills the process alone (kill -9): the host stays up, and its
// devices release what it held (ProcessGone).
func (p *Process) Kill() {
	if !p.Host.down {
		p.Host.sim.S.Kill(p.M)
	}
}

// Restart starts a dead process again on its host, which must be up.
func (p *Process) Restart() {
	if p.Host.down || !p.M.Dead() {
		return
	}
	p.Host.sim.S.Restart(p.M)
	p.Boot()
}
