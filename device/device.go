// Package device is the shape of the two components every host has: a
// filesystem (Disk) and the network fabric connecting hosts (Network),
// and the optional interfaces the runner looks for on them (Filler,
// Staller, Corrupter, TimelineReporter, ...). The simulation talks to a
// component through package sim (sim.Env up, sim.Crasher and
// sim.ProcessWatcher down); the built-ins, device/simdisk and
// device/simnet, use nothing else, so a test's own disk or network, or a
// wrapper of ours, gets everything ours get: seeded randomness that
// replays, the swarm's per-run draws, power losses and process deaths,
// the faults, the phases, markers and the failure report.
//
// # Who implements what
//
// Disk and Network are implemented by components: they are fixed, and
// what a component may add later comes as optional interfaces, which the
// runner checks for.
//
// # Plugging components in (dsttest)
//
//	h.Host(name, start, dsttest.RootDisk(func(env sim.Env) device.Disk {
//		return myfs.New(env, ...)          // the host's root disk
//	}), dsttest.Mount("data", dsttest.Disk(func(env sim.Env) device.Disk { ... })))
//
//	dsttest.Options{Network: func(env sim.Env) device.Network { ... }}
//
// With neither, a host gets dsttest.DefaultDisk(env) and the run
// dsttest.DefaultNetwork(env): simdisk and simnet with this run's draws.
// A wrapper takes ours and adds to it:
//
//	dsttest.RootDisk(func(env sim.Env) device.Disk {
//		return &encrypting{Disk: dsttest.DefaultDisk(env)}
//	})
//
// devicetest holds a component to the os and net packages' semantics;
// examples/systems/blobfs is a disk of a test's own, end to end, and
// examples/systems/hubnet a network.
//
// Verified:
//   - [public-face] Package device, simdisk and simnet import nothing of
//     go-dst-kit but dst, device, sim, fault and faults (the faults they
//     ask about): a test's own device can do whatever ours do, and the
//     simulation reaches ours only through what it reaches any device by
//     (its interfaces and the optional ones here, Releaser included).
//   - [streams-namespaced] Two devices drawing from the same label (two
//     hosts' disks, a root disk and a mount, a disk and the network)
//     get streams of their own, none the runner's; the built-ins' streams
//     are exactly the labels they drew from before this package.
package device

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/sim"
)

// Disk is one host's disk (or one mount): the processes' Worlds use it as
// their dst.FS. It keeps its contents across the host's power losses,
// losing only what its own rules say a power loss may lose (Crash), and
// a process's death releases what that process held (ProcessGone: its
// handles and locks).
type Disk interface {
	dst.FS
	sim.Crasher
	sim.ProcessWatcher
	// StopFaults is called when the fault phase ends: no more injected
	// errors or power losses inside I/O; what is broken stays broken
	// (a full disk frees up, a stall ends at once).
	StopFaults()
}

// Releaser is a device (a disk, a network, any device a host mounts)
// that lets go of what it holds once its run is over. The runner calls
// Release on each, once, when the run's Result is complete, after the
// simulation's own state is released. A run's goroutines that are still
// blocked then stay parked for good (Go can't stop them), and any of
// them may hold the device in its frame, keeping all it reaches alive
// until the process ends: Release empties the device in place, so such
// a frame keeps a shell ([released-runs-hollow]). None of the
// simulation's goroutines runs again, so Release needs no locking
// against them; the device must stay safe to hold afterwards (nothing
// calls it), and nil maps or slices are fine. A run the watchdog
// aborted is not released: its last goroutine may still be running.
type Releaser interface{ Release() }

// The injector drives these on disks that have them (Faults.Disk,
// Faults.Gray, Faults.Corrupt); a disk without one never gets that fault.
type (
	// Filler can fill up: from Fill on it holds no more than it does now,
	// until StopFaults. Fill reports whether it did anything: false if
	// the disk was full already (disk.full then skips: no injection).
	Filler interface{ Fill() bool }
	// FullReporter says whether a Filler is full now: disk.full skips a
	// disk that is (so a fill isn't counted twice). A Filler without it
	// is always a candidate.
	FullReporter interface{ Full() bool }
	// Staller can stop answering: every call reaching it blocks for d
	// from now (or until a later stall's end); a power loss ends it. It
	// reports its stalls on its Timeline ("stalled"), for the timeline.
	// Stall reports whether it did anything: false if the disk was
	// stalled already until at least then (disk.stall then skips).
	Staller interface{ Stall(d time.Duration) bool }
	// Slower can make its Syncs slower for a while: each Sync takes
	// factor times its usual (reads and writes are untouched) until
	// Fast or StopFaults. It reports an episode's slow spans on its
	// Timeline ("slow", the runner naming the injection that began
	// each). Slow reports whether it did anything: false if the disk
	// is already slow by a property (disk.slow) or by an episode still
	// running (episodes never compound; disk.slow-episode then
	// skips).
	Slower interface {
		Slow(factor float64) bool
		Fast()
	}
	// Corrupter can corrupt data at rest, silently: ok is false if it
	// holds nothing it could corrupt.
	Corrupter interface {
		Corrupt() (c Corruption, ok bool)
	}
	// OpenFileLister lists the names of the handles open on the disk, once
	// per handle (Host.OpenFiles).
	OpenFileLister interface{ OpenFiles() []string }
	// Mounter is a root disk that can hold other disks' mount points:
	// before the host boots, the runner calls PrepareMount for each
	// mount's directory (and its parents), which must then exist as
	// directories, durably, with no fault drawn and no scheduling point
	// (simdisk creates them as already synced). A host with mounts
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

// HostNet is one host's attachment to the network: the processes'
// Worlds use it as their dst.Net. It is to the network what a Disk is to
// storage, a component of its host with the same lifecycle: it hears the
// host's power losses (Crash) and its processes' deaths (ProcessGone),
// and, optionally, its power-ons (sim.Restarter) and its freezes
// (sim.Pauser), after the host's other components each time
// ([lifecycle-order]). A wrapper of one needs Unwrap() any, or the
// optional calls don't reach what it wraps.
type HostNet interface {
	dst.Net
	// Crash: the host lost power. Its sockets vanish, sending nothing,
	// and nothing of this boot reaches the next.
	sim.Crasher
	// ProcessGone: a process died and its host didn't. Its sockets close
	// as the kernel closes them: what it wrote is sent, then a FIN.
	sim.ProcessWatcher
}

// Network is the fabric connecting the hosts: each host's processes use
// what Attach returns for it.
type Network interface {
	// Attach connects a host under its name and returns its attachment,
	// which its processes share. Called once per host, before it boots.
	Attach(h sim.Host) HostNet
	// Block stops traffic from one host to another (one way), until
	// Heal; Heal removes every block (held traffic flows again).
	Block(from, to string)
	Heal()
	// StopFaults is called when the fault phase ends: no more injected
	// resets or losses. Properties of links (a slow one stays slow) stay.
	StopFaults()
}

// LatencyReporter is a network that reports its per-seed latency, the
// minimum and the mean (a latency spike's included), for the run's
// Settings (MinLatency, MeanLatency) and the checks that model it. The
// runner finds it through dst.As, so a wrapper that Unwraps keeps it.
type LatencyReporter interface {
	Latency() (min, mean time.Duration)
}

// Unblocker is a network that can lift one block (Block's) alone: a cut
// link heals while others stay cut. Without it, the runner lifts one by
// Heal and blocking the rest again.
type Unblocker interface{ Unblock(from, to string) }

// Shaper is a network that can degrade one link for a while: Slow adds
// extra latency to the link from one host to another (one way) until
// HealSlow, and Lossy makes it lose a share level of its segments and
// datagrams until HealLoss, the way the link.slow and link.lossy
// properties do while they last. Each says whether it did anything:
// false if that link is degraded in that dimension already, by a
// property (link.slow, link.lossy) or an episode still running
// (episodes never compound; the fault skips). The Heal methods are
// always safe to call. A network without a Shaper never gets the link
// episodes: its links stay as they are. A Shaper reports an episode's
// spans on its Timeline ("slow", "lossy", the runner naming the
// injection that began each).
type Shaper interface {
	Slow(from, to string, extra time.Duration) bool
	HealSlow(from, to string)
	Lossy(from, to string, level float64) bool
	HealLoss(from, to string)
}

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
	sim.Span
}

// What the runner reports about a network, from the network itself when
// it has these (h.Link); see each for what the runner reports without.
type (
	// LinkReporter describes the link from one host to another, for
	// checks with a bound on delay: its added latency (beyond the swarm's
	// MinLatency and MeanLatency), its chance of losing a segment, whether
	// it drops datagrams. Without it, h.Link reports a link that adds
	// nothing; a network that adds latency of its own must have it, or
	// bounded checks fail.
	LinkReporter interface {
		Link(from, to string) LinkInfo
	}
)

// LinkInfo is how a link (one direction between two hosts) behaves in a
// run, decided once per run (link.slow, link.lossy, link.udp-block):
// LinkReporter's, and dsttest's Harness.Link.
type LinkInfo struct {
	Extra      time.Duration // added latency: a slow link (stays slow in recovery)
	Loss       float64       // chance a segment is lost (retransmitted) or a datagram lost, in the fault phase
	UDPBlocked bool          // drops every datagram, TCP still flows, in the fault phase
}
