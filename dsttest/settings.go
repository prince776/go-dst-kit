package dsttest

import (
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// DefaultFaults is a new Mix of the built-in faults most systems should
// survive, and fault points:
//
//	host.power-loss host.pause host.slow
//	link.cut link.reset link.udp-loss link.udp-dup link.latency-spike
//	link.slow link.lossy link.heal-reset link.udp-block
//	disk.full disk.errors.* disk.stall disk.slow
//	disk.torn disk.power-loss-in-io disk.holes
//	service.outage
//
// Left out, to enable by name: host.lose (only a system that replaces
// lost hosts can take it: see Harness.OnLoss), host.mass-restart and
// disk.corrupt (for systems that expect them), process.kill,
// process.terminate, process.pause and host.crash (process lifecycles a
// test opts into), link.cut-one-way (link.cut's own cuts are one way in
// half the runs), clock.step and clock.boot-step (clocks stepped, for
// systems that read the wall clock), and points.latency (for a Mix
// without fault points). Gray failure is in: a correct system's timeouts
// must outlast its slowest path, and slow links and disks stay slow in
// the recovery phase. It is a Mix, so a test extends it:
// DefaultFaults().Enable("host.lose").Off("link.slow").
func DefaultFaults() fault.Mix {
	return fault.Enable(
		"host.power-loss", "link.cut", "host.pause", fault.Points, "service.outage",
		"disk.full", "disk.errors").
		Enable(faults.PowerLossEffects()...).Enable(faults.Network()...).Enable(faults.Gray()...)
}

// Settings are a run's settings that aren't faults: the scheduler, the
// clocks' start, what the hosts report, the network's and the disks'
// constant behaviour. Each is drawn from a stream of its own ("run/NAME"
// from the root seed), so turning a fault on or off moves none of them.
type Settings struct {
	PCTDepth   int    // 0: uniform scheduling; else PCT with this depth
	PCTHorizon uint64 // steps PCT's priority drops are drawn from

	// WorkChance is the chance, before each step of a goroutine, that the
	// clock moves though goroutines can run: work takes time. WorkMax
	// bounds what one busy stretch takes. Zero in half the seeds, in the
	// recovery phase and with Options.ExactTime.
	WorkChance float64
	WorkMax    time.Duration

	// Start is what clocks read at the start of the run: in half the seeds
	// a random instant in 2030, in the other half just before a midnight,
	// a month or a new year, so the boundary falls inside the run.
	Start time.Time

	// GOMAXPROCS and NumCPU are what the hosts' Worlds report
	// (w.GOMAXPROCS, w.NumCPU): 1, 2, 4 or 8, and at least that.
	GOMAXPROCS, NumCPU int

	MinLatency  time.Duration // network latency floor
	MeanLatency time.Duration // mean of the latency tail (with link.latency-spike's x20, when the network reports it)

	DiskOrdered    bool          // disks write back in order (else per file, harsher)
	SyncLatency    time.Duration // how long an fsync takes (disk.slow multiplies it)
	EIOLatency     time.Duration // how long an injected EIO takes: 1ms to 1s, log-uniform
	NoSpaceLatency time.Duration // an ENOSPC: 10µs

	// RestartDelay is how long a process that died of a panic (OnPanic)
	// stays down: 10ms to 2s.
	RestartDelay time.Duration
	// SelfCrashRestart is the mean time a host that lost power from
	// inside its own device's call (sim.Env.CrashSelf) stays down,
	// each downtime exponential around it: 10ms to 2s, uniform.
	SelfCrashRestart time.Duration
}

func (s Settings) disk() simdisk.Options {
	return simdisk.Options{Ordered: s.DiskOrdered, SyncLatency: s.SyncLatency, EIOLatency: s.EIOLatency, NoSpaceLatency: s.NoSpaceLatency}
}

func (s Settings) net() simnet.Options {
	return simnet.Options{MinLatency: s.MinLatency, MeanLatency: s.MeanLatency}
}

func (s Settings) String() string {
	sched := "uniform"
	if s.PCTDepth > 0 {
		sched = fmt.Sprintf("pct depth %d, horizon %d", s.PCTDepth, s.PCTHorizon)
	}
	if s.WorkChance > 0 {
		sched += fmt.Sprintf(", work takes time (chance %.2g%% a step, up to %v)", 100*s.WorkChance, s.WorkMax.Round(time.Microsecond))
	}
	return fmt.Sprintf("sched %s, start %s, GOMAXPROCS %d, NumCPU %d, net latency %v+%v, disk{ordered %v, fsync %v}",
		sched, s.Start.Format(time.RFC3339Nano), s.GOMAXPROCS, s.NumCPU, s.MinLatency, s.MeanLatency, s.DiskOrdered, s.SyncLatency)
}

// runRand is the root seed's stream named label: what sched.ConfigRand
// would give (the same formula), before the scheduler exists.
func runRand(seed uint64, label string) *rand.Rand {
	h := fnv.New64a()
	h.Write([]byte(label))
	k := h.Sum64()
	return rand.New(rand.NewPCG(seed^k, seed*0x9e3779b97f4a7c15+k))
}

// drawSettings draws a run's settings.
func drawSettings(seed uint64, runLen time.Duration) Settings {
	s := Settings{MinLatency: 50 * time.Microsecond, NoSpaceLatency: 10 * time.Microsecond}
	if r := runRand(seed, "run/sched"); r.IntN(2) == 0 {
		// Half the seeds use PCT; its horizon is log-uniform over 100 to
		// 100,000 steps, since a run's length isn't known in advance.
		s.PCTDepth = 1 + r.IntN(3)
		s.PCTHorizon = uint64(math.Pow(10, 2+float64(3*r.Float64())))
	}
	if r := runRand(seed, "run/work"); r.IntN(2) == 0 {
		// Log-uniform: 0.1% to 30% of steps, 10µs to 100ms.
		s.WorkChance = math.Pow(10, -3+float64(2.5*r.Float64()))
		s.WorkMax = time.Duration(math.Pow(10, 4+float64(4*r.Float64())))
	}
	s.Start = drawStart(runRand(seed, "run/start"), runLen)
	s.GOMAXPROCS, s.NumCPU = drawProcs(seed)
	s.MeanLatency = time.Duration(100+runRand(seed, "run/net").IntN(2000)) * time.Microsecond
	r := runRand(seed, "run/disk")
	s.DiskOrdered = r.IntN(2) == 0
	s.SyncLatency = time.Duration(r.IntN(2000)) * time.Microsecond
	s.EIOLatency = time.Duration(math.Pow(1000, r.Float64()) * float64(time.Millisecond))
	s.RestartDelay = time.Duration(10+runRand(seed, "run/restart").IntN(2000)) * time.Millisecond
	s.SelfCrashRestart = time.Duration(10+runRand(seed, "run/restart-after-self-crash").IntN(2000)) * time.Millisecond
	return s
}

// FaultState is one enabled fault's state in a run: on or off (the
// swarm), and its settings.
type FaultState struct {
	Name    string
	On      bool
	Summary string // its Summary, when on
}

// FaultsLine is the report's line of the run's faults: the ones on, with
// their settings, then how many are off ("12 off").
func (r Result) FaultsLine() string { return faultsLine(r.Faults) }

// faultsReport is the report's faults line for r: faultsLine, and,
// when the test's own code powered hosts off, that it did, since their
// disks then lost what they hadn't made durable though no fault was on
// ([faults-line-says-test-power-off]).
func faultsReport(r Result) string {
	line := faultsLine(r.Faults)
	if len(r.downed) > 0 {
		line += "; the test itself powered off " + strings.Join(r.downed, ", ") + " (its disk kept only what was durable)"
	}
	return line
}

// faultsLine is the report's line of a run's faults: the ones on, with
// their settings, then how many are off ("12 off").
func faultsLine(fs []FaultState) string {
	var on []string
	off := 0
	for _, f := range fs {
		if f.On {
			on = append(on, f.Name+" ("+f.Summary+")")
		} else {
			off++
		}
	}
	slices.Sort(on)
	line := strings.Join(on, "; ")
	switch {
	case line == "" && off == 0:
		return "none"
	case line == "":
		return fmt.Sprintf("all %d off", off)
	case off > 0:
		return fmt.Sprintf("%s; %d off", line, off)
	}
	return line
}
