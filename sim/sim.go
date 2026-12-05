// Package sim is what the simulation and a component (a disk, a network
// fabric, an HSM, a service's fake) tell each other: two small
// interfaces, one each way. The built-in disk and network (device/simdisk,
// device/simnet) use nothing else, so a test's own component gets
// everything they get.
//
// # Up: Env
//
// A component waits, sleeps and schedules as the code under test does,
// with its World: dst.Cond (WaitAs, so a parked goroutine says why;
// WaitAsFor, for a deadline), channels, w.Sleep, w.AfterFunc, and After
// for frequent events that only change state and wake waiters. It draws from Rand and ConfigRand, asks
// about the faults it honours with Happens and Has, and reports with Mark
// and Logf. Only one goroutine of a simulation runs at a time, and
// between two World operations nothing else runs, so a component may
// keep its state without locks (a dst.Cond takes a Locker: NoLock).
//
// # Down: optional interfaces
//
// The simulation calls Crasher, ProcessWatcher, Restarter, Pauser and
// Describer on a component that has them.
//
// # The lifecycle
//
// One vocabulary for every component of a host: its disks, its devices,
// and its attachment to the network (device.HostNet).
//
//	event         caused by               interface        a disk     a host's network   what it means in a kernel
//	                                                       (Disk)     (HostNet)
//	power loss    host.power-loss,        Crasher          required   required           the machine is off: memory, page
//	              host.crash, CrashSelf,  Crash()                                        cache and sockets are gone, and
//	              Host.PowerOff                                                          nothing says so to anyone
//	power on      the end of a power      Restarter        optional   optional           a new boot: nothing of the old
//	              loss, Host.PowerOn      Restart()                                      one answers to its name
//	process       process.kill,           ProcessWatcher   required   required           the kernel lives and cleans up:
//	death         host.crash, the end of  ProcessGone(p)                                 files and locks released, sockets
//	              a termination,                                                         closed (what was written is sent,
//	              Host.Kill                                                              then a FIN)
//	freeze        host.pause,             Pauser           optional   optional           a stopped virtual machine: the
//	              Host.Pause              Pause()                                        kernel runs no more than the
//	                                                                                     processes; it answers nothing
//	thaw          the end of a freeze,    Pauser           optional   optional           it runs again, as it was; what
//	              Host.Resume             Resume()                                       waited for it arrives
//	a process     process.pause           none                                           SIGSTOP: the kernel still runs
//	paused                                                                               (ACKs, keep-alive answers)
//
// In order, for one host:
//
//	event         what happens, in order
//	power loss    every process and the components' goroutines stop (none
//	              runs again); Crash on each component. No ProcessGone:
//	              Crash covers it. No Resume, if the host was frozen.
//	(downtime)
//	power on      Restart on each component; then the processes boot
//	kill          the process stops; ProcessGone(p) on each component; no
//	              Crash
//	freeze        every process stops running (none is stopped for good);
//	              Pause on each component
//	thaw          Resume on each component; then the processes run on
//
// A host's components are called in name order ("hsm-a" before "root"
// before "wal"), each through As (so a wrapper that implements an
// interface gets the call, and passes it inward itself), and its
// attachment to the network (what the fabric's Attach returned for it)
// last, after the disks and devices: its sockets go when everything that
// used them has.
//
// Each callback is called once per event, never twice for one; it runs
// within the simulation's step, so it must not block (no waiting on the
// World: it changes the component's state and may wake its waiters).
//
// Verified:
//   - [lifecycle-order] A power loss stops every process of the host
//     before any component hears Crash; components hear Crash, Restart
//     and ProcessGone in name order, each once per event; a power loss
//     sends no ProcessGone, a kill no Crash; the processes boot after
//     every Restart. The host's network attachment hears each of the
//     three after every other component of the host, and no other
//     host's.
//   - [freeze-is-heard] A whole-host freeze sends Pause to each component
//     that is a Pauser, once, in the same order, after the processes have
//     stopped running; its end sends Resume, in that order, before they
//     run on. A paused process sends neither. A power loss during a
//     freeze sends Crash and no Resume; the next boot's Restart follows.
//     sim.Host's Paused is true exactly between a Pause and the Resume
//     or power loss that ends it.
//
// Depends on: dst, fault
package sim

import (
	"math/rand/v2"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Env is what the simulation gives one component. The simulation
// implements it; it may gain methods, so code outside go-dst-kit must not.
type Env interface {
	// World is the component's: a disk's or a host device's runs on its
	// host's clock, and its goroutines and timers end when the host loses
	// power (not when a process is killed); the fabric's runs on true
	// time and never ends.
	World() *dst.World
	// Name is the component's: "db1/root", "db1/hsm-a", "fabric". Its
	// streams, markers and faults are namespaced by it.
	Name() string
	// Caller is the process making the current call ("db1/sidecar"). For
	// a component of a host, a goroutine of none of its processes (the
	// component's own, a test's check) counts as its main process, named
	// as the host ("db1"); for the fabric, such a goroutine is "".
	Caller() string
	// Elapsed is true time since the run's start, for a component's reports
	// (TimelineReporter's Periods) only: it waits with World.
	Elapsed() time.Duration
	// After runs fn d from now by the component's World's clock, within
	// the simulation's step, in no goroutine: fn must not block, only
	// change the component's state and wake its waiters (Cond.Broadcast).
	// It is cheaper than w.AfterFunc (no goroutine, no step), for a
	// component's frequent events (a fabric's deliveries). stop cancels
	// it, reporting whether it was pending. A host component's After
	// doesn't fire once the host has lost power.
	After(d time.Duration, fn func()) (stop func() bool)
	// Rand is a run stream: a fork reseeds it. ConfigRand is a
	// configuration stream (per seed and label, kept at a fork): draw a
	// property of the world from it (is this link slow?) on first use.
	// Labels are namespaced by Name; a stream drawn from never changes
	// another's draws.
	Rand(label string) *rand.Rand
	ConfigRand(label string) *rand.Rand
	// Happens reports whether the per-call fault f happens in this call:
	// false when it is off this run or the fault phase isn't on, else
	// true at its rate. Has reports whether the property f holds for key
	// (a link "a>b", a disk ""), and its Injection for its strength. On
	// reports whether f is on this run, so a component skips the work of a
	// fault that can't happen.
	Happens(f *fault.CallFault) bool
	Has(f *fault.PropertyFault, key string) (*fault.Injection, bool)
	On(f fault.Fault) bool
	// CrashSelf cuts the host's power inside the component's own call
	// (power failing mid-write): the calling goroutine never returns,
	// and every component of the host gets Crash. A limit can refuse it
	// (fault.MaxDown): then it returns, and the call goes on as if the
	// power had held.
	CrashSelf()
	// Mark counts a behaviour for coverage (a test requires it with
	// Harness.Sometimes, and guided exploration forks from it); Logf
	// writes to the event log.
	Mark(marker string)
	Logf(format string, args ...any)
	// Misuse fails the run (a hard failure, with the caller's stack)
	// when the caller did what the real system can't, such as use a
	// handle, socket or session of a process that is dead
	// ([after-kill-fails]): the goroutine never returns. Once the run is
	// over (a killed goroutine's deferred functions at the end) it
	// returns, and the component answers as the real one would.
	Misuse(msg string)
	// Verbose reports whether the event log is read (-dst.v), for lines
	// costly to build.
	Verbose() bool
}

// What the simulation tells a component that has these.
type (
	// Crasher: the host lost power, before anything of its next boot
	// runs. Decide what survives: a disk keeps only what it made durable;
	// a fabric silences the host's sockets.
	Crasher interface{ Crash() }
	// ProcessWatcher: a process of the host died (a kill, or the end of a
	// termination) and its host didn't, as the kernel sees it: drop its
	// open files, locks, sockets and sessions (a fabric sends what it
	// wrote, then a FIN). p is its full name ("db1/sidecar").
	ProcessWatcher interface{ ProcessGone(p string) }
	// Restarter: the host is back on (after Crash).
	Restarter interface{ Restart() }
	// Pauser: the whole host froze (host.pause: a stopped virtual
	// machine, its kernel with it), and later runs again. Between the two
	// the host answers nothing and none of its timers fires. A power loss
	// while frozen sends Crash and no Resume. A paused process
	// (process.pause) is no event for a component: its kernel runs.
	Pauser interface {
		Pause()
		Resume()
	}
	// Describer describes this seed's draws for the failure report
	// ("disk{ordered true, torn 0.10}").
	Describer interface{ Describe() string }
)

// Span is a stretch of the run in true time since its start: a device's
// Period, a fault's span on the runner's timeline. To is unset (0) while
// Open.
type Span struct {
	From, To time.Duration
	Open     bool
}

// Host is one host as a fabric sees it (device.Network's Attach). The
// runner implements it; it may gain methods, so code outside go-dst-kit
// must not.
type Host interface {
	Name() string
	// World runs on the host's clock: a deadline its processes set
	// (net.Conn.SetDeadline) is in that clock, so wait for one with it
	// (w.Until(deadline), w.AfterFunc). Its timers end when the host
	// loses power.
	World() *dst.World
	// Up reports whether the host has power; Boots counts its power-ons
	// (a connection from an earlier boot is stale).
	Up() bool
	Boots() int
	// Paused reports whether the whole host is frozen (host.pause, a
	// stopped virtual machine): its kernel runs no more than its
	// processes, so it answers nothing (no ACK, no reset, no keep-alive
	// reply) until it resumes, and what reaches it waits. A host with
	// only a process paused (process.pause, a SIGSTOP) is not: its
	// kernel answers. A fabric reads this when something arrives, as it
	// reads Up; a component that must act at the moment of the pause or
	// the resume is a Pauser.
	Paused() bool
}

// NoLock is a sync.Locker that does nothing, for a dst.Cond guarding a
// component's state, which needs no lock (see Env).
type NoLock struct{}

func (NoLock) Lock()   {}
func (NoLock) Unlock() {}
