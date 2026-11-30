// Package device is the face a simulated filesystem or network shows the
// simulation, and the face the simulation shows it. The filesystem and
// network dsttest gives every machine are devices built on this package
// alone (device/simdisk, device/simnet); a test can replace either with
// its own, or wrap ours, and its device gets everything ours get:
// seeded randomness that replays, the swarm's per-seed draws, crashes and
// kills, the nemesis's faults, the phases, markers and the failure report.
//
// What stays closed: the scheduler, time, goroutines, channels, locks and
// randomness themselves. A device never starts a goroutine or blocks
// outside Env: it waits with a Waiter or Sleep, schedules with At, and
// draws from Rand and ConfigRand, so every run of a seed takes the same
// steps.
//
// # Who implements what
//
// Env, NetEnv, Machine, Clock, Randomness, Reporting, Waiter and Timer
// are implemented by the simulation only: they may gain methods in later
// versions, and code outside go-dst-kit must not implement them. Disk and
// Network are implemented by devices: they are fixed, and what a device
// may add later comes as optional interfaces (Filler, Staller, ...),
// which the runner checks for.
//
// # Where Env may be called
//
// From the simulation's goroutines (a device's methods run on the
// machine's goroutine that called them) and from At callbacks, which run
// on the scheduler and must never block (no Park, Sleep or Yield). Only
// one goroutine runs at a time, so a device needs no locks, and must
// never use a blocking primitive of its own (sync.Mutex, sync.Cond, a
// channel): a goroutine blocked outside the simulation hangs the run.
//
// # Plugging devices in (dsttest)
//
//	h.Machine(name, start, dsttest.WithDisk(func(env device.Env) device.Disk {
//		return myfs.New(env, ...)          // the machine's root disk
//	}), dsttest.WithMount("/data", func(env device.Env) device.Disk { ... }))
//
//	dsttest.Options{Network: func(env device.NetEnv) device.Network { ... }}
//
// With neither, a machine gets dsttest.DefaultDisk(env) and the run
// dsttest.DefaultNetwork(env): simdisk and simnet with this seed's swarm
// draws, exactly as today. A wrapper takes ours and adds to it:
//
//	dsttest.WithDisk(func(env device.Env) device.Disk {
//		return &encrypting{Disk: dsttest.DefaultDisk(env)}
//	})
//
// The swarm's draws stay where they are: dsttest draws a seed's disk and
// network options from the swarm stream, and each machine's slowness from
// ConfigRand("gray/NAME"), in today's order, and hands them to simdisk.New
// and simnet.New (the Default functions); a device of a test's own draws
// its configuration from Env.ConfigRand.
//
// devicetest holds a device to the os and net packages' semantics;
// examples/blobfs is a device of a test's own, end to end.
//
// Verified:
//   - [public-face] Package device, simdisk and simnet import nothing of
//     go-dst-kit but dst, device, fault and faults (the faults they ask
//     about): a test's own device can do whatever ours do.
//   - [streams-namespaced] Two devices drawing from the same label (two
//     machines' disks, a root disk and a mount, a disk and the network)
//     get streams of their own, none the runner's; the built-ins' streams
//     are exactly the labels they drew from before this package.
package device

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// CrashKind is how a machine went down.
type CrashKind int

const (
	// PowerLoss: the host lost power (a crash, a power loss inside an I/O
	// call, a machine lost for good). A disk keeps only what it made
	// durable; a network closes the host's sockets without a FIN.
	PowerLoss CrashKind = iota
	// Kill: the process died and its host didn't (kill -9, a panic, the
	// OOM killer). A disk keeps its page cache, unsynced writes included; a
	// network sends what the process wrote, then a FIN.
	Kill
)

// Span is an interval of true time since the run's start, To unset while
// Open: a Period's.
type Span struct {
	From, To time.Duration
	Open     bool
}

// Machine is what a device may know of one machine: its name, whether
// it is up, and its clock. Queries, not events: a device checks them at
// each operation, as simnet checks a peer's Dead, Killed and Incarnation
// before delivering, so it needs no notice of a restart.
type Machine interface {
	Name() string
	// Dead reports whether the machine is down; Killed whether its last
	// crash was a Kill (meaningful while Dead, and in Disk.Crash).
	Dead() bool
	Killed() bool
	// Incarnation counts the machine's boots: a handle or connection made
	// in an earlier incarnation is stale.
	Incarnation() int
	// LocalNow is the machine's clock (offset and drift applied), as time
	// since the run's start; TrueAt is the true time at which that clock
	// reads local. Deadlines set by code on the machine are in its clock.
	LocalNow() time.Duration
	TrueAt(local time.Duration) time.Duration
	// StepsOf is the sum of the clock steps behind a wall time of the
	// machine's clock, by its Location: what to take off a deadline the
	// machine's code set (from its World's Now) for its local clock. For a
	// Location of none of its eras (a parsed time), the current era's.
	StepsOf(loc *time.Location) time.Duration
}

// Waiter is a wait queue the scheduler knows: a goroutine parked on it
// shows in deadlock reports and in Machine.Waiting with why, exactly as
// the simulation's own waits do (simnet's accept, read, dial and UDP
// receive park this way). Park must be called from a goroutine of the
// simulation; it returns after a WakeOne or WakeAll picks it (or the
// goroutine's machine crashes, and it never returns).
//
// Check the condition and Park with no scheduling point in between (no
// Yield, Sleep, Park, or World call that waits): only then can no wake
// come between the check and the park and be lost.
//
//	for len(c.inbox) == 0 && !c.closed {
//		c.ready.Park("read from " + c.peer)
//	}
type Waiter interface {
	Park(why string)
	// WakeOne makes the longest-parked goroutine runnable, reporting
	// whether there was one; WakeAll all of them.
	WakeOne() bool
	WakeAll()
}

// Timer is a callback scheduled with At.
type Timer interface {
	// Stop cancels it, reporting whether it was still pending.
	Stop() bool
}

// Clock is the simulation's true time and its scheduling points, shared
// by disks and networks.
type Clock interface {
	// Now is true time since the run's start.
	Now() time.Duration
	// Sleep blocks the calling goroutine for d of true time (a disk's
	// fsync latency, a stall, an error that takes time).
	Sleep(d time.Duration)
	// Yield is a scheduling point: another goroutine may run first. Every
	// device operation should start with one, as ours do.
	Yield()
	// At runs fn at true time t (now, if t is past), on the scheduler, not
	// in any goroutine: fn must not block (it may wake waiters).
	At(t time.Duration, fn func()) Timer
	// NewWaiter returns an empty wait queue.
	NewWaiter() Waiter
	// AfterDone runs f synchronously when ctx ends (a dial's context
	// cancelled), within the step that ends it; stop unregisters it. For a
	// context the simulation didn't make, it watches ctx.Done().
	AfterDone(ctx context.Context, f func()) (stop func() bool)
}

// Randomness is the device's share of the seed, namespaced: labels name
// streams within the device, so two devices (two machines' disks, two
// mounts) drawing from the same label get streams of their own, and none
// can draw from another's or the runner's. A disk's streams are named
// "machine/NAME/disk" (a mount's "machine/NAME/disk@DIR"), then "/" and
// the label (Rand("") is that name itself); the network's Rand streams
// "network" and "network/LABEL", its ConfigRand streams "net/LABEL"; a
// disk's ConfigRand streams "config/machine/NAME/disk/LABEL". Two kinds
// of stream, told apart by when they are drawn:
//   - Rand(label) is a run stream: it follows the run, so a fork (guided
//     exploration) reseeds it from the fork on. For decisions made as the
//     run goes: whether this write fails, how long this datagram takes.
//   - ConfigRand(label) is a configuration stream: it depends on the seed
//     and label only, so a fork keeps it. For properties of the world a
//     run has from its start: whether a link is slow, a disk's size. Draw
//     them on first use, never in an order that depends on traffic.
//
// A stream drawn from never changes another's draws.
type Randomness interface {
	Rand(label string) *rand.Rand
	ConfigRand(label string) *rand.Rand
}

// Reporting is how a device tells the run what it did.
type Reporting interface {
	// Logf writes to the run's event log (shown when replaying a seed
	// with -dst.v). Verbose reports whether anyone reads it, for lines
	// costly to build.
	Logf(format string, args ...any)
	Verbose() bool
	// Mark counts a behaviour for coverage (dsttest's Sometimes): a test
	// can Expect it, and guided exploration forks from where a run first
	// reached it.
	Mark(marker string)
}

// Faults is how a device asks about the faults it honours (package
// faults' disk and link ones, or its own): it never does its own fault
// arithmetic, so the runner can turn each fault off per seed, keep it to
// the fault phase, number, count and drop its firings, and override it.
type Faults interface {
	// Happens reports whether the per-call fault f happens in this call:
	// false when the test didn't enable it, the swarm turned it off this
	// run, or the fault phase isn't on; else true at the run's rate (one
	// draw from a stream of this device's own).
	Happens(f *fault.CallFault) bool
	// Has reports whether the property f holds for key (a link "a>b", a
	// disk ""; for the whole run, recovery included), and if so its
	// Injection, for its strength (Size, Level, Rand), from a stream of
	// f's and key's own.
	Has(f *fault.PropertyFault, key string) (*fault.Injection, bool)
	// On reports whether f is on this run (enabled, and not turned off by
	// the swarm): a device skips the work of a fault that can't happen.
	On(f fault.Fault) bool
}

// Env is what the simulation gives one machine's disk.
type Env interface {
	Clock
	Randomness
	Reporting
	Faults
	// Self is the machine the disk belongs to.
	Self() Machine
	// PowerLoss crashes the machine from inside one of the disk's own
	// calls, on the calling goroutine, which never returns: power failing
	// inside an I/O call. The runner restarts the machine later, as after
	// any of its crashes. Every disk of the machine then gets
	// Crash(PowerLoss), this one included. A limit can refuse it
	// (fault.MaxDown: another host is down): then it returns, and the call
	// goes on as if the power had held.
	PowerLoss()
	// Mount is the directory of the machine's tree this disk holds ("" for
	// the root disk): the names its FS methods get are under it.
	Mount() string
}

// NetEnv is what the simulation gives the network, shared by every
// machine.
type NetEnv interface {
	Clock
	Randomness
	Reporting
	Faults
	// Epoch is what machines' clocks read at true time zero: a deadline
	// (a time.Time) on a machine is at local time deadline.Sub(Epoch).
	Epoch() time.Time
}

// Disk is one machine's disk (or one mount): the machine's World uses it
// as its dst.FS, and it must keep its contents across the machine's
// crashes, losing only what its own rules say a crash may lose.
type Disk interface {
	dst.FS
	// Crash is called when the machine goes down, before any goroutine of
	// its next incarnation runs: every open handle is stale from now on
	// (a later call on one fails), and with PowerLoss whatever wasn't
	// durable may be lost; with Kill nothing is.
	Crash(kind CrashKind)
	// StopFaults is called when the fault phase ends: no more injected
	// errors or power losses inside I/O; what is broken stays broken
	// (a full disk frees up, a stall ends at once).
	StopFaults()
}

// The nemesis drives these on disks that have them (Faults.Disk,
// Faults.Gray, Faults.Corrupt); a disk without one never gets that fault.
type (
	// Filler can fill up: from Fill on it holds no more than it does now,
	// until StopFaults.
	Filler interface{ Fill() }
	// Staller can stop answering: every call reaching it blocks for d
	// from now (or until a later stall's end); a power loss ends it. It
	// reports its stalls on its Timeline ("stalled"), for the timeline.
	Staller interface{ Stall(d time.Duration) }
	// Corrupter can corrupt data at rest, silently: ok is false if it
	// holds nothing it could corrupt.
	Corrupter interface {
		Corrupt() (c Corruption, ok bool)
	}
	// OpenFileLister lists the names of the handles open on the disk, once
	// per handle (Machine.OpenFiles).
	OpenFileLister interface{ OpenFiles() []string }
	// Mounter is a root disk that can hold other disks' mount points:
	// before the machine boots, the runner calls PrepareMount for each
	// mount's directory (and its parents), which must then exist as
	// directories, durably, with no fault drawn and no scheduling point
	// (simdisk creates them as already synced). A machine with mounts
	// needs a root disk that is a Mounter.
	Mounter interface{ PrepareMount(dir string) }
)

// Corruption is what Corrupt did: the file, the kind ("bit flip",
// "misdirected write", or a device's own), the bytes changed (for a
// misdirected write, From is where the bytes now at Off came from).
type Corruption struct {
	File      string
	Kind      string
	Off, From int64
	Size      int
}

// Network connects the machines: each machine's World uses Host(name) as
// its dst.Net.
type Network interface {
	// Attach connects a machine under its name and returns its dst.Net.
	// Called once per machine, before it boots.
	Attach(m Machine) dst.Net
	// Crash is called when a machine goes down, after its disks' Crash:
	// with Kill the process's sockets close as the kernel closes them
	// (what was written is sent, then a FIN); with PowerLoss they vanish.
	// Either way its listeners and sockets stop, and nothing of the old
	// incarnation is delivered to the new one.
	Crash(machine string, kind CrashKind)
	// Block stops traffic from one machine to another (one way), until
	// Heal; Heal removes every block (held traffic flows again).
	Block(from, to string)
	Heal()
	// StopFaults is called when the fault phase ends: no more injected
	// resets or losses. Properties of links (a slow one stays slow) stay.
	StopFaults()
}

// Unblocker is a network that can lift one block (Block's) alone: a cut
// link heals while others stay cut. Without it, the runner lifts one by
// Heal and blocking the rest again.
type Unblocker interface{ Unblock(from, to string) }

// TimelineReporter is a device (a disk, a network) that reports when it
// misbehaved, for the runner's timeline (dsttest's Harness.Timeline and
// Quiet): a stall, a full disk, a slow or lossy link. The runner records
// what it does itself (power losses, kills, pauses, the blocks it makes,
// and the time of every injection on a device); a device reports the
// rest, from its own state, so a check can allow for it. A property that
// only shapes what another fault leaves behind (a disk's directory order
// at a power loss) reports none.
type TimelineReporter interface{ Timeline() []Period }

// A Period is a stretch of time a device misbehaved: What it was
// ("stalled", "full", "slow", "lossy", "udp-blocked", or a device's own
// word), on what (Target: "" the device itself; for a network, the link
// "a>b", or "" every link), because of which fault if the device knows
// (Fault: a property it asked about; "" lets the runner name the
// injection that started it at that moment), and when (Open while it
// lasts).
type Period struct {
	What, Target, Fault string
	Span
}

// What the runner reports about a network, from the network itself when
// it has these (h.Link); see each for what the runner reports without.
type (
	// LinkReporter describes the link from one machine to another, for
	// checks with a bound on delay: its added latency (beyond the swarm's
	// MinLatency and MeanLatency), its chance of losing a segment, whether
	// it drops datagrams. Without it, h.Link reports a link that adds
	// nothing; a network that adds latency of its own must have it, or
	// bounded checks fail.
	LinkReporter interface {
		Link(from, to string) LinkInfo
	}
)

// LinkInfo is LinkReporter's description of a link.
type LinkInfo struct {
	Extra      time.Duration
	Loss       float64
	UDPBlocked bool
}

// Describer describes a device's per-seed draws, for the failure report's
// swarm line ("disk{ordered true, torn 0.10, ...}"): what a reader needs
// to know which faults this seed had.
type Describer interface{ Describe() string }
