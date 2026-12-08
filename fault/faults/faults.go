// Package faults is the built-in faults, each declared with package
// fault's exported API alone, as a test's own faults are: nothing here
// has access the runner doesn't give everyone ([no-special-access]).
// Their names are the dotted families a test enables (fault.Enable):
//
//	host.power-loss host.pause host.lose host.mass-restart host.slow
//	process.kill process.terminate process.pause
//	host.crash (process.kill or host.power-loss, mixed per run: one schedule)
//	link.cut (a share of them one way) link.cut-one-way
//	link.reset link.udp-loss link.udp-dup link.heal-reset     (per call)
//	link.slow link.lossy link.udp-block link.latency-spike    (properties)
//	disk.full disk.corrupt disk.stall
//	disk.power-loss-in-io disk.torn disk.holes                (per call)
//	disk.data-writeback                                       (per call)
//	disk.errors.{fsync,write,read,meta,no-space,dir-fsync,close} (per call)
//	disk.dirs-unordered disk.slow                             (properties)
//	service.outage
//	clock.step clock.boot-step
//	points.latency                                            (fault points' latency alone)
//	link.slow-episode link.lossy-episode disk.slow-episode host.slow-episode (episodes)
//
// dsttest.DefaultFaults() enables most of them; its doc lists those it
// leaves out.
//
// A device honours the per-call and property faults it asks about
// (env.Happens, env.Has): simdisk the disk ones, simnet the link ones. A
// test's own disk may ask about the same faults, or declare its own.
//
// Verified:
//   - [no-special-access] This package imports only fault, device and the
//     standard library, and the runner names it only to build its catalog
//     (All, and its group rules, Groups, which a Mix adds its own to with
//     Mix.Group): a copy of a built-in declared in a test, under the same
//     name, runs exactly as the built-in does.
package faults

import (
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/fault"
)

// ---- hosts and processes ----

// HostPowerLoss powers a host off (its disk loses what it hadn't made
// durable) and back on after a downtime.
func HostPowerLoss() *fault.ScheduledFault { return hostPowerLoss }

var hostPowerLoss *fault.ScheduledFault = fault.Scheduled("host.power-loss", fault.Every(500*time.Millisecond, 4500*time.Millisecond),
	fault.AnyHost().Where(func(h fault.Host) bool { return !h.Spared() }),
	func(h fault.Host, inj *fault.Injection) fault.Undo {
		if !h.PowerOff() {
			return fault.Undo{}
		}
		return inj.For(h.PowerOn)
	}, fault.Lasting(10*time.Millisecond, 2010*time.Millisecond).Uniform())

// ProcessKill kills a process (kill -9, a panic, the OOM killer): the
// host stays up, so its disk keeps everything written; it restarts after
// a downtime.
func ProcessKill() *fault.ScheduledFault { return processKill }

var processKill *fault.ScheduledFault = fault.Scheduled("process.kill", fault.Every(500*time.Millisecond, 4500*time.Millisecond),
	fault.AnyProcess().Where(func(p fault.Process) bool { return !p.Host().Spared() }),
	func(p fault.Process, inj *fault.Injection) fault.Undo {
		if !p.Kill() {
			return fault.Undo{}
		}
		return inj.For(p.Restart)
	}, fault.Lasting(10*time.Millisecond, 2010*time.Millisecond).Uniform())

// ProcessTerminate terminates a process (a rolling deploy, a scale-in,
// systemctl stop): SIGTERM, which code sees through dst.NotifyContext,
// then a grace period fixed for the run, after which the process is
// killed unless it has exited (every goroutine returned); it restarts a
// downtime after the grace period ends. A process with no SIGTERM
// registration dies at once, as a Go process does (not in DefaultFaults()).
func ProcessTerminate() *fault.ScheduledFault { return processTerminate }

var processTerminate *fault.ScheduledFault = fault.Scheduled("process.terminate", fault.Every(500*time.Millisecond, 4500*time.Millisecond),
	fault.AnyProcess().Where(func(p fault.Process) bool { return !p.Host().Spared() }),
	func(p fault.Process, inj *fault.Injection) fault.Undo {
		grace := inj.Size()
		if !p.Terminate(grace) {
			return fault.Undo{}
		}
		return fault.Undo{After: grace, Next: func() fault.Undo { return inj.For(p.Restart) }}
	}, fault.Size(100*time.Millisecond, 5*time.Second).PerEvent(fault.Fixed()),
	fault.Lasting(10*time.Millisecond, 2010*time.Millisecond).Uniform())

// HostCrash takes a host down, by a process kill or a power loss, mixed
// per run: one schedule, each turn a kill in the run's share of turns
// (a quarter of runs all kills, a quarter all power losses, the rest a
// uniform share), else a power loss; both kinds' downtime is the run's
// one Lasting. It is the union of process.kill and host.power-loss, for
// a test that wants both kinds: enabling those two instead runs two
// schedules, twice the hosts taken down.
func HostCrash() fault.Fault { return hostCrash }

var hostCrash fault.Fault = fault.Either("host.crash", fault.Every(500*time.Millisecond, 4500*time.Millisecond),
	fault.Level(0, 1).Ends(0.25), processKill, hostPowerLoss,
	fault.Lasting(10*time.Millisecond, 2010*time.Millisecond).Uniform())

// HostPause freezes a host (a VM stall, a long GC pause) and thaws it.
func HostPause() *fault.ScheduledFault { return hostPause }

var hostPause *fault.ScheduledFault = fault.Scheduled("host.pause", fault.Every(500*time.Millisecond, 4500*time.Millisecond),
	fault.AnyHost().Where(func(h fault.Host) bool { return !h.Paused() }),
	func(h fault.Host, inj *fault.Injection) fault.Undo {
		if !h.Pause() {
			return fault.Undo{}
		}
		return inj.For(h.Resume)
	}, fault.Lasting(10*time.Millisecond, pauseMax))

// ProcessPause freezes one process alone (SIGSTOP, a long GC pause in it)
// and thaws it; the other processes of its host carry on (not in
// dsttest.DefaultFaults()).
func ProcessPause() *fault.ScheduledFault { return processPause }

var processPause *fault.ScheduledFault = fault.Scheduled("process.pause", fault.Every(500*time.Millisecond, 4500*time.Millisecond),
	fault.AnyProcess(),
	func(p fault.Process, inj *fault.Injection) fault.Undo {
		if !p.Pause() {
			return fault.Undo{}
		}
		return inj.For(p.Resume)
	}, fault.Lasting(10*time.Millisecond, pauseMax))

// HostLose loses a host for good, with its disk: only one the test's
// OnLoss accepts at that moment.
func HostLose() *fault.ScheduledFault { return hostLose }

var hostLose *fault.ScheduledFault = fault.Scheduled("host.lose", fault.Every(time.Second, 6*time.Second),
	fault.AllHosts().Where(func(h fault.Host) bool { return !h.Lost() && !h.Spared() && h.Losable() }),
	func(h fault.Host, inj *fault.Injection) fault.Undo {
		h.Lose()
		return fault.Undo{}
	})

// HostSlow makes some hosts slow, fixed for the run: each stalls for
// short spells now and then, on its own rhythm (a starved CPU).
func HostSlow() fault.Fault { return hostSlow }

var hostSlow fault.Fault = &rhythm[fault.Host]{
	name: "host.slow", every: [2]time.Duration{10 * time.Millisecond, 100 * time.Millisecond},
	where: fault.AnyHost().Some(fault.Chance(0, 0.4)),
	act: func(h fault.Host, d time.Duration) fault.Undo {
		if !h.Pause() { // refused if it is paused already
			return fault.Undo{}
		}
		return fault.Undo{After: d, Do: func() {
			if !h.Lost() {
				h.Resume()
			}
		}}
	},
	lasting: [2]time.Duration{2 * time.Millisecond, 50 * time.Millisecond},
}

// HostSlowEpisode makes some hosts slow for a while, now and then: each
// episode is a window (a mean in [0.5s, 4s], each episode's exponential
// around it) within which the host runs in short beats — host.slow's
// physics (pauses of a mean in [2ms, 50ms], a gap of a mean in
// [10ms, 100ms]) — and is fully normal between the beats and outside
// the windows: the quiet → flapping → quiet cycle that trips failure
// detectors, hysteresis and retry storms, where host.slow beats forever
// and never is quiet. One episode per host at a time; host.slow's beats
// and an episode's coexist (a Pause on a paused host is refused, and
// dedupes). Episodes heal by the fault phase's end ([episode-heals]);
// host.pause stays a freeze. Opt-in: not in DefaultFaults or Gray —
// enable with [Episodes] or by name.
func HostSlowEpisode() fault.Fault { return hostSlowEpisode }

var hostSlowEpisode fault.Fault = &episode[fault.Host]{
	name: "host.slow-episode", beats: true,
	window:  [2]time.Duration{500 * time.Millisecond, 4 * time.Second},
	gap:     [2]float64{1.0 / 8, 1.0 / 2},
	beatLen: [2]time.Duration{2 * time.Millisecond, 50 * time.Millisecond},
	beatGap: [2]time.Duration{10 * time.Millisecond, 100 * time.Millisecond},
	share:   [2]float64{0, 0.4},
	where:   fault.AnyHost(),
	act: func(r *episodeRun[fault.Host], h fault.Host, _ time.Duration, rr *rand.Rand) fault.Undo {
		if !h.Pause() { // refused: paused already (an overlapping beat) or down
			return fault.Undo{}
		}
		b := expDur(rr, r.beatMean)
		if end := r.win[h.Name()]; end > r.now {
			b = min(b, end-r.now) // the beat ends with its window
		}
		return fault.Undo{After: b, Do: func() {
			if !h.Lost() {
				h.Resume()
			}
		}}
	},
}

// HostMassRestart takes most hosts down at once now and then, each back
// after its own downtime: a power event (all within an instant), or a
// fast rolling deploy or cluster-wide restart (spread over up to 10s).
// Each event is power loss or kills, kills in a share of events drawn per
// run as host.crash's (a quarter of runs all kills, a quarter none, the
// rest uniform); one that wouldn't
// finish within the fault phase is skipped.
func HostMassRestart() fault.Fault { return hostMassRestart }

var hostMassRestart fault.Fault = massRestart{massKills}

// ---- clocks ----

// ClockStep steps a running host's wall clock, forward or back (an NTP
// step): w.Now jumps, while timers, deadlines and w.Since and w.Until, on
// the local clock, don't (not in dsttest.DefaultFaults()). A bug that needs a
// step between a write and a reboot (an expiry persisted as a wall time)
// is ClockBootStep's.
//
// Code that keeps w.Now() values (in locals, its own fields or types) and
// compares them with Sub, Before, After, Compare or Equal fails under it
// where production's monotonic readings wouldn't (a false positive):
// measure with w.Since and w.Until. dstlint reports the comparisons it can
// see, but not one made through an interface: give an app-level clock an
// adapter whose monotonic half comes from w.Since (site/reference/fault-model.md).
func ClockStep() *fault.ScheduledFault { return clockStep }

var clockStep *fault.ScheduledFault = fault.Scheduled("clock.step", fault.Every(500*time.Millisecond, 5*time.Second),
	fault.AnyHost(),
	func(h fault.Host, inj *fault.Injection) fault.Undo {
		d := inj.Size()
		if inj.Rand().IntN(2) == 0 {
			d = -d
		}
		h.Clock().Step(d)
		return fault.Undo{} // a stepped clock stays stepped
	}, fault.Size(100*time.Millisecond, 10*time.Second), fault.StepsClocks())

// ClockBootStep steps a host's wall clock as it boots in the fault phase
// (NTP's first sync stepping a drifted clock, a VM restored from a
// snapshot), before its code runs: in a share of boots fixed for the run
// (Chance), each step uniform up to a per-run maximum (Size: 100ms to a
// minute), nine in ten forward (Level). The sizes are those of real boot
// steps: seconds of drift in a real-time clock that ran unsynced while
// the host was down, minutes after a VM restored from a snapshot; and
// mostly forward, since a stopped or restored clock lags. Timers,
// deadlines and w.Since don't move; w.Now does, and so does every wall
// time the host compares with one it persisted before the crash (not in
// dsttest.DefaultFaults()).
func ClockBootStep() *fault.ScheduledFault { return clockBootStep }

var clockBootStep *fault.ScheduledFault = fault.Scheduled("clock.boot-step", fault.AtBoot(), fault.AnyHost(),
	func(h fault.Host, inj *fault.Injection) fault.Undo {
		d := inj.Size()
		if inj.Rand().Float64() >= inj.Level() {
			d = -d
		}
		h.Clock().Step(d)
		return fault.Undo{} // a stepped clock stays stepped
	}, fault.Chance(0.25, 1), fault.Level(0.9, 0.9), fault.Size(100*time.Millisecond, time.Minute).PerEvent(fault.Around(0, 1)), fault.StepsClocks())

// ---- links ----

// The longest mean pause and outage: today's 10^3.3 and 10^3.5 ms.
const (
	pauseMax  = 1995262 * time.Microsecond
	outageMax = 3162278 * time.Microsecond
)

// LinkCut partitions the hosts: every link across a random split, both
// ways, until it heals; in half the runs half the cuts are one way
// (traffic flows from one side only).
func LinkCut() fault.Fault { return linkCut }

var linkCut fault.Fault = cutFault{linkCutBoth}

// linkCutBoth is LinkCut's schedule, lengths and action; cutFault adds
// the one-way cuts.
// ways, until it heals.
var linkCutBoth = fault.Scheduled("link.cut", fault.Every(500*time.Millisecond, 4500*time.Millisecond), fault.Split(),
	func(l fault.Link, inj *fault.Injection) fault.Undo {
		if !l.Cut() {
			return fault.Undo{}
		}
		return inj.For(l.Heal)
	}, fault.Lasting(10*time.Millisecond, 3010*time.Millisecond).Uniform())

// LinkCutOneWay cuts one way only, every time, on a schedule of its own
// (not in dsttest.DefaultFaults(): LinkCut's one-way cuts are).
func LinkCutOneWay() *fault.ScheduledFault { return linkCutOneWay }

var linkCutOneWay *fault.ScheduledFault = fault.Scheduled("link.cut-one-way", fault.Every(500*time.Millisecond, 4500*time.Millisecond), fault.SplitOneWay(),
	func(l fault.Link, inj *fault.Injection) fault.Undo {
		if !l.Cut() {
			return fault.Undo{}
		}
		return inj.For(l.Heal)
	}, fault.Lasting(10*time.Millisecond, 3010*time.Millisecond).Uniform())

// Per-call faults a network asks about (simnet: env.Happens).

// LinkReset resets a connection, per segment written (an RST mid-stream).
func LinkReset() *fault.CallFault { return linkReset }

// LinkUDPLoss loses a datagram.
func LinkUDPLoss() *fault.CallFault { return linkUDPLoss }

// LinkUDPDup delivers a datagram twice.
func LinkUDPDup() *fault.CallFault { return linkUDPDup }

// LinkHealReset resets, when a partition heals, a connection that was
// across it.
func LinkHealReset() *fault.CallFault { return linkHealReset }

var (
	linkReset     = fault.PerCall("link.reset", fault.Chance(0, 0.002))
	linkUDPLoss   = fault.PerCall("link.udp-loss", fault.Chance(0, 0.2))
	linkUDPDup    = fault.PerCall("link.udp-dup", fault.Chance(0, 0.05))
	linkHealReset = fault.PerCall("link.heal-reset", fault.Chance(0, 1))
)

// Properties a network asks about, per link ("a>b") or once ("").

// LinkSlow adds latency to a link.
func LinkSlow() *fault.PropertyFault { return linkSlow }

// LinkLossy loses a share of a link's segments and datagrams: TCP
// retransmits, so a loss delays the stream; a datagram is gone.
func LinkLossy() *fault.PropertyFault { return linkLossy }

// LinkUDPBlock drops every datagram on a link while TCP still flows (a
// firewall rule).
func LinkUDPBlock() *fault.PropertyFault { return linkUDPBlock }

// LinkLatencySpike multiplies the network's mean latency by 20, for the
// whole run.
func LinkLatencySpike() *fault.PropertyFault { return linkLatencySpike }

var (
	linkSlow         = fault.Property("link.slow", fault.Chance(0, 0.5), fault.Size(5*time.Millisecond, 300*time.Millisecond).PerEvent(fault.Around(0.5, 1.5)))
	linkLossy        = fault.Property("link.lossy", fault.Chance(0, 0.5), fault.Level(0.01, 0.2))
	linkUDPBlock     = fault.Property("link.udp-block", fault.Chance(0, 0.3), fault.OffShare(0.75))
	linkLatencySpike = fault.Property("link.latency-spike", fault.Chance(1, 1), fault.OffShare(0.75))
)

// LinkSlowEpisode makes one link slow for a while, now and then: each
// episode adds latency to a drawn link (link.slow's own severity: a run's
// mean in [5ms, 300ms], each episode a factor in [0.5, 1.5] of it) for a
// drawn window (a mean in [0.3s, 3s], each episode's exponential around
// it), then the link is normal again — an episode, where link.slow's
// slowness is a property that stays, recovery and all. Episodes never
// compound: a link link.slow already slows is skipped, not shaped
// further ([episode-skip]). A network without device.Shaper never gets
// the fault. Opt-in: not in DefaultFaults or Gray — enable with
// [Episodes] or by name.
func LinkSlowEpisode() fault.Fault { return linkSlowEpisode }

var linkSlowEpisode fault.Fault = &episode[fault.Link]{
	name:   "link.slow-episode",
	window: [2]time.Duration{300 * time.Millisecond, 3 * time.Second},
	gap:    [2]float64{1.0 / 8, 1.0 / 2},
	share:  [2]float64{0, 0.5},
	shapes: true,
	severity: func(settings *rand.Rand) episodeSev {
		return episodeSev{size: logUniformDur(settings, 5*time.Millisecond, 300*time.Millisecond)}
	},
	where: fault.AnyLink(),
	act: func(r *episodeRun[fault.Link], l fault.Link, w time.Duration, rr *rand.Rand) fault.Undo {
		extra := time.Duration(float64(r.sev.size) * uniformFloat(rr, 0.5, 1.5))
		if !r.shaper.Slow(l.From(), l.To(), extra) { // a property or an episode shapes it already
			if sk, ok := l.(fault.Skipper); ok {
				sk.Skip("link.slow-episode", "already slow")
			}
			return fault.Undo{}
		}
		return fault.Undo{After: w, Do: func() { r.shaper.HealSlow(l.From(), l.To()) }}
	},
}

// LinkLossyEpisode makes one link lose segments and datagrams for a
// while, now and then: each episode loses a drawn share of them (a run's
// level in [0.01, 0.2], link.lossy's) on a drawn link for a drawn window
// (a mean in [0.3s, 3s], each episode's exponential around it), then the
// link is normal again — TCP retransmits, a datagram is gone, as under
// link.lossy, which stays. Episodes never compound: a link link.lossy
// already lossy is skipped, not shaped further ([episode-skip]). A
// network without device.Shaper never gets the fault. Opt-in: not in
// DefaultFaults or Gray — enable with [Episodes] or by name.
func LinkLossyEpisode() fault.Fault { return linkLossyEpisode }

var linkLossyEpisode fault.Fault = &episode[fault.Link]{
	name:   "link.lossy-episode",
	window: [2]time.Duration{300 * time.Millisecond, 3 * time.Second},
	gap:    [2]float64{1.0 / 8, 1.0 / 2},
	share:  [2]float64{0, 0.5},
	shapes: true,
	severity: func(settings *rand.Rand) episodeSev {
		return episodeSev{level: uniformFloat(settings, 0.01, 0.2)}
	},
	where: fault.AnyLink(),
	act: func(r *episodeRun[fault.Link], l fault.Link, w time.Duration, _ *rand.Rand) fault.Undo {
		if !r.shaper.Lossy(l.From(), l.To(), r.sev.level) { // a property or an episode shapes it already
			if sk, ok := l.(fault.Skipper); ok {
				sk.Skip("link.lossy-episode", "already lossy")
			}
			return fault.Undo{}
		}
		return fault.Undo{After: w, Do: func() { r.shaper.HealLoss(l.From(), l.To()) }}
	},
}

// ---- disks ----

// DiskFull fills a disk: it holds no more than it does now until the
// faults stop.
func DiskFull() *fault.ScheduledFault { return diskFull }

var diskFull *fault.ScheduledFault = fault.Scheduled("disk.full", fault.Every(time.Second, 6*time.Second),
	fault.Devices[device.Filler]("").Where(func(d fault.Device) bool {
		f, ok := fault.As[device.FullReporter](d.Value())
		return !d.Host().Spared() && !(ok && f.Full())
	}),
	func(d fault.Device, inj *fault.Injection) fault.Undo {
		if f, ok := fault.As[device.Filler](d.Value()); ok && !f.Fill() {
			inj.Skip("full already") // not an injection ([skip-is-a-refusal])
		}
		return fault.Undo{}
	})

// DiskCorrupt corrupts a file at rest, silently (a flipped bit, a
// misdirected write), telling the test (Harness.OnCorrupt): every 1/4 to
// 1x of the fault phase on average, on a disk of a host that is up or
// down (data at rest: a crashed host's disk too, before its recovery
// reads it).
func DiskCorrupt() fault.Fault { return diskCorrupt }

var diskCorrupt fault.Fault = phaseScaled{fault.Scheduled("disk.corrupt", fault.Every(time.Second, time.Second),
	fault.DevicesAtRest[device.Corrupter]("").Where(func(d fault.Device) bool { return !d.Host().Spared() }),
	func(d fault.Device, inj *fault.Injection) fault.Undo {
		cr, _ := fault.As[device.Corrupter](d.Value()) // the chooser's: one it found
		c, ok := cr.Corrupt()
		if !ok {
			inj.Skip("nothing to corrupt") // not an injection ([skip-is-a-refusal])
			return fault.Undo{}
		}
		inj.Report(c)
		return fault.Undo{}
	}, fault.OffShare(0)), 0.25, 1}

// DiskStall makes some disks stop answering now and then, each on its own
// rhythm: every 1/4 to 1x of the fault phase on average, each stall up to
// the fault phase (at most 30s), log-uniformly from a tenth of that (at
// most 100ms); a stall ends by the end of the phase.
func DiskStall() fault.Fault { return diskStall }

var diskStall fault.Fault = &rhythm[fault.Device]{
	name: "disk.stall", phaseEvery: [2]float64{0.25, 1}, off: 0.5, allShare: 1.0 / 3,
	where: fault.Devices[device.Staller]("").Some(fault.Chance(0, 1)),
	act: func(d fault.Device, l time.Duration) fault.Undo {
		if s, ok := fault.As[device.Staller](d.Value()); ok && !s.Stall(l) {
			if sk, ok := d.(fault.Skipper); ok {
				sk.Skip("disk.stall", "stalled already") // not an injection ([skip-is-a-refusal])
			}
		}
		return fault.Undo{}
	},
	stall: true,
}

// Per-call faults a disk asks about (simdisk: env.Happens).

// DiskPowerLossInIO loses power inside a disk I/O call; the runner
// restarts the host (Settings.SelfCrashRestart).
func DiskPowerLossInIO() *fault.CallFault { return diskPowerLossInIO }

// DiskTorn makes the first write a crash loses survive in part (a torn
// write), per crash and file, as a file system tears one: of the part of
// the write that overwrites bytes the file already had, a prefix cut at
// a page boundary; never part of what the write appends. On the crash
// oracle's file systems (tools/oracle/crash, workload torn; Linux 7.0,
// 2026-12-05) a 4 MiB overwrite was left new up to a page boundary on
// ext4 and XFS and never inside a page, and an append of 2 MiB or 48 MiB
// was never left in part on ext4, XFS or Btrfs.
func DiskTorn() *fault.CallFault { return diskTorn }

// DiskTornBytes tears the first write a crash loses at any byte, an
// append included: a device that tears a block, which no file system
// does by itself and the crash oracle can't see (it works above the
// block layer). Not part of [PowerLossEffects]: enable it, or
// [StrictPOSIX], for code that must survive such a device. It replaces
// [DiskTorn] for the write it tears.
func DiskTornBytes() *fault.CallFault { return diskTornBytes }

// DiskHoles writes a file's unsynced pages back out of order at a crash,
// once per crash and file, as ext4's data=ordered and XFS may: each page
// the writes overwrote holds its old or its new content, independently,
// and what they appended is there up to a page boundary (never a later
// appended page without an earlier one, never a size past the data).
func DiskHoles() *fault.CallFault { return diskHoles }

// DiskDataWriteback writes a file's unsynced pages back at a crash as a
// file system that doesn't order data before the size does (ext4
// mounted data=writeback, ext2): the size may cover pages that never
// reached the disk, which read as zeros, before or after pages that
// did. Once per crash and file, like [DiskHoles], which it replaces for
// that file. Not part of [PowerLossEffects]: enable it by name for code
// that must survive such a file system.
func DiskDataWriteback() *fault.CallFault { return diskDataWriteback }

// DiskErrorsFsync fails a file Sync with unsynced writes with EIO; those
// writes never become durable, and the next Sync succeeds (Linux's
// writeback-error semantics).
func DiskErrorsFsync() *fault.CallFault { return diskErrorsFsync }

// DiskErrorsWrite fails a write with EIO, writing nothing.
func DiskErrorsWrite() *fault.CallFault { return diskErrorsWrite }

// DiskErrorsRead fails a read with EIO, reading nothing.
func DiskErrorsRead() *fault.CallFault { return diskErrorsRead }

// DiskErrorsMeta fails a create, mkdir, link, rename, remove, stat or
// readdir with EIO, doing nothing.
func DiskErrorsMeta() *fault.CallFault { return diskErrorsMeta }

// DiskErrorsNoSpace fails a create, mkdir or link with ENOSPC while bytes
// are free (a full inode table).
func DiskErrorsNoSpace() *fault.CallFault { return diskErrorsNoSpace }

// DiskErrorsDirFsync fails a directory Sync with pending changes with
// EIO, making none of them durable (they stay pending).
func DiskErrorsDirFsync() *fault.CallFault { return diskErrorsDirFsync }

// DiskErrorsClose fails a Close with EIO; the file is closed anyway, as
// close(2) releases the descriptor whatever it returns.
func DiskErrorsClose() *fault.CallFault { return diskErrorsClose }

var (
	diskPowerLossInIO  = fault.PerCall("disk.power-loss-in-io", fault.Chance(0, 0.002), fault.AvoidsSpared())
	diskTorn           = fault.PerCall("disk.torn", fault.Chance(0, 1))
	diskTornBytes      = fault.PerCall("disk.torn-bytes", fault.Chance(0, 1))
	diskHoles          = fault.PerCall("disk.holes", fault.Chance(0, 1))
	diskDataWriteback  = fault.PerCall("disk.data-writeback", fault.Chance(0, 1))
	diskErrorsFsync    = fault.PerCall("disk.errors.fsync", fault.Chance(0, 0.05), fault.AvoidsSpared())
	diskErrorsWrite    = fault.PerCall("disk.errors.write", fault.Chance(0, 0.005), fault.AvoidsSpared())
	diskErrorsRead     = fault.PerCall("disk.errors.read", fault.Chance(0, 0.005), fault.AvoidsSpared())
	diskErrorsMeta     = fault.PerCall("disk.errors.meta", fault.Chance(0, 0.005), fault.AvoidsSpared())
	diskErrorsNoSpace  = fault.PerCall("disk.errors.no-space", fault.Chance(0, 0.005), fault.AvoidsSpared())
	diskErrorsDirFsync = fault.PerCall("disk.errors.dir-fsync", fault.Chance(0, 0.05), fault.AvoidsSpared())
	diskErrorsClose    = fault.PerCall("disk.errors.close", fault.Chance(0, 0.005), fault.AvoidsSpared())
)

// Properties a disk asks about, once per disk.

// DiskDirsUnordered makes a disk's directory changes survive a crash per
// name, not as one journal: a file system without a journal. On the
// crash oracle (tools/oracle/crash, workload dirs; Linux 7.0, 2026-12-05) ext4
// without a journal kept a later unsynced create and lost earlier ones
// in other directories; ext4 in four journalled modes and XFS never
// did, and Btrfs only kept an fsynced file's name ahead of earlier
// changes, which every disk here does. Not part of [PowerLossEffects]:
// enable it, or [StrictPOSIX], for code that must survive ext2 or ext4
// without a journal.
func DiskDirsUnordered() *fault.PropertyFault { return diskDirsUnordered }

// DiskFsyncStrict makes a disk's fsync cover only what it names, which
// is all POSIX promises: a file's fsync its data and not its name, a
// directory's fsync its own entries and not the creation of the
// directories above it. Without it an fsync also makes durable the
// file's name and every directory on the path that isn't durable yet,
// as every file system the crash oracle ran on did (ext4 in four modes,
// XFS, Btrfs, ext4 without a journal, ext2: tools/oracle/crash, workload nest;
// Linux 7.0, 2026-12-05). Not part of [PowerLossEffects]: enable it, or
// [StrictPOSIX], to find a missing directory fsync.
func DiskFsyncStrict() *fault.PropertyFault { return diskFsyncStrict }

// DiskSlow makes a disk's fsyncs 10 to 100 times slower.
func DiskSlow() *fault.PropertyFault { return diskSlow }

var (
	diskDirsUnordered = fault.Property("disk.dirs-unordered", fault.Chance(1, 1), fault.OffShare(0.5))
	diskFsyncStrict   = fault.Property("disk.fsync-strict", fault.Chance(1, 1))
	diskSlow          = fault.Property("disk.slow", fault.Chance(0, 0.4), fault.Level(10, 100))
)

// DiskSlowEpisode makes one disk's fsyncs much slower for a while, now
// and then: each episode slows a drawn disk's Syncs by a drawn factor
// (a run's in [10, 100], disk.slow's) for a drawn window (a mean in
// [0.5s, 4s], each episode's exponential around it), then the disk syncs
// at its usual speed again — reads and writes untouched, as under
// disk.slow, which stays. Episodes never compound: a disk disk.slow
// already slows is skipped, not slowed further ([episode-skip]). A disk
// without device.Slower is never chosen. Opt-in: not in DefaultFaults or
// Gray — enable with [Episodes] or by name.
func DiskSlowEpisode() fault.Fault { return diskSlowEpisode }

var diskSlowEpisode fault.Fault = &episode[fault.Device]{
	name:   "disk.slow-episode",
	window: [2]time.Duration{500 * time.Millisecond, 4 * time.Second},
	gap:    [2]float64{1.0 / 8, 1.0 / 2},
	share:  [2]float64{0, 0.4},
	severity: func(settings *rand.Rand) episodeSev {
		return episodeSev{level: uniformFloat(settings, 10, 100)}
	},
	where: fault.Devices[device.Slower](""),
	act: func(r *episodeRun[fault.Device], d fault.Device, w time.Duration, _ *rand.Rand) fault.Undo {
		s, ok := fault.As[device.Slower](d.Value())
		if !ok || !s.Slow(r.sev.level) { // a property or an episode slows it already
			if sk, ok := d.(fault.Skipper); ok {
				sk.Skip("disk.slow-episode", "already slow")
			}
			return fault.Undo{}
		}
		return fault.Undo{After: w, Do: s.Fast}
	},
}

// ---- services and points ----

// ServiceOutage takes a whole service down: every point of it fails until
// it is back.
func ServiceOutage() *fault.ScheduledFault { return serviceOutage }

var serviceOutage *fault.ScheduledFault = fault.Scheduled("service.outage", fault.Every(500*time.Millisecond, 4500*time.Millisecond), fault.AnyService(),
	func(h fault.Host, inj *fault.Injection) fault.Undo {
		if !h.PowerOff() {
			return fault.Undo{}
		}
		return inj.For(h.PowerOn)
	}, fault.Lasting(10*time.Millisecond, outageMax))

// PointsLatency slows fault points without ever failing them, for points
// the test doesn't enable: so crashes land between a request's steps.
func PointsLatency() *fault.CallFault { return pointsLatency }

var pointsLatency *fault.CallFault = fault.PerCall("points.latency", fault.Chance(1, 1))

// All is every built-in fault, the runner's catalog, in a fixed order.
func All() []fault.Fault {
	return []fault.Fault{
		hostPowerLoss, processKill, processTerminate, linkCut, linkCutOneWay, hostPause, serviceOutage, hostLose, hostMassRestart,
		hostSlow, diskFull, diskCorrupt, diskStall,
		diskPowerLossInIO, diskTorn, diskTornBytes, diskHoles, diskDataWriteback,
		diskErrorsFsync, diskErrorsWrite, diskErrorsRead, diskErrorsMeta, diskErrorsNoSpace, diskErrorsDirFsync, diskErrorsClose,
		diskDirsUnordered, diskFsyncStrict, diskSlow,
		linkReset, linkUDPLoss, linkUDPDup, linkHealReset,
		linkSlow, linkLossy, linkUDPBlock, linkLatencySpike,
		pointsLatency, clockStep, clockBootStep, hostCrash, processPause,
		linkSlowEpisode, linkLossyEpisode, diskSlowEpisode, hostSlowEpisode,
	}
}

// Groups are the catalog's swarm rules over its faults, which the runner
// applies in every run (a Mix adds its own with Mix.Group).
func Groups() []fault.FaultGroup { return []fault.FaultGroup{grayMild} }

// GrayMild keeps gray failure survivable in a third of runs: of the gray
// kinds on in the run (all of Gray but disk.stall), only one or two stay
// on ([gray-mild]).
func GrayMild() fault.FaultGroup { return grayMild }

var grayMild fault.FaultGroup = fault.Group("gray", "link.slow", "link.lossy", "link.heal-reset", "host.slow", "disk.slow", "link.udp-block").
	Subset(1.0/3, 1, 2)

// Families, by name, for a Mix (fault.Enable(faults.Gray()...)). Each
// call returns a new slice.

// Gray is gray failure: slow or flaky rather than down. In a third of
// runs only one or two of its kinds are on (GrayMild).
func Gray() []string {
	return []string{"link.slow", "link.lossy", "link.heal-reset", "link.udp-block", "host.slow", "disk.slow", "disk.stall"}
}

// PowerLossEffects is what a power loss does to a disk under a default
// Linux file system (ext4, XFS, Btrfs): writes torn at a page boundary,
// power lost inside an I/O call, a file's pages written back out of
// order. Each was seen on a real file system by the crash oracle
// (tools/oracle/crash). What POSIX also allows and those file systems
// don't do is [StrictPOSIX].
func PowerLossEffects() []string {
	return []string{"disk.torn", "disk.power-loss-in-io", "disk.holes"}
}

// StrictPOSIX is what POSIX allows a crash to do and no default Linux
// file system did on the crash oracle: an fsync that covers only what
// it names (disk.fsync-strict: a file's fsync doesn't keep its name, a
// directory's doesn't keep the directories above it), directory changes
// that survive independently (disk.dirs-unordered: a file system without
// a journal) and a write torn at any byte (disk.torn-bytes: a device
// that tears a block). Enable it with [PowerLossEffects] to find
// portability bugs, a missing directory fsync first among them:
//
//	fault.Enable(faults.PowerLossEffects()...).Enable(faults.StrictPOSIX()...)
func StrictPOSIX() []string {
	return []string{"disk.fsync-strict", "disk.dirs-unordered", "disk.torn-bytes"}
}

// Network is the network's own faults: connection resets, datagrams lost
// and duplicated, latency spikes.
func Network() []string {
	return []string{"link.reset", "link.udp-loss", "link.udp-dup", "link.latency-spike"}
}

// Episodes is degradation with windows: one link slow, one link lossy,
// one disk's fsyncs slow, one host slow, each for a drawn window and then
// normal again, able to recur — the flapping that trips failure
// detectors, hysteresis and retry storms, where the gray properties stay
// degraded. Opt-in: not in DefaultFaults or Gray (a system that survives
// the gray mix need not survive episodes, and vice versa).
func Episodes() []string {
	return []string{"link.slow-episode", "link.lossy-episode", "disk.slow-episode", "host.slow-episode"}
}

// ---- helpers, on the public API ----

// cutFault is LinkCut: in half the runs (decided after the declaration's
// own settings), each cut is one way with chance 1/2.
type cutFault struct{ f *fault.ScheduledFault }

func (c cutFault) Name() string { return c.f.Name() }

func (c cutFault) With(ps ...fault.Param) fault.Fault {
	return cutFault{c.f.With(ps...).(*fault.ScheduledFault)}
}

func (c cutFault) ForRun(settings *rand.Rand, run fault.Run) fault.Injector {
	in := c.f.ForRun(settings, run)
	if in == nil {
		return nil
	}
	return &cutRun{Injector: in, oneWay: settings.IntN(2) == 0}
}

type cutRun struct {
	fault.Injector
	oneWay bool
}

// Unwrap is the declared fault's run: its Trigger (a Set(AtBoot)) and
// settings, which embedding hides.
func (c *cutRun) Unwrap() fault.Injector { return c.Injector }

var oneWay = fault.SplitOneWay()

func (c *cutRun) Choose(sys fault.System, r *rand.Rand) []fault.Target {
	if c.oneWay && r.IntN(2) == 0 {
		return oneWay.Choose(sys, r)
	}
	return c.Injector.Choose(sys, r)
}

func (c *cutRun) Settings() fault.RunSettings {
	if sr, ok := fault.Capability[fault.SettingsReporter](c.Injector); ok {
		return sr.Settings()
	}
	return fault.RunSettings{}
}

func (c *cutRun) Summary() string {
	if c.oneWay {
		return c.Injector.Summary() + ", half of them one way"
	}
	return c.Injector.Summary()
}

// phaseScaled is f with its Every range a share of the fault phase (unless
// a Set gives it a Schedule of its own).
type phaseScaled struct {
	f      *fault.ScheduledFault
	lo, hi float64
}

func (p phaseScaled) Name() string { return p.f.Name() }

func (p phaseScaled) With(ps ...fault.Param) fault.Fault {
	g := p.f.With(ps...).(*fault.ScheduledFault)
	for _, x := range ps {
		if _, ok := x.(fault.Schedule); ok {
			return g // a schedule of the test's own: not scaled
		}
	}
	return phaseScaled{g, p.lo, p.hi}
}

func (p phaseScaled) ForRun(settings *rand.Rand, run fault.Run) fault.Injector {
	if run.FaultPhase <= 0 {
		return nil
	}
	ph := float64(run.FaultPhase)
	return p.f.With(fault.Every(time.Duration(p.lo*ph), time.Duration(p.hi*ph))).ForRun(settings, run)
}

// rhythm is a fault each of whose targets fires on a rhythm of its own:
// exponential gaps around a mean drawn per run, each injection lasting a
// length drawn around a mean (or, for a stall, up to a share of the
// phase). Its turns are the targets' turns in time order; a strike (a
// turn the runner fires at another time: fault.System.Elapsed tells) hits
// any one of them, leaving their rhythms as they were.
type rhythm[T fault.Target] struct {
	name       string
	off        float64 // the share of runs it is off (0: a third)
	allShare   float64 // the share of runs every target is in (else Some)
	every      [2]time.Duration
	phaseEvery [2]float64 // a share of the fault phase instead
	lasting    [2]time.Duration
	stall      bool
	where      fault.Chooser[T] // with Some
	act        func(t T, length time.Duration) fault.Undo
}

func (f *rhythm[T]) Name() string { return f.name }

func (f *rhythm[T]) ForRun(settings *rand.Rand, run fault.Run) fault.Injector {
	off := f.off
	if off == 0 {
		off = 1.0 / 3
	}
	if settings.Float64() < off {
		return nil
	}
	all := settings.Float64() < f.allShare
	where := f.where.ForRun(settings).All()
	if all {
		where = everyOf(f.where).All()
	}
	in := &rhythmRun[T]{f: f, where: where, all: all, next: map[string]time.Duration{}, phase: run.FaultPhase}
	if f.phaseEvery[1] > 0 {
		if run.FaultPhase <= 0 {
			return nil
		}
		ph := float64(run.FaultPhase)
		in.mean = time.Duration((f.phaseEvery[0] + (f.phaseEvery[1]-f.phaseEvery[0])*settings.Float64()) * ph)
		in.max = min(30*time.Second, run.FaultPhase)
	} else {
		in.mean = f.every[0] + time.Duration(settings.Int64N(int64(f.every[1]-f.every[0])))
		in.last = f.lasting[0] + time.Duration(settings.Int64N(int64(f.lasting[1]-f.lasting[0])))
	}
	return in
}

// everyOf is c without its Some: every candidate, for runs that take all.
func everyOf[T fault.Target](c fault.Chooser[T]) fault.Chooser[T] {
	return c.Some(fault.Chance(1, 1)).ForRun(rand.New(rand.NewPCG(0, 0)))
}

type rhythmRun[T fault.Target] struct {
	f       *rhythm[T]
	where   fault.Chooser[T]
	all     bool
	mean    time.Duration
	last    time.Duration // a spell's mean length
	max     time.Duration // a stall's longest
	phase   time.Duration // the fault phase, and what is left of it at a stall
	left    time.Duration
	init    bool
	now     time.Duration // the time of the turn Wait set up, from the phase's start
	next    map[string]time.Duration
	pending string
}

func (r *rhythmRun[T]) Wait(rr *rand.Rand) (time.Duration, bool) {
	if !r.init {
		return 0, true // a first turn learns the targets
	}
	if len(r.next) == 0 {
		return 0, false
	}
	best := ""
	for _, n := range slices.Sorted(maps.Keys(r.next)) {
		if best == "" || r.next[n] < r.next[best] {
			best = n
		}
	}
	gap := r.next[best] - r.now
	r.now, r.pending = r.next[best], best
	return gap, true
}

func (r *rhythmRun[T]) Choose(sys fault.System, rr *rand.Rand) []fault.Target {
	cands := r.where.Choose(sys, rr)
	if !r.init {
		r.init = true
		for _, t := range cands {
			r.next[t.Name()] = time.Duration(rr.ExpFloat64() * float64(r.mean))
		}
		return nil
	}
	if r.f.stall && r.phase > 0 {
		r.left = r.phase - sys.Elapsed() // a stall ends by the end of the phase
	}
	if sys.Elapsed() < r.now { // a strike: any of them
		if len(cands) == 0 {
			return nil
		}
		return []fault.Target{cands[rr.IntN(len(cands))]}
	}
	name := r.pending
	r.next[name] = r.now + time.Duration(rr.ExpFloat64()*float64(r.mean))
	for _, t := range cands {
		if t.Name() == name {
			return []fault.Target{t}
		}
	}
	return nil // down now: its next turn comes as drawn
}

func (r *rhythmRun[T]) Inject(on []fault.Target, rr *rand.Rand) fault.Undo {
	var undos []fault.Undo
	for _, t := range on {
		var l time.Duration
		if r.f.stall {
			lo := min(100*time.Millisecond, r.max/10)
			l = time.Duration(float64(lo) * math.Pow(float64(r.max)/float64(lo), rr.Float64()))
			if r.phase > 0 {
				l = min(l, r.left)
			}
			if l <= 0 {
				continue
			}
		} else {
			l = time.Duration(rr.ExpFloat64() * float64(r.last))
		}
		if u := r.f.act(t.(T), l); u.Do != nil {
			undos = append(undos, u)
		}
	}
	return fault.Join(undos...)
}

// Settings: a target's mean gap between injections, and a spell's mean
// length (a stall's longest, for disk.stall).
func (r *rhythmRun[T]) Settings() fault.RunSettings {
	if r.f.stall {
		return fault.RunSettings{Every: r.mean, Lasting: r.max}
	}
	return fault.RunSettings{Every: r.mean, Lasting: r.last}
}

func (r *rhythmRun[T]) Summary() string {
	who := "some targets"
	if r.all {
		who = "every target"
	}
	s := who + ", each on its own rhythm, every ~" + r.mean.Round(time.Millisecond).String()
	if r.f.stall {
		return s + ", stalls up to " + r.max.String()
	}
	return s + ", for ~" + r.last.Round(100*time.Microsecond).String()
}

// ---- episodes: degradation with windows ----

// Verified:
//   - [episode-window] An episode degrades its drawn target from the
//     injection's start for its drawn window: the degradation is on the
//     timeline for that span, attributed to the fault (the device's own
//     period, the runner's tag for the injection that began it), and the
//     target is fully normal outside the windows (a check that filters
//     the timeline sees the episodes and nothing else on that target).
//   - [episode-heals] Every episode ends by the end of the fault phase
//     (the loop's drain ends its Undo, the devices' StopFaults a backstop):
//     after the phase nothing an episode touched is degraded — a shaped
//     link flows at its usual speed, a slowed disk syncs at its usual
//     speed, a beaten host runs — unlike the property faults' degradation,
//     which stays, recovery and all.
//   - [episode-strike] A fork that strikes lands an episode fault's
//     episode within strikePoll of the fork when the fault is on and some
//     candidate is not in an episode (the episode starts at the strike,
//     the fault's schedule unmoved); if every candidate is in an episode,
//     the fault declines the strike and the loop tries the next fault.
//   - [episode-skip] An episode never compounds with a property that
//     degrades the same dimension of the same target (link.slow,
//     link.lossy, disk.slow) or with an episode still running on it: the
//     device refuses, the injection is skipped ([skip-is-a-refusal]: no
//     marker, no Injected event) and the standing degradation is all there
//     is. host.slow's beats and an episode's beats are the exception:
//     additive, Pause deduping an overlapping beat.
type episode[T fault.Target] struct {
	name     string
	off      float64          // the share of runs it is off (0: a third)
	window   [2]time.Duration // an episode's mean window's range (log-uniform per run)
	gap      [2]float64       // the mean gap's share of the fault phase (uniform per run)
	share    [2]float64       // the target subset's share range (uniform per run)
	beats    bool             // a host episode: short pauses within each window
	beatLen  [2]time.Duration // a beat's mean length's range (uniform per run)
	beatGap  [2]time.Duration // the mean gap between beats' range (uniform per run)
	shapes   bool             // its act shapes links (needs a device.Shaper)
	severity func(settings *rand.Rand) episodeSev
	where    fault.Chooser[T]
	act      func(r *episodeRun[T], t T, w time.Duration, rr *rand.Rand) fault.Undo
}

// episodeSev is a run's severity, drawn from the settings stream: the
// Size a slow-episode's latency is around, or the Level a lossy
// episode's loss or a slow disk's factor is.
type episodeSev struct {
	size  time.Duration
	level float64
}

func (f *episode[T]) Name() string { return f.name }

func (f *episode[T]) ForRun(settings *rand.Rand, run fault.Run) fault.Injector {
	off := f.off
	if off == 0 {
		off = 1.0 / 3
	}
	if settings.Float64() < off {
		return nil
	}
	if run.FaultPhase <= 0 {
		return nil
	}
	rate := f.share[0] + (f.share[1]-f.share[0])*settings.Float64()
	// Chance(v, v) binds Some without moving the share: the run's own,
	// reported by Settings.
	where := f.where.Some(fault.Chance(rate, rate)).ForRun(settings).All()
	var sev episodeSev // a host episode has no severity: its beats are fixed physics
	if f.severity != nil {
		sev = f.severity(settings)
	}
	r := &episodeRun[T]{
		f: f, where: where, rate: rate,
		winMean: logUniformDur(settings, f.window[0], f.window[1]),
		gapMean: time.Duration((f.gap[0] + (f.gap[1]-f.gap[0])*settings.Float64()) * float64(run.FaultPhase)),
		sev:     sev,
		win:     map[string]time.Duration{}, until: map[string]time.Duration{},
	}
	if f.beats {
		r.beatMean = f.beatLen[0] + time.Duration(settings.Int64N(int64(f.beatLen[1]-f.beatLen[0])))
		r.beatGapMean = f.beatGap[0] + time.Duration(settings.Int64N(int64(f.beatGap[1]-f.beatGap[0])))
	}
	return r
}

// episodeRun is one run's episodes: per target, the window running (its
// end) and the next turn. A turn starts an episode (links, disks: the
// whole window is one degradation, its Undo restoring the target) or,
// for a host, is a beat within a window — Pause now, Resume with the
// beat or the window's end, whichever comes first. The turn that finds
// a window ended schedules the next episode a gap after the window's end
// and acts nothing (the window's Undo restored the target); a strike (a
// turn the runner fires earlier: fault.System.Elapsed tells) starts an
// episode on any candidate not in one, the schedule unmoved, or declines
// when every candidate is in one.
type episodeRun[T fault.Target] struct {
	f           *episode[T]
	where       fault.Chooser[T]
	rate        float64
	winMean     time.Duration
	gapMean     time.Duration
	beatMean    time.Duration
	beatGapMean time.Duration
	sev         episodeSev
	win         map[string]time.Duration // each target's window end (0: none)
	until       map[string]time.Duration // each target's next turn
	init        bool
	now         time.Duration // this turn's time (Choose set it)
	at          time.Duration // the scheduled turn's time (Wait set it)
	pending     string        // the target the scheduled turn is for (Wait picked)
	w           time.Duration // this episode's window (Choose drew it)
	shaper      device.Shaper // the run's network, once it can shape links
}

func (r *episodeRun[T]) Wait(rr *rand.Rand) (time.Duration, bool) {
	if !r.init {
		return 0, true // a first turn learns the targets
	}
	if len(r.until) == 0 {
		return 0, false
	}
	best := ""
	for _, n := range slices.Sorted(maps.Keys(r.until)) {
		if best == "" || r.until[n] < r.until[best] {
			best = n
		}
	}
	r.pending, r.at = best, r.until[best]
	return r.until[best] - r.now, true
}

func (r *episodeRun[T]) Choose(sys fault.System, rr *rand.Rand) []fault.Target {
	r.now = sys.Elapsed()
	if r.f.shapes && r.shaper == nil {
		for _, d := range sys.Devices() { // the run's network, as any host has it ("HOST/net")
			if s, ok := fault.As[device.Shaper](d.Value()); ok {
				r.shaper = s
				break
			}
		}
		if r.shaper == nil {
			return nil // a network that cannot shape links: the fault never injects
		}
	}
	cands := r.where.Choose(sys, rr)
	if !r.init {
		r.init = true
		for _, t := range cands {
			r.until[t.Name()] = r.now + expDur(rr, r.gapMean) // the first episode after one gap
		}
		return nil
	}
	if r.now < r.at { // a strike: an episode now, on any target not in one
		var free []T
		for _, ct := range cands {
			if t, ok := ct.(T); ok && r.win[t.Name()] <= r.now {
				free = append(free, t)
			}
		}
		if len(free) == 0 {
			return nil // every candidate is in an episode: decline, the loop tries the next fault
		}
		t := free[rr.IntN(len(free))]
		r.w = expDur(rr, r.winMean)
		r.win[t.Name()] = r.now + r.w
		return []fault.Target{t}
	}
	name := r.pending
	switch {
	case !r.f.beats: // a turn starts an episode: its window, then a gap
		r.w = expDur(rr, r.winMean)
		r.win[name] = r.now + r.w
		r.until[name] = r.now + r.w + expDur(rr, r.gapMean)
	case r.win[name] > r.now: // a beat within a running window
		r.until[name] = r.now + expDur(rr, r.beatGapMean)
	case r.win[name] > 0: // the window ended: its Undo restored the target; a gap from its end
		r.until[name] = r.win[name] + expDur(rr, r.gapMean)
		r.win[name] = 0
		return nil
	default: // a new window: this turn is its first beat
		r.w = expDur(rr, r.winMean)
		r.win[name] = r.now + r.w
		r.until[name] = r.now + expDur(rr, r.beatGapMean)
	}
	for _, t := range cands {
		if t.Name() == name {
			return []fault.Target{t}
		}
	}
	return nil // down now: its next turn comes as drawn
}

func (r *episodeRun[T]) Inject(on []fault.Target, rr *rand.Rand) fault.Undo {
	t, ok := on[0].(T)
	if !ok {
		return fault.Undo{}
	}
	return r.f.act(r, t, r.w, rr)
}

// Settings: an episode's mean gap and mean window, the run's severity,
// and the share of targets in the run's subset.
func (r *episodeRun[T]) Settings() fault.RunSettings {
	return fault.RunSettings{Every: r.gapMean, Lasting: r.winMean, Size: r.sev.size, Level: r.sev.level, Rate: r.rate}
}

func (r *episodeRun[T]) Summary() string {
	s := "some targets, an episode every ~" + r.gapMean.Round(10*time.Millisecond).String() +
		", each ~" + r.winMean.Round(10*time.Millisecond).String()
	if r.f.beats {
		return s + ", the target slow in beats within each"
	}
	return s
}

// expDur is one draw's length: exponential around a mean.
func expDur(r *rand.Rand, mean time.Duration) time.Duration {
	return time.Duration(r.ExpFloat64() * float64(mean))
}

// logUniformDur draws log-uniformly in [lo, hi] (a Range's default shape).
func logUniformDur(r *rand.Rand, lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return time.Duration(float64(lo) * math.Pow(float64(hi)/float64(lo), r.Float64()))
}

// uniformFloat draws uniformly in [lo, hi].
func uniformFloat(r *rand.Rand, lo, hi float64) float64 {
	if hi <= lo {
		return lo
	}
	return lo + (hi-lo)*r.Float64()
}
