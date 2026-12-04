// Package simworld builds simulated Worlds on the scheduler: one per
// machine, sharing a clock and a seed, each machine with its own disk.
// The runner (dsttest) is the public way to use it.
//
// Verified:
//   - [crash-restart] Restart reruns the machine's Start function on the
//     disk the crash left. Synced data and names are there; the rest is
//     whatever the disk's crash rules allow.
//   - [power-loss-is-a-crash] Power loss inside an I/O call crashes the
//     machine; the call never returns.
//   - [dead-timers-stop] Timers and tickers die with the incarnation that
//     created them.
//   - [runs-end] A run that exceeds its time or step limit fails instead
//     of running forever.
//   - [clocks-are-local] A machine's Now, sleeps, timers, context and
//     connection deadlines follow its own clock (offset + rate x true
//     time), which never goes backwards.
//   - [clock-survives-restart] A restarted machine's clock carries on.
//   - [rand-replays] A machine's Rand (its numbers, CryptoRead and
//     CryptoReader) draws the same for the same seed; machines and seeds
//     draw differently.
//   - [pause-stops-a-machine] A paused machine takes no steps; its sleeps
//     and timers return at the resume, not before; data sent to it waits;
//     other machines run normally.
//   - [udp-faults] Without faults every datagram arrives exactly once;
//     with them, datagrams are lost, duplicated and reordered.
//   - [udp-partition-drops] A datagram sent across a partition is dropped,
//     not held.
//   - [udp-pause-buffers] A paused machine's socket keeps up to 256
//     datagrams for when it resumes and drops the rest.
//   - [udp-crash-drops] Datagrams to a crashed machine are dropped; its
//     sockets don't survive the restart, which can bind the same ports.
//   - [udp-links] With Links, a slow link delays its datagrams by its added
//     latency and a lossy link loses its share of them (never
//     retransmitted), drawing from their own stream so the network's other
//     draws stay put; once the network is calm, losses stop and slowness
//     stays. Links with zero shares change nothing.
//   - [udp-blocked] A link that blocks UDP drops every datagram while TCP
//     on it flows, until the network is calm.
//   - [mounts] A host's tree over several disks (mux.go): every
//     operation on a name at or under a mount's directory reaches that
//     disk and no other, so its rules, fill and stalls are its own; a
//     rename or link between disks fails with EXDEV, and removing or
//     renaming a mount point with EBUSY, each after the names involved
//     are resolved as Linux resolves them, by ordinary Stat calls on
//     their disks (rename: both parents, EXDEV, the old name, EBUSY;
//     link: the old name, the new one's parent, EEXIST, EXDEV), so a
//     refusal waits out a stalled disk and a missing name is ENOENT on
//     any disk; names in files, entries and errors are the host-tree
//     names; each disk draws from streams of its own, so adding one
//     changes no other's crashes.
//   - [mount-ancestor-busy] Renaming a directory that holds a mount
//     point, or renaming onto one, fails with EBUSY and changes nothing.
//
// Depends on: dst, device, internal/devenv, internal/sched, device/simdisk,
// device/simnet
package simworld

import (
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/faults"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
	"github.com/prince776/go-dst-kit/sim"
)

// Epoch is what a simulated World's clock reads at the start of a run,
// unless Options.Start says otherwise.
var Epoch = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

// Options configure a simulation.
type Options struct {
	// Forks continue the run with fresh randomness (sched.Options.Forks).
	Forks []sched.Fork
	// Pairs records interleaving pairs (sched.Options.Pairs).
	Pairs bool
	// RecordSteps records every step (sched.Options.RecordSteps).
	RecordSteps bool
	// BreakAt and OnBreak stop at a step (sched.Options').
	BreakAt uint64
	OnBreak func()
	// Start is what clocks read at the start of the run (zero: Epoch).
	Start    time.Time
	Seed     uint64
	Watchdog time.Duration
	// StallWarn, BusyAfter and StrictEscapes are sched.Options'.
	StallWarn, BusyAfter time.Duration
	StrictEscapes        bool
	Logf                 func(format string, args ...any)
	MaxTime              time.Duration
	MaxSteps             uint64
	// Net configures the network. Zero latencies get defaults (50µs + a
	// 1ms mean tail).
	Net simnet.Options
	// NewNet, if set, makes the network instead of simnet.New(env, Net)
	// (env.Defaults is Net, defaults applied).
	NewNet func(env *devenv.Env) device.Network
	// Hooks are the runner's side of the devices' Envs (nil: none). Its
	// Faults is set to the run's faults.
	Hooks *devenv.Hooks
	// Faults are the faults the devices may inject (env.Happens, env.Has),
	// resolved against package faults' catalog plus Catalog; FaultRun is
	// what they may know of the run. The faults are active from the start
	// (Sim.Faults.Active): the runner (dsttest) turns them off outside its
	// fault phase.
	Faults   fault.Mix
	Catalog  []fault.Fault
	FaultRun fault.Run
	// AfterStep runs after every scheduling step (see sched.Options).
	AfterStep func() error
	// PCTDepth and PCTHorizon select PCT scheduling (see sched.Options).
	PCTDepth   int
	PCTHorizon uint64
	// Procs and CPUs are what the machines' Worlds report as GOMAXPROCS
	// and NumCPU (0: 1, and at least Procs).
	Procs, CPUs int
}

// Sim is one simulated run.
type Sim struct {
	start time.Time // what clocks read at the start of the run
	procs int       // Options.Procs and CPUs
	cpus  int
	S     *sched.Scheduler
	// Faults are the run's faults.
	Faults   *injector.Faults
	Net      device.Network
	hooks    *devenv.Hooks
	machines map[string]*Machine
	order    []*Machine
}

// Machine is one simulated host and its main process: its disks (which
// outlive power losses), its network address, and its processes, which
// share its clock, disks and address.
type Machine struct {
	Name string
	// M and World are the main process's (Procs[0]).
	M     *sched.Machine
	World *dst.World
	// Dev runs the host's devices (their goroutines and timers): it ends
	// only when the host loses power. DevWorld is its World.
	Dev      *sched.Machine
	DevWorld *dst.World
	// Disks are the root disk, then the mounted ones, at
	// MachineOptions.Mounts' directories, in directory order (Dirs[i]
	// is Disks[i]'s, "" for the root).
	Disks []device.Disk
	Dirs  []string
	// Net is the host's network attachment, its processes' dst.Net.
	Net dst.Net
	// Start runs the main process (again after each restart).
	Start func(w *dst.World)
	Procs []*Process
	// Comps are the host's named devices that aren't mounted disks, in
	// the order made.
	Comps   []Comp
	devices map[string]any // every named device (dst.Device)
	// parts are every component of the host, disks included ("root",
	// a mount's directory or device name, a device's name), in name
	// order: the order the simulation calls them in.
	parts []Comp
	fs    dst.FS
	sim   *Sim
	down  bool // powered off
	boots int  // power-ons
}

// Comp is a named device of a host.
type Comp struct {
	Name  string
	Value any
}

// Process is one process on a host: its goroutines and its World.
type Process struct {
	Name  string // the host's for its main process, else "host/name"
	M     *sched.Machine
	World *dst.World
	Start func(w *dst.World)
	Host  *Machine
}

// MachineOptions configure a machine.
type MachineOptions struct {
	Disk simdisk.Options
	// Mounts are further disks, each at a directory of the machine's tree
	// (simdisk's mux): every name at or under it is on that disk.
	Mounts map[string]simdisk.Options
	// NewDisk, if set, makes each of the machine's disks (env.Mount() says
	// which) instead of simdisk.New(env, its options); env.Defaults is
	// those options.
	NewDisk func(env *devenv.Env, mount string) device.Disk
	// Clock is the machine's clock (default: true time). It persists
	// across restarts.
	Clock sched.Clock
	// Devices are the host's named devices (dst.Device), made in order
	// on its devices machine.
	Devices []DeviceSpec
}

// DeviceSpec is a named device: Make builds it, once, with an Env named
// "HOST/Name". With Mount, it is a disk (a device.Disk) mounted at that
// directory of the host's tree, as MachineOptions.Mounts' are.
type DeviceSpec struct {
	Name  string
	Make  func(env *devenv.Env) any
	Mount string
}

// New starts a simulation.
func New(opts Options) *Sim {
	if opts.Net.MinLatency == 0 && opts.Net.MeanLatency == 0 {
		opts.Net.MinLatency, opts.Net.MeanLatency = 50*time.Microsecond, time.Millisecond
	}
	s := &Sim{
		S: sched.New(sched.Options{Seed: opts.Seed, Watchdog: opts.Watchdog, StallWarn: opts.StallWarn, BusyAfter: opts.BusyAfter, StrictEscapes: opts.StrictEscapes, Logf: opts.Logf,
			MaxTime: opts.MaxTime, MaxSteps: opts.MaxSteps, AfterStep: opts.AfterStep,
			PCTDepth: opts.PCTDepth, PCTHorizon: opts.PCTHorizon, Forks: opts.Forks, Pairs: opts.Pairs, RecordSteps: opts.RecordSteps, BreakAt: opts.BreakAt, OnBreak: opts.OnBreak}),
		machines: map[string]*Machine{},
	}
	s.start = Epoch
	s.procs, s.cpus = opts.Procs, opts.CPUs
	if !opts.Start.IsZero() {
		s.start = opts.Start
	}
	s.hooks = opts.Hooks
	if s.hooks == nil {
		s.hooks = &devenv.Hooks{}
	}
	s.Faults = injector.NewFaults(s.S, opts.Faults, append(faults.All(), opts.Catalog...), faults.Groups(), opts.FaultRun)
	for _, g := range s.Faults.GroupOff {
		s.S.Logf("group %s: %s off this run", g.Group, strings.Join(g.Off, ", "))
	}
	s.Faults.Active = true
	s.hooks.Faults = s.Faults
	s.hooks.PowerOff = func(host string) { s.machines[host].Crash() }
	fabric := s.S.NewMachine("network")
	fabric.Internal = true
	fw := worldhook.NewWorld(worldhook.Spec{Sched: s.S, Machine: fabric, Epoch: s.start, Procs: s.procs, CPUs: s.cpus}).(*dst.World)
	env := devenv.NewEnv(s.S, fabric, fw, "fabric", "", "network", "net/", s.hooks)
	env.Defaults = opts.Net
	if opts.NewNet != nil {
		s.Net = opts.NewNet(env)
	} else {
		s.Net = simnet.New(env, opts.Net)
	}
	return s
}

// Machine returns the named machine, creating it (with default options)
// on first use.
func (s *Sim) Machine(name string) *Machine {
	if m, ok := s.machines[name]; ok {
		return m
	}
	return s.AddMachine(name, MachineOptions{})
}

// AddMachine creates a machine.
func (s *Sim) AddMachine(name string, opts MachineOptions) *Machine {
	if _, ok := s.machines[name]; ok {
		panic("simworld: duplicate host " + name)
	}
	sm := s.S.NewMachine(name)
	sm.SetClock(opts.Clock)
	if s.Faults.StepsClocks() {
		sm.TagEras() // a fault may step its clock
	}
	if c := sm.Clock(); c != (sched.Clock{Rate: 1}) {
		s.S.Logf("host %s clock: offset %v, rate %.6f", name, c.Offset, c.Rate)
	}
	dev := s.S.NewProcess(sm.Host(), name+"/devices")
	dev.Internal = true
	m := &Machine{Name: name, M: sm, Dev: dev, sim: s}
	m.DevWorld = worldhook.NewWorld(worldhook.Spec{Sched: s.S, Machine: dev, Epoch: s.start, Procs: s.procs, CPUs: s.cpus}).(*dst.World)
	newDisk := func(dir string, o simdisk.Options) device.Disk {
		label := "machine/" + name + "/disk"
		comp := name + "/root"
		if dir != "" {
			dir = path.Clean(dir)
			label += "@" + dir // a mounted disk: streams of its own
			comp = name + "/" + dir
		}
		env := devenv.NewEnv(s.S, dev, m.DevWorld, comp, name, label, "config/"+label+"/", s.hooks)
		o.Dir = dir
		env.Defaults = o
		if opts.NewDisk != nil {
			return opts.NewDisk(env, dir)
		}
		return simdisk.New(env, o)
	}
	m.Disks, m.Dirs = []device.Disk{newDisk("", opts.Disk)}, []string{""}
	m.fs = m.Disks[0]
	m.devices = map[string]any{}
	mounted := map[string]device.Disk{}
	partName := map[string]string{} // a mounted disk's component name, by directory
	for _, d := range opts.Devices {
		if _, dup := m.devices[d.Name]; dup || d.Name == "" || strings.Contains(d.Name, "/") {
			panic("simworld: host " + name + ": device name " + strconv.Quote(d.Name) + " is empty, has a slash, or is taken")
		}
		env := devenv.NewEnv(s.S, dev, m.DevWorld, name+"/"+d.Name, name, "machine/"+name+"/device/"+d.Name, "config/machine/"+name+"/device/"+d.Name+"/", s.hooks)
		o := opts.Disk // a disk device may be our default disk (dsttest.DefaultDisk)
		if d.Mount != "" {
			o.Dir = path.Clean(d.Mount)
		}
		env.Defaults = o
		v := d.Make(env)
		m.devices[d.Name] = v
		if d.Mount == "" {
			m.Comps = append(m.Comps, Comp{Name: d.Name, Value: v})
			continue
		}
		disk, ok := v.(device.Disk)
		if !ok {
			panic("simworld: host " + name + ": device " + d.Name + " is mounted, but isn't a device.Disk")
		}
		mounted[path.Clean(d.Mount)] = disk
		partName[path.Clean(d.Mount)] = d.Name
	}
	if len(opts.Mounts) > 0 || len(mounted) > 0 {
		var dirs []string
		for _, dir := range slices.Sorted(maps.Keys(opts.Mounts)) {
			if mounted[path.Clean(dir)] != nil {
				panic("simworld: host " + name + ": two disks mounted at " + dir)
			}
			mounted[path.Clean(dir)] = newDisk(dir, opts.Mounts[dir])
			partName[path.Clean(dir)] = path.Clean(dir)
		}
		for _, dir := range slices.Sorted(maps.Keys(mounted)) {
			m.Disks = append(m.Disks, mounted[dir])
			dirs = append(dirs, dir)
		}
		m.Dirs = append(m.Dirs, dirs...)
		m.fs = newMux(m.Disks[0], dirs, m.Disks[1:])
	}
	m.parts = []Comp{{Name: "root", Value: m.Disks[0]}}
	for i, dir := range m.Dirs[1:] {
		m.parts = append(m.parts, Comp{Name: partName[dir], Value: m.Disks[1+i]})
	}
	m.parts = append(m.parts, m.Comps...)
	slices.SortStableFunc(m.parts, func(a, b Comp) int { return strings.Compare(a.Name, b.Name) })
	m.Net = s.Net.Attach(hostView{m})
	p := m.newProcess(sm, name)
	m.World = p.World
	s.machines[name] = m
	s.order = append(s.order, m)
	return m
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

// hostView is a host as the network sees it (sim.Host).
type hostView struct{ m *Machine }

func (h hostView) Name() string      { return h.m.Name }
func (h hostView) World() *dst.World { return h.m.DevWorld }
func (h hostView) Up() bool          { return !h.m.down }
func (h hostView) Boots() int        { return h.m.boots }

// Machines lists the machines in creation order.
func (s *Sim) Machines() []*Machine { return s.order }

// Boot runs the machine's Start function in a new goroutine.
func (m *Machine) Boot() {
	if m.Start == nil {
		panic("simworld: host " + m.Name + " has no Start function")
	}
	m.Procs[0].Start = m.Start
	m.Procs[0].Boot()
}

// Boot starts the process's Start in its main goroutine.
func (p *Process) Boot() {
	p.Host.sim.S.SpawnRoot(p.M, p.Name+".main", func() { p.Start(p.World) })
}

// Crash cuts the host's power, in sim's lifecycle order: every process
// and the devices' goroutines stop (none runs again), then each
// component hears Crash, in name order, then the fabric HostDown; no
// ProcessGone. A goroutine of the host calling it (a component's
// CrashSelf) never returns: it stops last, being the one running.
func (m *Machine) Crash() {
	if m.down {
		return
	}
	m.down = true
	s := m.sim.S
	var self *sched.Machine
	var cur *sched.Task
	if s.InTask() { // else a callback between steps (a timer of the runner's)
		cur = s.Current()
	}
	for _, sm := range append([]*sched.Machine{m.Dev}, m.procMachines()...) {
		if cur != nil && cur.Machine == sm && !cur.Done() {
			self = sm
			continue
		}
		s.Crash(sm)
	}
	for _, c := range m.parts {
		if cr, ok := dst.As[sim.Crasher](c.Value); ok {
			cr.Crash()
		}
	}
	m.sim.Net.HostDown(m.Name)
	if self != nil {
		s.Crash(self)
	}
}

func (m *Machine) procMachines() []*sched.Machine {
	var ms []*sched.Machine
	for _, p := range m.Procs {
		ms = append(ms, p.M)
	}
	return ms
}

// Kill kills the main process alone: the host stays up.
func (m *Machine) Kill() { m.Procs[0].Kill() }

// Kill kills the process alone (kill -9): the host stays up, and its
// devices release what it held (ProcessGone).
func (p *Process) Kill() {
	if !p.Host.down {
		p.Host.sim.S.Kill(p.M)
	}
}

// Restart brings the host back: after a power loss it powers on and
// boots every process; otherwise it restarts the main process if it
// died.
func (m *Machine) Restart() {
	if !m.down {
		m.Procs[0].Start = m.Start
		m.Procs[0].Restart()
		return
	}
	m.Procs[0].Start = m.Start
	for _, p := range m.PowerOn() {
		p.Boot()
	}
}

// PowerOn powers the host on if it is off, and brings back every dead
// process without starting it (the caller boots those it returns).
func (m *Machine) PowerOn() []*Process {
	s := m.sim.S
	if m.down {
		m.down = false
		m.boots++
		s.Restart(m.Dev)
		for _, c := range m.parts {
			if r, ok := dst.As[sim.Restarter](c.Value); ok {
				r.Restart()
			}
		}
	}
	var back []*Process
	for _, p := range m.Procs {
		if p.M.Dead() {
			s.Restart(p.M)
			back = append(back, p)
		}
	}
	return back
}

// Restart starts a dead process again on its host, which must be up.
func (p *Process) Restart() {
	if p.Host.down || !p.M.Dead() {
		return
	}
	p.Host.sim.S.Restart(p.M)
	p.Boot()
}

// Pause freezes every process of the host (a VM stall); Resume thaws
// them. The devices carry on.
func (m *Machine) Pause() {
	for _, p := range m.Procs {
		m.sim.S.Pause(p.M)
	}
}
func (m *Machine) Resume() {
	for _, p := range m.Procs {
		m.sim.S.Resume(p.M)
	}
}

// Paused reports whether the main process is paused.
func (m *Machine) Paused() bool { return m.M.Paused() }

// Dead reports whether the main process is down (a kill or a power loss).
func (m *Machine) Dead() bool { return m.M.Dead() }

// Down reports whether the host has no power.
func (m *Machine) Down() bool { return m.down }

// Result is the outcome of a run.
type Result struct {
	Seed        uint64
	Err         error
	Fingerprint uint64
	Checkpoints []uint64
	Steps       uint64
	SimTime     time.Duration
	Warnings    []sched.Warning // possible escapes the run went on past
}

// Run runs main as the first goroutine of machine "main" until it returns
// (like a Go program's main), a goroutine panics, or the run deadlocks;
// every goroutine that hasn't returned then stays parked for good, running
// none of its defers (sched's [killed-runs-no-defers]).
func (s *Sim) Run(main func(w *dst.World)) Result { return s.RunOn(s.Machine("main"), main) }

// RunOn is Run with main on machine m.
func (s *Sim) RunOn(m *Machine, main func(w *dst.World)) Result {
	t := s.S.Spawn(m.M, "main", func() { main(m.World) })
	err := s.S.Run(t.Done)
	s.S.Shutdown()
	return Result{
		Seed:        s.S.Seed(),
		Err:         err,
		Fingerprint: s.S.Fingerprint(),
		Checkpoints: s.S.Checkpoints(),
		Steps:       s.S.Steps(),
		SimTime:     s.S.Now(),
		Warnings:    s.S.Warnings(),
	}
}

// Run is New(opts).Run(main).
func Run(opts Options, main func(w *dst.World)) Result { return New(opts).Run(main) }

var (
	_ device.Disk    = (*simdisk.Disk)(nil)
	_ device.Network = (*simnet.Network)(nil)
)

// SimNet is the network as a simnet (nil if it is another device).
func (s *Sim) SimNet() *simnet.Network {
	n, _ := s.Net.(*simnet.Network)
	return n
}

// SimDisk is the machine's i'th disk as a simdisk (nil if it is another
// device).
func (m *Machine) SimDisk(i int) *simdisk.Disk {
	d, _ := m.Disks[i].(*simdisk.Disk)
	return d
}

// Release lets go of what the run owns once its result is complete
// (sched's Scheduler.Release), then calls Release on each device that is
// a device.Releaser (each host's disks and devices, hosts in order and
// devices by name, then the network) and reports true: the goroutines
// the run left parked hold only shells. A run the watchdog aborted is
// left whole, devices too, and Release reports false: its last
// goroutine may still be running.
func (s *Sim) Release() bool {
	if !s.S.Release() {
		return false
	}
	for _, m := range s.order {
		for _, p := range m.parts {
			if r, ok := p.Value.(device.Releaser); ok {
				r.Release()
			}
		}
		m.sim, m.Start, m.Procs, m.Comps, m.parts, m.devices = nil, nil, nil, nil, nil, nil
	}
	if r, ok := s.Net.(device.Releaser); ok {
		r.Release()
	}
	s.Faults, s.hooks, s.machines, s.order = nil, nil, nil, nil
	return true
}
