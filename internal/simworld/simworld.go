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
// Depends on: dst, device, internal/devenv, internal/devmark, internal/resourcetrack,
// internal/sched, internal/lockdep, device/simdisk, device/simnet
package simworld

import (
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/links"
	"github.com/prince776/go-dst-kit/internal/lockdep"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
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
	OnBreak func(ended bool)
	// AtStep and OnAt stop at a step between steps (the scheduler's StopAt).
	AtStep uint64
	OnAt   func(t *sched.Task)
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
	// WorkChance and WorkMax let goroutines' work take time (see
	// sched.Options).
	WorkChance float64
	WorkMax    time.Duration
	// Swaps and RunnableFrom..RunnableTo: see sched.Options.
	Swaps                    []sched.Swap
	RunnableFrom, RunnableTo uint64
	// Procs and CPUs are what the machines' Worlds report as GOMAXPROCS
	// and NumCPU (0: 1, and at least Procs).
	Procs, CPUs int
	// Leaks, LeaksAtExit and UseAfterClose turn on resource tracking for
	// the run: internal/resourcetrack's registry is made, and each
	// process's World wraps its FS and Net so every handle they make is
	// registered, and each process incarnation's end is recorded. The
	// runner's detectors read the registry (dsttest's leaks and
	// use-after-close). Tracking itself changes nothing the program or
	// the scheduler sees; Leaks' judging adds garbage collections
	// (dsttest's [leak-no-schedule-change]).
	Leaks         bool
	LeaksAtExit   bool
	UseAfterClose bool
	// Lockdep turns on lock-order-inversion detection for the run
	// (internal/lockdep watches every dst.Mutex/dst.RWMutex take and
	// release by simulated goroutines; LockdepReport collects the
	// findings for the end of the seed). The run itself is unchanged:
	// same seed, same schedule, on or off.
	Lockdep bool
	// LockdepExcuse is the sweep's excuse list (dsttest's
	// Options.LockdepExcuse), already parsed for the sweep (the runner
	// rejects a malformed entry before any seed runs): a cycle it fully
	// covers is counted as excused, not a finding.
	LockdepExcuse []string
	// LockdepMaxOrders is the run's cap on recorded lock orders
	// (dsttest's Options.LockdepMaxOrders, -dst.lockdepmax): 0 or less
	// takes the default. The runner rejects a negative one before any
	// seed runs, so it can't reach here.
	LockdepMaxOrders int
	// Links records what woke each goroutine whose network or disk call
	// returned after it waited (internal/links), for the bundle's
	// links.tsv.gz. Only in a run that records its steps: the wrappers it
	// puts on every process's FS and Net change no decision.
	Links bool
}

// Sim is one simulated run.
type Sim struct {
	start time.Time // what clocks read at the start of the run
	procs int       // Options.Procs and CPUs
	cpus  int
	S     *sched.Scheduler
	// Faults are the run's faults.
	Faults *injector.Faults
	Net    device.Network
	// resources is the run's handle tracking (Options.Leaks, LeaksAtExit,
	// UseAfterClose); nil when tracking is off. Unlike lockdep's detector
	// it survives Release: the entries stay readable after it (the
	// leaks scan itself runs before Release, which drops pending timers).
	resources *resourcetrack.Registry
	links     *links.Log        // the run's I/O links (Options.Links); nil when off
	lockdep   *lockdep.Detector // the run's lock-order detection (Options.Lockdep); nil when off
	hooks     *devenv.Hooks
	machines  map[string]*Machine
	order     []*Machine
}

// New starts a simulation.
func New(opts Options) *Sim {
	if opts.Net.MinLatency == 0 && opts.Net.MeanLatency == 0 {
		opts.Net.MinLatency, opts.Net.MeanLatency = 50*time.Microsecond, time.Millisecond
	}
	s := &Sim{
		S: sched.New(sched.Options{Seed: opts.Seed, Watchdog: opts.Watchdog, StallWarn: opts.StallWarn, BusyAfter: opts.BusyAfter, StrictEscapes: opts.StrictEscapes, Logf: opts.Logf,
			MaxTime: opts.MaxTime, MaxSteps: opts.MaxSteps, AfterStep: opts.AfterStep,
			PCTDepth: opts.PCTDepth, PCTHorizon: opts.PCTHorizon, WorkChance: opts.WorkChance, WorkMax: opts.WorkMax, Forks: opts.Forks, Pairs: opts.Pairs, RecordSteps: opts.RecordSteps, BreakAt: opts.BreakAt, OnBreak: opts.OnBreak,
			Swaps: opts.Swaps, RunnableFrom: opts.RunnableFrom, RunnableTo: opts.RunnableTo}),
		machines: map[string]*Machine{},
	}
	if opts.AtStep != 0 {
		s.S.StopAt(opts.AtStep, opts.OnAt)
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
	if opts.Leaks || opts.LeaksAtExit || opts.UseAfterClose {
		// Before any machine is made: each process's crash hook goes on
		// as it's made (newProcess), and its World wraps its FS and Net
		// from the registry (dst's newWorld).
		s.resources = resourcetrack.New()
		if opts.Leaks || opts.LeaksAtExit {
			s.resources.JudgeEnds() // [leak-judged-at-end]
		}
		s.resources.UAC = opts.UseAfterClose // [uac-recorded]
		s.S.Resources = s.resources          // every World of the run, a device's too, finds it
	}
	if opts.Links && opts.RecordSteps {
		s.links = links.New(s.S.Steps, func() int64 { return int64(s.S.Now()) })
	}
	if opts.Lockdep {
		// Before any machine is made: each one's crash hook goes on as
		// it's made (sched.NewProcess), and the fabric is next. The
		// excuse list is already parsed for the sweep (the runner
		// rejected a malformed entry), so NewWithExcuses can't fail here.
		var err error
		s.lockdep, err = lockdep.NewWithExcuses(opts.LockdepExcuse, opts.LockdepMaxOrders)
		if err != nil {
			panic("simworld: " + err.Error())
		}
		s.S.SetLockObserver(s.lockdep)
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
	switch {
	case sched.RaceSim() && opts.NewNet != nil: // race detection: the fabric's construction is device code
		s.Net = devmark.Ret1(s.S, opts.NewNet, env)
	case sched.RaceSim():
		s.Net = devmark.Ret2(s.S, simnet.New, sim.Env(env), opts.Net)
	case opts.NewNet != nil:
		s.Net = opts.NewNet(env)
	default:
		s.Net = simnet.New(env, opts.Net)
	}
	return s
}

// Machines lists the machines in creation order.
func (s *Sim) Machines() []*Machine { return s.order }

// Resources is the run's handle registry (nil when tracking was off),
// for the detectors at the seed's end. It survives Release (unlike
// lockdep's detector, whose report is read before): the entries stay
// readable after it.
func (s *Sim) Resources() *resourcetrack.Registry { return s.resources }

// linksOf is the log as the Spec holds it: a nil any, never a typed nil.
func linksOf(s *Sim) any {
	if s.links == nil {
		return nil
	}
	return s.links
}

// Links is the run's I/O link log (nil when Options.Links was off).
func (s *Sim) Links() *links.Log { return s.links }

// LockdepReport is the run's lock-order findings, rendered for the
// end-of-seed failure, and "" when the run had none (or detection was
// off). Read it after RunOn, before Release.
func (s *Sim) LockdepReport() string {
	if s.lockdep == nil {
		return ""
	}
	return s.lockdep.Report()
}

// LockdepStats is the run's lock-order-detection numbers (the seed's
// record: the sweep's summary line and the edge cap's note are built
// from them), zeroed with On false when detection was off. Read it
// after RunOn, before Release.
func (s *Sim) LockdepStats() lockdep.Stats {
	if s.lockdep == nil {
		return lockdep.Stats{}
	}
	return s.lockdep.Stats()
}

// LockdepStaleExcuses is the run's excuse entries (Options.LockdepExcuse)
// that excused nothing, for the sweep's stale note; nil when detection
// was off, there were no excuses, or every one excused a cycle. An
// entry unused by this run is not yet stale: the sweep's note is over
// the whole sweep, and LockdepUsedExcuses' entries are subtracted from
// these. Read it after RunOn, before Release.
func (s *Sim) LockdepStaleExcuses() []string {
	if s.lockdep == nil {
		return nil
	}
	return s.lockdep.StaleExcuses()
}

// LockdepUsedExcuses is the run's excuse entries that excused at least
// one cycle: with LockdepStaleExcuses' it gives the sweep's stale note
// its meaning over the whole sweep. Read it after RunOn, before Release.
func (s *Sim) LockdepUsedExcuses() []string {
	if s.lockdep == nil {
		return nil
	}
	return s.lockdep.UsedExcuses()
}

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

// Release lets go of what the run owns once its result is complete
// (sched's Scheduler.Release), then calls Release on each device that is
// a device.Releaser (each host's disks and devices, hosts in order and
// devices by name, then the network) and reports true: the goroutines
// the run left parked hold only shells. A run the watchdog aborted is
// left whole, devices too, and Release reports false: its last
// goroutine may still be running. So is a run that a goroutine the World
// didn't start had used.
func (s *Sim) Release() bool {
	if !s.S.Release() {
		return false
	}
	for _, m := range s.order {
		for _, p := range m.parts {
			if r, ok := p.Value.(device.Releaser); ok {
				if sched.RaceSim() && m.isDevice(p) {
					devmark.Call(nil, r.Release) // race detection: device code (after the run: no task)
				} else {
					r.Release()
				}
			}
		}
		m.sim, m.Start, m.Procs, m.Comps, m.parts, m.devices = nil, nil, nil, nil, nil, nil
	}
	if r, ok := s.Net.(device.Releaser); ok {
		if sched.RaceSim() {
			devmark.Call(nil, r.Release)
		} else {
			r.Release()
		}
	}
	// s.resources stays: the detectors read it after Release (Resources).
	// Emptied in place: every device's Env has it, and through it the
	// runner's harness. No fault is active on what is left.
	*s.hooks = devenv.Hooks{Faults: &injector.Faults{}}
	s.Faults, s.hooks, s.machines, s.order, s.lockdep = nil, nil, nil, nil, nil
	return true
}
