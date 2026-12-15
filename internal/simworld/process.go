package simworld

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devmark"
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
	// cwd resets the process's working directory to its start directory
	// at every boot ([start-dir]).
	resetCwd func()
}

// AddProcess adds a process to the host, named "host/name", starting in
// the working directory startDir ("" for the tree's root). The caller
// sets its Start and boots it.
func (m *Machine) AddProcess(name, startDir string) *Process {
	return m.newProcess(m.sim.S.NewProcess(m.M.Host(), m.Name+"/"+name), m.Name+"/"+name, startDir)
}

func (m *Machine) newProcess(sm *sched.Machine, name, startDir string) *Process {
	s := m.sim
	p := &Process{Name: name, M: sm, Host: m}
	// The host's tree is shared by its processes; the working directory
	// isn't: each process's World wraps the tree with one of its own
	// (dst.Chdir), so a user-written device gets it for free.
	fsys := worldhook.CwdFS(m.fs, startDir).(dst.FS)
	p.resetCwd = fsys.(interface{ ResetCwd() }).ResetCwd
	p.World = worldhook.NewWorld(worldhook.Spec{Sched: s.S, Machine: sm, Epoch: s.start, FS: fsys, Net: m.Net, Devices: m.devices, Procs: s.procs, CPUs: s.cpus, Resources: s.resources, Links: linksOf(s)}).(*dst.World)
	sm.OnCrash(func() {
		if !sm.Killed() {
			return // a power loss: the host's devices hear of it from Crash
		}
		for _, c := range m.parts {
			if w, ok := dst.As[sim.ProcessWatcher](c.Value); ok {
				if sched.RaceSim() && m.isDevice(c) {
					devmark.Call1(s.S, w.ProcessGone, name) // race detection: device code
				} else {
					w.ProcessGone(name)
				}
			}
		}
	})
	if s.resources != nil {
		// The incarnation's end, for the handle registry: a clean end
		// (World.Exit) snapshots its open handles for the report, an
		// unclean one (crash, kill, power loss) drops them -- killed
		// goroutines run no defers, so their closes never come
		// ([leak-at-exit], [leak-crash-drops]). Restart runs the hooks
		// before it bumps the incarnation, so Exited still reports this
		// one's end.
		sm.OnCrash(func() {
			inc := sm.Incarnation
			if code, ok := sm.Exited(); ok {
				s.resources.SnapshotExited(sm, inc, code)
			} else {
				s.resources.Discard(sm, inc)
			}
		})
	}
	m.Procs = append(m.Procs, p)
	return p
}

// Boot starts the process's Start in its main goroutine, in the process's
// start directory: a restarted process is relaunched where its launcher
// first put it, not where a Chdir of the incarnation that died left it
// ([start-dir]).
func (p *Process) Boot() {
	p.resetCwd()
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
