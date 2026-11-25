// Package vopr runs the kv cluster under deterministic simulation, in the
// style of TigerBeetle's VOPR and FoundationDB's simulator: one seed fixes
// the cluster shape, the fault rates, the workload, every packet delay,
// every crash point and every election timeout.
package clustersim

import (
	"fmt"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/examples/raftkv"
	"github.com/prince776/go-dst-kit/sim"
	"github.com/prince776/go-dst-kit/simnet"
)

// Options is everything one simulation run is parameterised by. Swarm()
// derives it from the seed. Like TigerBeetle's options_swarm, it varies not
// just the random choices but the fault *rates*. Some seeds run with no
// partitions or no crashes at all, and that turns out to explore more
// behaviour than always-on uniform chaos (see "Swarm Testing", Groce et
// al. 2012).
type Options struct {
	Nodes   int
	Clients int
	Keys    int

	Net          simnet.Options
	TickInterval time.Duration
	TickJitter   float64 // per-node clock rate skew, e.g. 0.05 = ±5%

	// Nemesis: evaluated every NemesisInterval.
	NemesisInterval time.Duration
	CrashProb       float64
	RestartProb     float64
	PartitionProb   float64
	HealProb        float64
	Asymmetric      bool
	TornWriteProb   float64
	IOCrashProb     float64 // power loss inside a Write/Sync/SyncDir
	// OrderedDisk makes each node's disk write back in issue order (like
	// ext4 data=ordered) instead of each file independently (all POSIX
	// promises). Swarm picks it for about half the seeds, so both run.
	OrderedDisk bool

	SnapshotEvery  uint64
	CatchUpEntries uint64
	MaxSizePerMsg  uint64
	MaxInflight    int
	PreVote        bool
	CheckQuorum    bool

	ClientTimeout time.Duration
	ClientThink   time.Duration
	ReadRatio     float64

	SafetyDuration   time.Duration // faults on
	LivenessDuration time.Duration // faults off, must converge

	Bugs raftkv.Bugs
}

func Swarm(r *sim.Rand) Options {
	o := Options{
		Nodes:   []int{3, 3, 5}[r.Intn(3)],
		Clients: r.Range(1, 5),
		Keys:    r.Range(1, 4),
		Net: simnet.Options{
			MinLatency:  r.Duration(0, 5*time.Millisecond),
			MeanLatency: r.Duration(5*time.Millisecond, 60*time.Millisecond),
			LossProb:    pick(r, 0, float64(r.Range(1, 20))/100),
			DupProb:     pick(r, 0, float64(r.Range(1, 10))/100),
		},
		TickInterval: 10 * time.Millisecond,
		TickJitter:   float64(r.Range(0, 10)) / 100,

		NemesisInterval: 100 * time.Millisecond,
		CrashProb:       pick(r, 0, float64(r.Range(1, 30))/1000),
		RestartProb:     float64(r.Range(5, 50)) / 100,
		PartitionProb:   pick(r, 0, float64(r.Range(1, 30))/1000),
		HealProb:        float64(r.Range(2, 30)) / 100,
		Asymmetric:      r.Bool(),
		TornWriteProb:   float64(r.Range(0, 100)) / 100,

		SnapshotEvery:  uint64(pickInt(r, 0, r.Range(3, 60))),
		CatchUpEntries: uint64(r.Range(0, 20)),
		MaxSizePerMsg:  uint64(pickInt(r, 1<<20, r.Range(100, 4096))),
		MaxInflight:    r.Range(1, 64),
		PreVote:        r.Bool(),
		CheckQuorum:    r.Bool(),

		ClientTimeout: r.Duration(300*time.Millisecond, 3*time.Second),
		ClientThink:   r.Duration(0, 100*time.Millisecond),
		ReadRatio:     float64(r.Range(20, 70)) / 100,

		SafetyDuration:   r.Duration(10*time.Second, 60*time.Second),
		LivenessDuration: 30 * time.Second,
	}
	// New knobs are drawn last so that existing seeds keep their meaning.
	o.IOCrashProb = pick(r, 0, float64(r.Range(1, 20))/10000)
	o.OrderedDisk = r.Bool()
	return o
}

// pick returns a with probability 1/3, else b. Used to switch whole fault
// classes off for some seeds.
func pick(r *sim.Rand, a, b float64) float64 {
	if r.Intn(3) == 0 {
		return a
	}
	return b
}

func pickInt(r *sim.Rand, a, b int) int {
	if r.Intn(3) == 0 {
		return a
	}
	return b
}

func (o Options) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "nodes=%d clients=%d keys=%d\n", o.Nodes, o.Clients, o.Keys)
	fmt.Fprintf(&b, "net: latency=%v..~%v loss=%.2f dup=%.2f\n", o.Net.MinLatency, o.Net.MeanLatency, o.Net.LossProb, o.Net.DupProb)
	fmt.Fprintf(&b, "nemesis: crash=%.3f restart=%.2f partition=%.3f heal=%.2f asym=%v torn=%.2f iocrash=%.4f ordered=%v tickjitter=%.2f\n",
		o.CrashProb, o.RestartProb, o.PartitionProb, o.HealProb, o.Asymmetric, o.TornWriteProb, o.IOCrashProb, o.OrderedDisk, o.TickJitter)
	fmt.Fprintf(&b, "raft: snapEvery=%d catchup=%d maxMsg=%d inflight=%d prevote=%v checkquorum=%v\n",
		o.SnapshotEvery, o.CatchUpEntries, o.MaxSizePerMsg, o.MaxInflight, o.PreVote, o.CheckQuorum)
	fmt.Fprintf(&b, "workload: timeout=%v think=%v reads=%.2f safety=%v liveness=%v\n",
		o.ClientTimeout, o.ClientThink, o.ReadRatio, o.SafetyDuration, o.LivenessDuration)
	if o.Bugs != (raftkv.Bugs{}) {
		fmt.Fprintf(&b, "BUGS ENABLED: %+v\n", o.Bugs)
	}
	return b.String()
}

// ParseBugs parses a comma-separated list of bug names.
func ParseBugs(s string) (raftkv.Bugs, error) {
	var b raftkv.Bugs
	for _, name := range strings.Split(s, ",") {
		switch strings.TrimSpace(name) {
		case "":
		case "local-reads":
			b.LocalReads = true
		case "ack-before-commit":
			b.AckBeforeCommit = true
		case "no-fsync":
			b.NoFsync = true
		case "send-before-persist":
			b.SendBeforePersist = true
		default:
			return b, fmt.Errorf("unknown bug %q (want local-reads, ack-before-commit, no-fsync, send-before-persist)", name)
		}
	}
	return b, nil
}
