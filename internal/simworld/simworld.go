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
//
// Depends on: dst, device, internal/devenv, internal/sched, device/simdisk,
// device/simnet
package simworld

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/faults"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/faultrun"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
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
	// Start is what clocks read at the start of the run (zero: Epoch).
	Start    time.Time
	Seed     uint64
	Watchdog time.Duration
	Logf     func(format string, args ...any)
	MaxTime  time.Duration
	MaxSteps uint64
	// Net configures the network. Zero latencies get defaults (50µs + a
	// 1ms mean tail).
	Net simnet.Options
	// NewNet, if set, makes the network instead of simnet.New(env, Net)
	// (env.Defaults is Net, defaults applied).
	NewNet func(env *devenv.NetEnv) device.Network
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
	Faults   *faultrun.Run
	Net      device.Network
	hooks    *devenv.Hooks
	machines map[string]*Machine
	order    []*Machine
}

// Machine is one simulated process: its goroutines, its disks (which
// outlive crashes) and its network address.
type Machine struct {
	Name  string
	M     *sched.Machine
	World *dst.World
	// Disks are the machine's disks, the root first, then those mounted
	// at MachineOptions.Mounts' directories, in directory order (Dirs[i]
	// is Disks[i]'s, "" for the root).
	Disks []device.Disk
	Dirs  []string
	// Net is the machine's attachment to the network.
	Net dst.Net
	// Start is the machine's main function, run on Restart.
	Start func(w *dst.World)
	sim   *Sim
}

// MachineOptions configure a machine.
type MachineOptions struct {
	Disk simdisk.Options
	// Mounts are further disks, each at a directory of the machine's tree
	// (simdisk.Mux): every name at or under it is on that disk.
	Mounts map[string]simdisk.Options
	// NewDisk, if set, makes each of the machine's disks (env.Mount() says
	// which) instead of simdisk.New(env, its options); env.Defaults is
	// those options.
	NewDisk func(env *devenv.Env) device.Disk
	// Clock is the machine's clock (default: true time). It persists
	// across restarts.
	Clock sched.Clock
}

// New starts a simulation.
func New(opts Options) *Sim {
	if opts.Net.MinLatency == 0 && opts.Net.MeanLatency == 0 {
		opts.Net.MinLatency, opts.Net.MeanLatency = 50*time.Microsecond, time.Millisecond
	}
	s := &Sim{
		S: sched.New(sched.Options{Seed: opts.Seed, Watchdog: opts.Watchdog, Logf: opts.Logf,
			MaxTime: opts.MaxTime, MaxSteps: opts.MaxSteps, AfterStep: opts.AfterStep,
			PCTDepth: opts.PCTDepth, PCTHorizon: opts.PCTHorizon, Forks: opts.Forks, Pairs: opts.Pairs, RecordSteps: opts.RecordSteps}),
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
	s.Faults = faultrun.New(s.S, opts.Faults, append(faults.All(), opts.Catalog...), faults.Groups(), opts.FaultRun)
	for _, g := range s.Faults.GroupOff {
		s.S.Logf("group %s: %s off this run", g.Group, strings.Join(g.Off, ", "))
	}
	s.Faults.Active = true
	s.hooks.Faults = s.Faults
	env := devenv.NewNetEnv(s.S, s.start, s.hooks)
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
		panic("simworld: duplicate machine " + name)
	}
	sm := s.S.NewMachine(name)
	sm.SetClock(opts.Clock)
	if s.Faults.StepsClocks() {
		sm.TagEras() // a fault may step its clock
	}
	if c := sm.Clock(); c != (sched.Clock{Rate: 1}) {
		s.S.Logf("machine %s clock: offset %v, rate %.6f", name, c.Offset, c.Rate)
	}
	m := &Machine{Name: name, M: sm, sim: s}
	newDisk := func(dir string, o simdisk.Options) device.Disk {
		env := devenv.NewEnv(s.S, sm, dir, s.hooks)
		env.Defaults = o
		if opts.NewDisk != nil {
			return opts.NewDisk(env)
		}
		return simdisk.New(env, o)
	}
	m.Disks, m.Dirs = []device.Disk{newDisk("", opts.Disk)}, []string{""}
	var fsys dst.FS = m.Disks[0]
	if len(opts.Mounts) > 0 {
		dirs := slices.Sorted(maps.Keys(opts.Mounts))
		for _, dir := range dirs {
			m.Disks = append(m.Disks, newDisk(dir, opts.Mounts[dir]))
		}
		m.Dirs = append(m.Dirs, dirs...)
		fsys = simdisk.NewMux(devenv.NewEnv(s.S, sm, "", s.hooks), m.Disks[0], dirs, m.Disks[1:])
	}
	m.Net = s.Net.Attach(devenv.Machine{M: sm})
	// A crash reaches the disks, in order, then the network.
	sm.OnCrash(func() {
		kind := devenv.Kind(sm)
		for _, d := range m.Disks {
			d.Crash(kind)
		}
		s.Net.Crash(name, kind)
	})
	m.World = worldhook.NewWorld(worldhook.Spec{Sched: s.S, Machine: sm, Epoch: s.start, FS: fsys, Net: m.Net, Procs: s.procs, CPUs: s.cpus}).(*dst.World)
	s.machines[name] = m
	s.order = append(s.order, m)
	return m
}

// Machines lists the machines in creation order.
func (s *Sim) Machines() []*Machine { return s.order }

// Boot runs the machine's Start function in a new goroutine.
func (m *Machine) Boot() {
	if m.Start == nil {
		panic("simworld: machine " + m.Name + " has no Start function")
	}
	// A boot is no task's work: a machine restarted from a workload
	// goroutine doesn't become part of that goroutine's work.
	m.sim.S.SpawnRoot(m.M, m.Name+".main", func() { m.Start(m.World) })
}

// Crash kills the machine: its goroutines stop for good and its disk loses
// what a power failure may lose. If called from the machine itself, it
// doesn't return.
func (m *Machine) Crash() { m.sim.S.Crash(m.M) }

// Kill kills the machine's process: its goroutines stop for good, but its
// host stays up, so its disk keeps everything written (see simfs). If
// called from the machine itself, it doesn't return.
func (m *Machine) Kill() { m.sim.S.Kill(m.M) }

// Restart brings a crashed machine back and boots it.
func (m *Machine) Restart() {
	m.sim.S.Restart(m.M)
	m.Boot()
}

// Pause stops the machine without crashing it; Resume lets it run again.
func (m *Machine) Pause() { m.sim.S.Pause(m.M) }

// Resume lets a paused machine run again.
func (m *Machine) Resume() { m.sim.S.Resume(m.M) }

// Paused reports whether the machine is paused.
func (m *Machine) Paused() bool { return m.M.Paused() }

// Dead reports whether the machine is crashed.
func (m *Machine) Dead() bool { return m.M.Dead() }

// Result is the outcome of a run.
type Result struct {
	Seed        uint64
	Err         error
	Fingerprint uint64
	Checkpoints []uint64
	Steps       uint64
	SimTime     time.Duration
}

// Run runs main as the first goroutine of machine "main" until it returns
// (like a Go program's main), a goroutine panics, or the run deadlocks,
// then ends every remaining goroutine.
func (s *Sim) Run(main func(w *dst.World)) Result { return s.RunOn(s.Machine("main"), main) }

// RunOn is Run with main on machine m.
func (s *Sim) RunOn(m *Machine, main func(w *dst.World)) Result {
	t := s.S.Spawn(m.M, "main", func() { main(m.World) })
	err := s.S.Run(t.Done)
	s.S.Shutdown()
	if err == nil {
		err = s.S.ShutdownErr()
	}
	return Result{
		Seed:        s.S.Seed(),
		Err:         err,
		Fingerprint: s.S.Fingerprint(),
		Checkpoints: s.S.Checkpoints(),
		Steps:       s.S.Steps(),
		SimTime:     s.S.Now(),
	}
}

// Run is New(opts).Run(main).
func Run(opts Options, main func(w *dst.World)) Result { return New(opts).Run(main) }

var (
	_ device.Disk    = (*simdisk.FS)(nil)
	_ device.Network = (*simnet.Network)(nil)
)

// SimNet is the network as a simnet (nil if it is another device).
func (s *Sim) SimNet() *simnet.Network {
	n, _ := s.Net.(*simnet.Network)
	return n
}

// SimDisk is the machine's i'th disk as a simdisk (nil if it is another
// device).
func (m *Machine) SimDisk(i int) *simdisk.FS {
	d, _ := m.Disks[i].(*simdisk.FS)
	return d
}
