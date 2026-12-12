package dsttest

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
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/sim"
)

// Host is a simulated host: its main process (the start function given
// to Harness.Host), any further processes (Harness.Process), its disks and
// its network address. The runner may power it off, restart it, freeze
// it and partition it, and kill its processes.
type Host struct {
	m          *simworld.Machine
	h          *Harness
	neverCrash bool
	lost       bool
	service    bool       // Harness.Service
	procs      []*Process // its main process first
	frozen     bool       // a host freeze (host.pause, Host.Pause) holds it
	held       []*Process // the processes the freeze paused: Resume resumes these alone
	devices    []simworld.DeviceSpec
	labels     map[string]string // Labels
	mounts     []string
	env        []string                                 // Env
	disk       func(env sim.Env) device.Disk            // RootDisk
	mountDisks map[string]func(env sim.Env) device.Disk // Mount's Disk
	dir        string                                   // Dir: the main process's start directory
}

// HostOption configures a host. All options are this package's
// constructors'.
type HostOption interface{ applyHost(*Host) }

// hostOpt makes a function a HostOption.
type hostOpt func(*Host)

func (f hostOpt) applyHost(m *Host) { f(m) }

// NeverCrash exempts a host from the runner's crashes: faults never
// power it off, kill it or lose it (fault.Host.Spared), and its disks
// inject no errors and never lose power inside an I/O call. It can still
// be partitioned and paused, and the test can still power it off with
// m.PowerOff.
func NeverCrash() HostOption { return hostOpt(func(m *Host) { m.neverCrash = true }) }

// Dir is the working directory the process starts in at every boot and
// restart (dst.Getwd, and where its relative names resolve), as a parent
// launching a child chooses one: the host's tree's root by default.
// Given to Host, it is the main process's; given to Process, that
// process's. A Chdir of an incarnation that dies doesn't survive: a
// restarted process is relaunched here ([start-dir]). dir is relative to
// the host's tree: Dir panics on an absolute dir or one that escapes it
// (".."); "" and "." are the root. The directory needn't exist: the
// process's first relative name fails against it as os's do from a
// directory that isn't there.
func Dir(dir string) interface {
	HostOption
	ProcessOption
} {
	clean := path.Clean(dir)
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
		panic("dsttest: Dir(" + strconv.Quote(dir) + "): a start directory is a directory inside the host's tree (\"wal\", \"data/wal\")")
	}
	if clean == "." {
		clean = ""
	}
	return dirOpt{dir: clean}
}

// dirOpt is Dir's option, a host's and a process's.
type dirOpt struct{ dir string }

func (o dirOpt) applyHost(m *Host)       { m.dir = o.dir }
func (o dirOpt) applyProcess(p *Process) { p.dir = o.dir }

// Env gives each of the host's processes an environment ("KEY=value"
// entries, as os.Environ lists them), which it starts with at every boot
// and restart: what dst's Getenv, LookupEnv and Environ read, per
// process, where os's environment is one for every simulated process.
func Env(kv ...string) HostOption {
	return hostOpt(func(m *Host) { m.env = append(m.env, kv...) })
}

// Labels labels the host (fault.Labeled picks hosts by label:
// "role": "leader-candidate").
func Labels(kv map[string]string) HostOption {
	return hostOpt(func(m *Host) {
		if m.labels == nil {
			m.labels = map[string]string{}
		}
		maps.Copy(m.labels, kv)
	})
}

// Device gives the host a named device: mk makes it, once, before the
// host boots, with an Env named "HOST/name" (its streams, markers and
// faults its own), on the host (sim.Env). The host's
// processes reach it with dst.Device[T](w, name) (dst.Devices,
// dst.OnlyDevice); in production, realworld.Options.Devices gives the
// real one under the same name. It hears of the host's power losses
// (sim.Crasher), its processes' deaths (sim.ProcessWatcher) and its
// power-ons (sim.Restarter), and fault.Devices[T](name) targets it. A
// disk mounted in the host's tree is Mount's, with Named. The names
// "root" and "net" are taken: every host has its root disk and the run's
// network under them (dst.Device[T](w, "root"), dst.Device[T](w, "net")).
func Device[T any](name string, mk func(env sim.Env) T) HostOption {
	return hostOpt(func(m *Host) {
		m.devices = append(m.devices, simworld.DeviceSpec{Name: name, Make: func(env *devenv.Env) any { return mk(env) }})
	})
}

// RootDisk gives the host a root disk of the test's own (package device)
// instead of DefaultDisk: mk makes it, once, before the host boots. It
// keeps its contents across restarts, as ours does.
func RootDisk(mk func(env sim.Env) device.Disk) HostOption {
	return hostOpt(func(m *Host) { m.disk = mk })
}

// Mount gives the host a second disk (or a third, ...) at dir of its
// tree, like a server with its WAL on a disk of its own: every name at
// or under dir is on that disk. By default it is DefaultDisk: the host's
// disk options (the seed's faults, a slow disk's latency) but random
// streams of its own, so it crashes, fills and stalls on its own
// ([mounts]); Disk gives one of the test's own. A rename or link between
// the disks fails with EXDEV. dir is relative to the host's tree: Mount
// panics on an absolute dir, "", "." or one outside the tree ("..").
func Mount(dir string, opts ...MountOption) HostOption {
	clean := path.Clean(dir)
	if dir == "" || path.IsAbs(dir) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		panic("dsttest: Mount(" + strconv.Quote(dir) + "): a mount is a directory inside the host's tree (\"wal\", \"data/wal\")")
	}
	var ms mountSpec
	for _, o := range opts {
		o(&ms)
	}
	return hostOpt(func(m *Host) {
		if ms.name != "" { // a named device mounted there
			mk := ms.disk
			if mk == nil {
				mk = DefaultDisk
			}
			m.devices = append(m.devices, simworld.DeviceSpec{Name: ms.name, Make: func(env *devenv.Env) any { return mk(env) }, Mount: clean})
			return
		}
		m.mounts = append(m.mounts, clean)
		if ms.disk != nil {
			if m.mountDisks == nil {
				m.mountDisks = map[string]func(env sim.Env) device.Disk{}
			}
			m.mountDisks[clean] = ms.disk
		}
	})
}

// A MountOption configures a Mount.
type MountOption func(*mountSpec)

type mountSpec struct {
	disk func(env sim.Env) device.Disk
	name string
}

// Disk makes the mounted disk: one of the test's own, made once before
// the host boots (DefaultDisk(env) is ours, for a wrapper to wrap). The
// host's root disk must be a device.Mounter (DefaultDisk is).
func Disk(mk func(env sim.Env) device.Disk) MountOption {
	return func(ms *mountSpec) { ms.disk = mk }
}

// Named makes the mounted disk a named device too: the host's processes
// reach it with dst.Device (as Device's), and fault.Devices targets it
// by name.
func Named(name string) MountOption {
	return func(ms *mountSpec) { ms.name = name }
}

// DefaultDisk is the disk dsttest gives a host: a simdisk with this
// run's faults (the disk faults it asks about, package faults', a slow disk's
// latency, none of the crash faults under NeverCrash). env must be the
// one dsttest gave RootDisk's or Disk's function, for a wrapper
// that adds to ours.
func DefaultDisk(env sim.Env) device.Disk {
	e, ok := env.(*devenv.Env)
	if !ok {
		panic("dsttest: DefaultDisk needs the sim.Env dsttest gave")
	}
	return simdisk.New(e, e.Defaults.(simdisk.Options))
}

// DefaultNetwork is the network dsttest gives a run: a simnet with this
// run's faults (the link faults it asks about). env must be the one
// dsttest gave Options.Network, for a wrapper that adds to ours.
func DefaultNetwork(env sim.Env) device.Network {
	e, ok := env.(*devenv.Env)
	if !ok {
		panic("dsttest: DefaultNetwork needs the sim.Env dsttest gave")
	}
	return simnet.New(e, e.Defaults.(simnet.Options))
}

// Service adds a service host: a host whose process is a fake of a
// service the system calls (Azure Table, S3, a payments API), named as
// the service its dst.Call points name ("azuretable" for
// "azuretable.put"). Each dst.Call to it then crosses the network to it
// and back ([call-crosses-to-services]): service.outage powers it off
// (calls are refused), a cut link holds a request or its reply, and a
// slow link slows them. Host and process faults (host.power-loss,
// process.kill, host.pause, ...) leave it alone; link faults don't.
// Its fake keeps what must survive an outage outside start, or on its
// disk.
func (h *Harness) Service(name string, start func(w *dst.World), opts ...HostOption) *Host {
	m := h.Host(name, start, opts...)
	m.service = true
	return m
}

// Host adds a host whose main process runs start (again after each
// restart), and boots it. Its network address is its name ("db1:8080");
// the main process is named as the host.
func (h *Harness) Host(name string, start func(w *dst.World), opts ...HostOption) *Host {
	nilFunc(start == nil, "Harness.Host("+strconv.Quote(name)+")")
	m := &Host{h: h}
	for _, o := range opts {
		o.applyHost(m)
	}
	disk := h.settings.disk()
	if m.neverCrash {
		if h.spared == nil {
			h.spared = map[string]bool{}
		}
		h.spared[name] = true // its disks inject no errors, no power loss
	}
	mo := simworld.MachineOptions{Disk: disk, Clock: h.drawClock(name), Devices: m.devices, StartDir: m.dir}
	if len(m.mounts) > 0 {
		mo.Mounts = map[string]simdisk.Options{}
		for _, dir := range m.mounts {
			mo.Mounts[dir] = disk
		}
	}
	if m.disk != nil || m.mountDisks != nil {
		mo.NewDisk = func(env *devenv.Env, mount string) device.Disk {
			newDisk := m.disk
			if mount != "" {
				newDisk = m.mountDisks[mount]
			}
			if newDisk == nil {
				return DefaultDisk(env)
			}
			return newDisk(env)
		}
	}
	sm := h.sim.AddMachine(name, mo)
	sm.Start = start
	m.m = sm
	m.procs = []*Process{{h: h, host: m, p: sm.Procs[0]}}
	h.supervise(m.procs[0])
	h.hosts = append(h.hosts, m)
	sm.Boot()
	return m
}

// restartAfterPowerLoss restarts m, which lost power from inside one of
// its own device's calls (sim.Env.CrashSelf: a disk's
// disk.power-loss-in-io, or a test's own device's), after a downtime
// exponential around the run's SelfCrashRestart mean
// ([io-power-loss-restarts]): a supervisor brings it back, as after any
// crash. Only in the fault phase (the runner restarts every host when
// it ends), and only if m is still down from this loss when the time
// comes. The downtimes come from a stream of their own.
func (h *Harness) restartAfterPowerLoss(m *Host) {
	if h.Phase() != Faulty {
		return
	}
	if h.ioLossRand == nil {
		h.ioLossRand = h.sim.S.Rand("inject/ioloss")
	}
	down := time.Duration(h.ioLossRand.ExpFloat64() * float64(h.settings.SelfCrashRestart))
	inc := m.m.M.Incarnation
	h.Logf("inject: %s lost power inside an I/O call; restart in %v", m.Name(), down)
	// On the test's host, as the injector's own work: not a workload
	// goroutine (the recovery phase doesn't wait for it).
	w := h.test.World
	h.sim.S.Spawn(h.test.M, "inject/ioloss", func() {
		w.Sleep(down)
		if h.Phase() == Faulty && m.Dead() && m.m.M.Incarnation == inc {
			h.Logf("inject: restart %s", m.Name())
			m.PowerOn()
		}
	})
}

// mountNote names a mounted disk for the log ("" for a host's root
// disk), by its directory.
func mountNote(dir string) string {
	if dir != "" {
		return " (mounted at " + path.Clean(dir) + ")"
	}
	return ""
}

// hostOf is the test's host running on sm (nil for the test
// host).
// hostNamed is the host named name, or nil.
func (h *Harness) hostNamed(name string) *Host {
	for _, m := range h.hosts {
		if m.m.Name == name {
			return m
		}
	}
	return nil
}

func (h *Harness) hostOf(sm *sched.Machine) *Host {
	for _, m := range h.hosts {
		if m.m.M == sm {
			return m
		}
	}
	return nil
}

// drawClock picks a host's clock from its own random stream, so adding
// a host never changes another's clock.
func (h *Harness) drawClock(name string) sched.Clock {
	c := h.opts.Clock
	if c.Synchronized {
		return sched.Clock{Rate: 1}
	}
	r := h.sim.S.ConfigRand("clock/" + name) // configuration: kept at a fork
	draw := func(bound float64) float64 {
		if r.IntN(4) == 0 { // at the bound, where bugs hide
			if r.IntN(2) == 0 {
				return -bound
			}
			return bound
		}
		return (float64(2*r.Float64()) - 1) * bound
	}
	offset := time.Duration(draw(float64(c.MaxOffset)))
	return sched.Clock{Offset: offset, Rate: 1 + draw(c.MaxDrift)}
}

// Clock reports the host's clock: local time = offset + rate x true
// time.
func (m *Host) Clock() (offset time.Duration, rate float64) {
	c := m.m.M.Clock()
	return c.Offset, c.Rate
}

// Name is the host's name (its network address too).
func (m *Host) Name() string { return m.m.Name }

// World is the host's World.
func (m *Host) World() *dst.World { return m.m.World }

// Dead reports whether the host is powered off (or lost).
func (m *Host) Dead() bool { return m.h.sim.S.Reads() && m.m.Dead() } // [foreign-reads-fail]

// PowerOff cuts the host's power now: every process dies, and its disks
// lose what they hadn't made durable. PowerOn boots it again.
//
// While the host is down its World (m.World()) still gives its FS: a
// Final check powers a host off and reads what its disk kept through
// m.World().FS(), or writes there (a corrupted file) before PowerOn. Its
// clock and randomness may be read too. Anything that would run or wait
// on the dead host fails the run as misuse naming it: a goroutine (Go,
// GoNamed), Sleep, a timer or ticker, and the network (Net). Give a
// library that needs a whole World the host's World after PowerOn, from
// its boot.
//
// Verified:
//   - [down-world-fs] On a powered-off (or killed) host's World, FS
//     reads see what the crash kept, FS writes land on the disk the next
//     boot reads, and Now and Rand answer; the run passes.
//   - [down-world-misuse] On it, Go, GoNamed, Sleep, NewTimer, After,
//     AfterFunc, NewTicker, Tick and Net each fail the run with a
//     *MisuseError naming the host, where before a goroutine silently
//     never ran, a timer deadlocked the run, and Listen succeeded.
func (m *Host) PowerOff() {
	if !m.m.Dead() && !m.h.injecting && !slices.Contains(m.h.downed, m.Name()) {
		m.h.downed = append(m.h.downed, m.Name())
	}
	if !m.m.Dead() {
		m.h.Mark("host powered off")
		m.m.Crash()
	}
}

// Kill kills the host's process now: like PowerOff, but its host stays
// up, so its disk keeps everything written (synced or not).
func (m *Host) Kill() {
	if !m.m.Dead() {
		m.h.Mark("process killed")
		m.m.Kill()
	}
}

// Goroutines returns the names of the host's live goroutines in its
// current incarnation, sorted: those started (with World.Go or GoNamed,
// or its boot) that haven't returned, parked ones included. A crashed
// incarnation's goroutines aren't listed, nor another host's. A test
// takes it before and after some work to find goroutines the work
// leaked, such as ones a Close should have stopped.
func (m *Host) Goroutines() []string { return m.m.M.Live() }

// Waiting is Goroutines with what each parked one waits for ("name: chan
// recv", "name: sleep until 12.5s"; one that can run is its name alone):
// for a liveness check's report, where the question is what a stuck
// host is blocked on.
func (m *Host) Waiting() []string { return m.m.M.Waiting() }

// Killed reports whether the host's last crash was a kill (its disk
// kept everything written) rather than a power loss. A host's start
// function reads it at boot to judge what must have survived.
func (m *Host) Killed() bool { return m.m.M.Killed() }

// Pause stops the host whole without crashing it, as a stopped virtual
// machine is: its goroutines don't run and its timers fire late, while
// its clock carries on. Its kernel is stopped with it, so its components
// hear of it (sim.Pauser) and the network gets no answer from it: dials
// to it wait, what is sent to it arrives when it resumes, and a peer's
// keep-alive gives up on a freeze that outlasts it.
//
// A freeze holds the host's processes as it found them: one a fault had
// already paused (process.pause) stays paused when the host resumes, and
// one restarted while the host is frozen starts frozen ([host-pause-holds]).
func (m *Host) Pause() {
	if !m.m.Dead() && !m.frozen {
		m.h.Mark("host paused")
		m.freeze()
	}
}

func (m *Host) freeze() {
	m.frozen, m.held = true, nil
	m.m.Freeze()
	for _, p := range m.procs {
		if !p.Dead() && !p.Paused() {
			m.h.sim.S.Pause(p.p.M)
			m.held = append(m.held, p)
		}
	}
}

// Resume lets a paused host run again: the processes its freeze
// paused, not one a fault paused on its own.
func (m *Host) Resume() {
	if !m.frozen {
		return
	}
	m.frozen = false
	m.m.Unfreeze()
	for _, p := range m.held {
		if !p.Dead() {
			m.h.sim.S.Resume(p.p.M)
		}
	}
	m.held = nil
}

// Paused reports whether the host is paused: frozen, or its main
// process paused.
func (m *Host) Paused() bool {
	return m.h.sim.S.Reads() && !m.m.Dead() && (m.frozen || m.procs[0].Paused())
}

// PowerOn boots a powered-off host (not a lost one).
func (m *Host) PowerOn() {
	if m.m.Dead() && !m.lost {
		boot := m.m.Down() // powered off: this is a boot, not a process restart
		if boot {
			m.frozen, m.held = false, nil // a power loss ended the freeze
		}
		m.m.Restart()
		if !boot && m.frozen {
			// The main process, killed, starts again on a host still
			// frozen: held by the freeze like any other
			// ([host-pause-holds]).
			m.h.sim.S.Pause(m.procs[0].p.M)
			m.held = append(m.held, m.procs[0])
		}
		// fault.AtBoot means a host boot, a power-on: not a killed process
		// started again on a host that stayed up ([at-boot-is-power-on]).
		if boot && m.h.inject != nil {
			m.h.inject.Boot(hostT{m})
		}
	}
}

// Lose loses the host for good: it crashes (if it hasn't) and never
// restarts, with its disk; a restart already scheduled does nothing. A
// system replaces a lost host with a new one (another Host, empty).
func (m *Host) Lose() {
	if m.lost {
		return
	}
	m.PowerOff()
	m.lost = true
	m.h.Mark("host lost")
}

// Lost reports whether the host was lost for good.
func (m *Host) Lost() bool { return m.lost }

// OpenFiles lists the files and directories the host's process has
// open, on all its disks, by the names it opened them with (once per
// handle, sorted). A crash or kill closes them all. For checks that a
// system closes what it opens.
func (m *Host) OpenFiles() []string {
	var names []string
	for _, d := range m.m.Disks {
		if ol, ok := dst.As[device.OpenFileLister](d); ok {
			if sched.RaceSim() {
				devmark.Call(m.h.sim.S, func() { names = append(names, ol.OpenFiles()...) }) // race POC AW: as device code
			} else {
				names = append(names, ol.OpenFiles()...)
			}
		}
	}
	slices.Sort(names)
	return names
}

// Faulted reports whether the fault name has hit the host (the host,
// a process of it or one of its disks) so far in this run.
func (m *Host) Faulted(name string) bool { return m.h.hit[name][m.Name()] }
