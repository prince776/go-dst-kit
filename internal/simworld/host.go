package simworld

import (
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
	"github.com/prince776/go-dst-kit/sim"
)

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
	// Frozen: the whole host is paused (the harness's freeze: host.pause,
	// Host.Pause), kernel included; sim.Host's Paused.
	Frozen bool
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

// MachineOptions configure a machine.
type MachineOptions struct {
	Disk simdisk.Options
	// Mounts are further disks, each at a directory of the machine's tree
	// (simdisk's mux): every name at or under it is on that disk.
	Mounts map[string]simdisk.Options
	// StartDir is the main process's working directory at every boot
	// ("" for the tree's root), as a parent launching a child chooses it.
	StartDir string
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
	if s.resources != nil {
		// What a device registers with dst.Opened where no program task
		// runs (a timer callback) belongs to the device's own machine; a
		// power loss of its host drops it, as it drops the processes'.
		dev.OnCrash(func() { s.resources.Discard(dev, dev.Incarnation) })
	}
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
		if sched.RaceSim() {
			// Race detection: a disk's construction is device code (a
			// host added during the run makes its disks on the adding
			// task).
			if opts.NewDisk != nil {
				return devmark.Ret2(s.S, opts.NewDisk, env, dir)
			}
			return devmark.Ret2(s.S, simdisk.New, sim.Env(env), o)
		}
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
		if d.Name == RootName || d.Name == NetName {
			panic("simworld: host " + name + ": device name " + strconv.Quote(d.Name) + " is taken: every host's root disk is its device \"" + RootName + "\" and the network its device \"" + NetName + "\" (dst.Device finds them under those names); give this device another name")
		}
		if _, dup := m.devices[d.Name]; dup || d.Name == "" || strings.Contains(d.Name, "/") {
			panic("simworld: host " + name + ": device name " + strconv.Quote(d.Name) + " is empty, has a slash, or is taken")
		}
		env := devenv.NewEnv(s.S, dev, m.DevWorld, name+"/"+d.Name, name, "machine/"+name+"/device/"+d.Name, "config/machine/"+name+"/device/"+d.Name+"/", s.hooks)
		o := opts.Disk // a disk device may be our default disk (dsttest.DefaultDisk)
		if d.Mount != "" {
			o.Dir = path.Clean(d.Mount)
		}
		env.Defaults = o
		var v any
		if sched.RaceSim() && d.Mount != "" {
			v = devmark.Ret1(s.S, d.Make, env) // race detection: a mounted disk's construction is device code (a named device's is the program's)
		} else {
			v = d.Make(env)
		}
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
		m.fs = newMux(s.S, m.Disks[0], dirs, m.Disks[1:])
	}
	// Every World of the host finds its root disk and the network by
	// name, as it finds the devices the test named ([devices-by-name]).
	m.devices[RootName], m.devices[NetName] = m.Disks[0], s.Net
	m.parts = []Comp{{Name: RootName, Value: m.Disks[0]}}
	for i, dir := range m.Dirs[1:] {
		m.parts = append(m.parts, Comp{Name: partName[dir], Value: m.Disks[1+i]})
	}
	m.parts = append(m.parts, m.Comps...)
	slices.SortStableFunc(m.parts, func(a, b Comp) int { return strings.Compare(a.Name, b.Name) })
	// The host's attachment to the network is its last component: it
	// hears each event after the others ([lifecycle-order]).
	var att device.HostNet
	if sched.RaceSim() {
		att = devmark.Ret1(s.S, s.Net.Attach, sim.Host(hostView{m})) // race detection: device code
	} else {
		att = s.Net.Attach(hostView{m})
	}
	m.Net = att
	m.parts = append(m.parts, Comp{Name: "net", Value: att})
	p := m.newProcess(sm, name, opts.StartDir)
	m.World = p.World
	s.machines[name] = m
	s.order = append(s.order, m)
	return m
}

// RootName and NetName are the names every host's root disk and the
// run's network have among the host's devices (dst.Device). A second
// network, if a run ever had one, would be a device the test names, as a
// second disk is (dsttest.Named); "net" stays the one every host has.
const (
	RootName = "root"
	NetName  = "net"
)

// hostView is a host as the network sees it (sim.Host).
type hostView struct{ m *Machine }

func (h hostView) Name() string      { return h.m.Name }
func (h hostView) World() *dst.World { return h.m.DevWorld }
func (h hostView) Up() bool          { return !h.m.down }
func (h hostView) Boots() int        { return h.m.boots }
func (h hostView) Paused() bool      { return h.m.Frozen && !h.m.down }

// Boot runs the machine's Start function in a new goroutine.
func (m *Machine) Boot() {
	if m.Start == nil {
		panic("simworld: host " + m.Name + " has no Start function")
	}
	m.Procs[0].Start = m.Start
	m.Procs[0].Boot()
}

// Crash cuts the host's power, in sim's lifecycle order: every process
// and the devices' goroutines stop (none runs again), then each
// component hears Crash, in name order, the network attachment last; no
// ProcessGone. A goroutine of the host calling it (a component's
// CrashSelf) never returns: it stops last, being the one running.
func (m *Machine) Crash() {
	if m.down {
		return
	}
	m.down = true
	m.Frozen = false // a power loss ends a freeze: Crash, and no Resume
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
			if sched.RaceSim() && m.isDevice(c) {
				devmark.Call(s, cr.Crash) // race detection: device code
			} else {
				cr.Crash()
			}
		}
	}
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
				if sched.RaceSim() && m.isDevice(c) {
					devmark.Call(s, r.Restart) // race detection: device code
				} else {
					r.Restart()
				}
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

// Freeze marks the whole host paused (the caller has paused its
// processes) and tells each component that is a sim.Pauser, in the
// lifecycle's order. Unfreeze is the end of it: each Pauser hears Resume
// (the caller then resumes the processes). A power loss in between ends
// the freeze with Crash alone.
func (m *Machine) Freeze() {
	if m.Frozen || m.down {
		return
	}
	m.Frozen = true
	for _, c := range m.parts {
		if p, ok := dst.As[sim.Pauser](c.Value); ok {
			if sched.RaceSim() && m.isDevice(c) {
				devmark.Call(m.sim.S, p.Pause) // race detection: device code
			} else {
				p.Pause()
			}
		}
	}
}

func (m *Machine) Unfreeze() {
	if !m.Frozen {
		return
	}
	m.Frozen = false
	for _, c := range m.parts {
		if p, ok := dst.As[sim.Pauser](c.Value); ok {
			if sched.RaceSim() && m.isDevice(c) {
				devmark.Call(m.sim.S, p.Resume) // race detection: device code
			} else {
				p.Resume()
			}
		}
	}
}

// Paused reports whether the main process is paused.
func (m *Machine) Paused() bool { return m.M.Paused() }

// Dead reports whether the main process is down (a kill or a power loss).
func (m *Machine) Dead() bool { return m.M.Dead() }

// Down reports whether the host has no power.
func (m *Machine) Down() bool { return m.down }

// SimDisk is the machine's i'th disk as a simdisk (nil if it is another
// device).
func (m *Machine) SimDisk(i int) *simdisk.Disk {
	d, _ := m.Disks[i].(*simdisk.Disk)
	return d
}

// isDevice reports whether the host's component c is a device: its
// disks and its network attachment, not a device the test named
// (dst.Device: the program's code, by rule). Race detection runs a
// device's lifecycle hooks (Crash, Restart, Pause, Resume, ProcessGone)
// as device code, a named device's as the program's (DESIGN-RACE §4.6,
// §9.5). The caller asks it only with race detection on, and calls the
// hook itself otherwise: main's path, with no frame of a helper below
// the hook.
func (m *Machine) isDevice(c Comp) bool {
	for _, n := range m.Comps {
		if n.Name == c.Name {
			return false
		}
	}
	return true
}
