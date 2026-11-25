// Package clustersim runs a raftkv cluster under deterministic simulation,
// in the style of TigerBeetle's VOPR and FoundationDB's simulator.
//
// One seed fixes everything: the cluster's shape and fault rates (swarm
// testing, see Swarm), the workload, every packet delay and drop, every
// partition, crash and power loss, every election timeout. Oracles watch
// the run from inside (one leader per term, the same entry at every index,
// gapless applies, every raft assertion) and from outside (linearizability
// of the client history). After the faults stop, the cluster must converge.
//
// Run is a dstkit.RunFunc. Use it with dstkit.Sweep, Replay and
// CheckDeterminism, or through cmd/raftkv-sim.
//
// Verified:
//   - [passes] With no bugs enabled, the smoke band of seeds passes.
//   - [deterministic] The same seed produces the same fingerprint.
//   - [catches-planted-bugs] Each of raftkv's Bugs knobs is caught within a
//     small band of seeds.
//
// Children: Sim, Options, Swarm, workload, invariants
// Depends on: raftkv, sim, simfs, simnet, check, dstkit
package clustersim

import (
	"fmt"
	"hash/fnv"
	"runtime/debug"
	"slices"
	"time"

	"github.com/prince776/go-dst-kit"
	"github.com/prince776/go-dst-kit/check"
	"github.com/prince776/go-dst-kit/examples/raftkv"
	"github.com/prince776/go-dst-kit/sim"
	"github.com/prince776/go-dst-kit/simfs"
	"github.com/prince776/go-dst-kit/simnet"
	"go.etcd.io/raft/v3"
)

// Run simulates seed with the options Swarm derives from it, adjusted by
// tweak (which may be nil). It returns a dstkit.RunFunc.
func Run(tweak func(*Options)) dstkit.RunFunc {
	return func(seed uint64) dstkit.Outcome {
		o := DefaultOptions(seed)
		if tweak != nil {
			tweak(&o)
		}
		return New(seed, &o).Run()
	}
}

// DefaultOptions returns the options Swarm picks for seed.
func DefaultOptions(seed uint64) Options { return Swarm(sim.NewRand(seed).Fork()) }

type simNode struct {
	id          uint64
	fs          *simfs.FS
	rng         *sim.Rand    // raft's randomness for this node (all incarnations)
	node        *raftkv.Node // nil while crashed
	incarnation int
	tickPeriod  time.Duration
}

// Sim is one simulated universe.
type Sim struct {
	seed  uint64
	opts  Options
	loop  *sim.Loop
	rng   *sim.Rand // nemesis decisions
	net   *simnet.Net
	nodes []*simNode // 1-indexed
	peers []uint64

	inv *invariants
	wl  *workload
	cov check.Coverage

	liveness bool
	failure  error
	Logf     func(format string, args ...any) // optional, for -v

	// Ops counts the client operations, after Run.
	Ops OpStats
}

// New builds a simulation from a seed. If opts is nil, DefaultOptions(seed)
// is used.
func New(seed uint64, opts *Options) *Sim {
	master := sim.NewRand(seed)
	// Options get their own stream, so overriding an option (for example
	// enabling a bug) does not change the fault schedule or the workload.
	o := Swarm(master.Fork())
	if opts != nil {
		o = *opts
	}
	s := &Sim{seed: seed, opts: o, loop: sim.NewLoop()}
	s.rng = master.Fork()
	netRng, fsRng, raftRng, wlRng, tickRng := master.Fork(), master.Fork(), master.Fork(), master.Fork(), master.Fork()

	s.net = simnet.New(s.loop, netRng, o.Nodes, o.Net, s.deliver)
	s.nodes = make([]*simNode, o.Nodes+1)
	for i := 1; i <= o.Nodes; i++ {
		s.peers = append(s.peers, uint64(i))
	}
	for i := 1; i <= o.Nodes; i++ {
		fs := simfs.New(fsRng.Fork())
		fs.TornWriteProb = o.TornWriteProb
		fs.IOCrashProb = o.IOCrashProb
		fs.Ordered = o.OrderedDisk
		fs.OnCrashLoss = func(_ int, torn bool) {
			s.cover("fs.lost_unsynced_writes")
			if o.OrderedDisk {
				s.cover("fs.lost_unsynced_writes_ordered")
			}
			if torn {
				s.cover("fs.torn_write")
			}
		}
		skew := 1 + (tickRng.Float64()*2-1)*o.TickJitter
		s.nodes[i] = &simNode{
			id:         uint64(i),
			fs:         fs,
			rng:        raftRng.Fork(),
			tickPeriod: time.Duration(float64(o.TickInterval) * skew),
		}
	}
	s.inv = newInvariants()
	s.wl = newWorkload(s, wlRng)
	return s
}

func (s *Sim) Options() Options { return s.opts }

func (s *Sim) cover(site string) { s.cov.Hit(site) }

func (s *Sim) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf("%9.3fs "+format, append([]any{s.loop.Now().Seconds()}, args...)...)
	}
}

func (s *Sim) fail(err error) {
	if s.failure == nil {
		s.failure = fmt.Errorf("t=%v step=%d: %w", s.loop.Now(), s.loop.Steps(), err)
		s.logf("FAILURE: %v", err)
	}
}

// Run executes the simulation and checks it.
func (s *Sim) Run() dstkit.Outcome {
	for _, n := range s.nodes[1:] {
		s.start(n)
	}
	s.scheduleNemesis()
	s.wl.start()

	stop := func() bool { return s.failure != nil }
	s.loop.RunUntil(s.opts.SafetyDuration, stop)

	if s.failure == nil {
		s.enterLiveness()
		s.loop.RunUntil(s.opts.SafetyDuration+s.opts.LivenessDuration, stop)
	}
	if s.failure == nil {
		s.checkLiveness()
	}
	out := dstkit.Outcome{
		Seed:        s.seed,
		Fingerprint: s.loop.Fingerprint(),
		Checkpoints: s.loop.Checkpoints(),
		SimTime:     s.loop.Now(),
		Steps:       s.loop.Steps(),
	}
	// Linearizability is checked over the whole history at the end.
	if s.failure == nil {
		hist := s.wl.hist.Ops()
		r := check.Linearizable(check.KVModel(), hist, check.Options{})
		switch r.Verdict {
		case check.Violation:
			s.fail(fmt.Errorf("client history is not linearizable (key %q)", r.Partition))
			out.Detail = r.Explanation
		case check.Inconclusive:
			out.Inconclusive = true
			out.Detail = r.Explanation
		}
	}
	out.Coverage = s.cov
	out.Err = s.failure
	s.Ops = s.wl.stats
	return out
}

// ---- node lifecycle ----

type transport struct {
	s    *Sim
	from uint64
}

func (t transport) Send(to uint64, p []byte) {
	t.s.loop.TraceBytes("send", p)
	t.s.net.Send(t.from, to, p)
}

type observer struct{ s *Sim }

func (o observer) Applied(node, index, term uint64, data []byte) {
	h := fnv.New64a()
	h.Write(data)
	sum := h.Sum64()
	o.s.loop.Trace("apply", node, index, term, sum)
	if err := o.s.inv.applied(node, index, term, sum); err != nil {
		o.s.fail(err)
	}
}

func (o observer) Coverage(site string) { o.s.cover(site) }

func (s *Sim) nodeConfig(id uint64) raftkv.Config {
	o := s.opts
	return raftkv.Config{
		ID:             id,
		Peers:          s.peers,
		ElectionTick:   10,
		HeartbeatTick:  1,
		SnapshotEvery:  o.SnapshotEvery,
		CatchUpEntries: o.CatchUpEntries,
		MaxSizePerMsg:  o.MaxSizePerMsg,
		MaxInflight:    o.MaxInflight,
		PreVote:        o.PreVote,
		CheckQuorum:    o.CheckQuorum,
		Bugs:           o.Bugs,
	}
}

func (s *Sim) start(n *simNode) {
	n.incarnation++
	s.loop.Trace("start", n.id, uint64(n.incarnation))
	s.logf("node %d start (incarnation %d)", n.id, n.incarnation)
	id := n.id
	e := raftkv.Env{
		FS:        n.fs,
		Transport: transport{s: s, from: id},
		Rand:      n.rng,
		Reply:     func(r raftkv.Response) { s.wl.reply(id, r) },
		Observer:  observer{s},
		Logger:    &raftLogger{s: s, id: id},
	}
	var node *raftkv.Node
	s.guard(n, func() error {
		var err error
		node, err = raftkv.Open(s.nodeConfig(id), e)
		return err
	})
	if s.failure != nil || node == nil {
		return // failed, or lost power during recovery (node stays down)
	}
	n.node = node
	s.observe(n)
	inc := n.incarnation
	var tick func()
	tick = func() {
		if n.node == nil || n.incarnation != inc || s.failure != nil {
			return
		}
		s.loop.Trace("tick", n.id)
		s.guard(n, n.node.Tick)
		s.observe(n)
		s.loop.After(n.tickPeriod, tick)
	}
	s.loop.After(n.tickPeriod, tick)
}

func (s *Sim) crash(n *simNode) {
	s.loop.Trace("crash", n.id)
	s.logf("node %d CRASH", n.id)
	n.node = nil
	n.incarnation++
	n.fs.Crash()
	s.cover("nemesis.crash")
}

// guard runs node code, turning panics (raft and kv assertions) into
// simulation failures that carry the seed. An injected power loss is not a
// failure: the node just crashes, mid-operation.
func (s *Sim) guard(n *simNode, f func() error) {
	defer func() {
		if r := recover(); r != nil {
			if r == simfs.ErrPowerLoss {
				s.cover("nemesis.crash_during_io")
				s.crash(n)
				return
			}
			s.fail(fmt.Errorf("node %d panicked: %v\n%s", n.id, r, debug.Stack()))
		}
	}()
	if err := f(); err != nil {
		s.fail(fmt.Errorf("node %d: %w", n.id, err))
	}
}

func (s *Sim) observe(n *simNode) {
	if n.node == nil {
		return
	}
	st := n.node.Status()
	if st.RaftState == raft.StateLeader {
		first, err := s.inv.leader(st.GetTerm(), n.id)
		if err != nil {
			s.fail(err)
		}
		if first {
			s.cover("raft.leader_elected")
			s.logf("node %d is leader of term %d", n.id, st.GetTerm())
		}
	}
}

func (s *Sim) deliver(from, to uint64, p []byte) {
	n := s.nodes[to]
	if n.node == nil {
		return
	}
	s.loop.Trace("deliver", from, to)
	s.guard(n, func() error { return n.node.Receive(p) })
	s.observe(n)
}

// ---- nemesis ----

func (s *Sim) scheduleNemesis() {
	s.loop.After(s.opts.NemesisInterval, func() {
		if s.liveness || s.failure != nil {
			return
		}
		s.nemesis()
		s.scheduleNemesis()
	})
}

func (s *Sim) nemesis() {
	o := s.opts
	var up, down []*simNode
	for _, n := range s.nodes[1:] {
		if n.node != nil {
			up = append(up, n)
		} else {
			down = append(down, n)
		}
	}
	if len(down) > 0 && s.rng.Chance(o.RestartProb) {
		n := down[s.rng.Intn(len(down))]
		s.cover("nemesis.restart")
		s.start(n)
	}
	// Crash at most a minority at once, so the cluster can make progress
	// sometimes. (Safety must hold even with every node down; liveness
	// obviously cannot.)
	if len(up) > 0 && len(down) < (o.Nodes-1)/2 && s.rng.Chance(o.CrashProb) {
		s.crash(up[s.rng.Intn(len(up))])
	}
	if s.net.Partitioned() {
		if s.rng.Chance(o.HealProb) {
			s.loop.Trace("heal")
			s.logf("network heal")
			s.net.Heal()
		}
	} else if s.rng.Chance(o.PartitionProb) {
		perm := s.rng.Perm(o.Nodes)
		size := s.rng.Range(1, o.Nodes/2)
		var side []uint64
		for _, i := range perm[:size] {
			side = append(side, uint64(i+1))
		}
		slices.Sort(side)
		sym := !(o.Asymmetric && s.rng.Bool())
		s.loop.Trace("partition", side...)
		s.logf("network partition %v symmetric=%v", side, sym)
		s.net.Partition(side, sym)
		s.cover("nemesis.partition")
		if !sym {
			s.cover("nemesis.partition_asymmetric")
		}
	}
}

// enterLiveness turns faults off. From here the cluster must converge:
// TigerBeetle calls this "liveness mode".
func (s *Sim) enterLiveness() {
	s.liveness = true
	s.logf("=== liveness phase: healing network, restarting all nodes ===")
	s.net.Heal()
	s.net.Opts.LossProb = 0
	s.net.Opts.DupProb = 0
	for _, n := range s.nodes[1:] {
		n.fs.IOCrashProb = 0
	}
	for _, n := range s.nodes[1:] {
		if n.node == nil {
			s.start(n)
		}
	}
	s.wl.enterLiveness(s.loop.Now() + s.opts.LivenessDuration*2/3)
}

func (s *Sim) checkLiveness() {
	if s.wl.livenessOK == 0 {
		s.fail(fmt.Errorf("liveness: no client operation succeeded during %v of fault-free time", s.opts.LivenessDuration))
		return
	}
	var ref *simNode
	for _, n := range s.nodes[1:] {
		if n.node == nil {
			s.fail(fmt.Errorf("liveness: node %d is down", n.id))
			return
		}
		if ref == nil {
			ref = n
			continue
		}
		if n.node.Applied() != ref.node.Applied() {
			s.fail(fmt.Errorf("liveness: nodes did not converge: node %d applied=%d, node %d applied=%d",
				ref.id, ref.node.Applied(), n.id, n.node.Applied()))
			return
		}
		if n.node.StateDigest() != ref.node.StateDigest() {
			s.fail(fmt.Errorf("convergence: node %d and node %d applied the same index %d but have different state",
				ref.id, n.id, n.node.Applied()))
			return
		}
	}
}

// raftLogger routes raft's logs to the sim log; panics stay panics.
type raftLogger struct {
	s  *Sim
	id uint64
}

func (l *raftLogger) p(level, f string, v ...any) {
	if l.s.Logf != nil {
		l.s.logf("node %d raft %s: %s", l.id, level, fmt.Sprintf(f, v...))
	}
}
func (l *raftLogger) Debug(v ...any)              {}
func (l *raftLogger) Debugf(string, ...any)       {}
func (l *raftLogger) Info(v ...any)               { l.p("INFO", "%s", fmt.Sprint(v...)) }
func (l *raftLogger) Infof(f string, v ...any)    { l.p("INFO", f, v...) }
func (l *raftLogger) Warning(v ...any)            { l.p("WARN", "%s", fmt.Sprint(v...)) }
func (l *raftLogger) Warningf(f string, v ...any) { l.p("WARN", f, v...) }
func (l *raftLogger) Error(v ...any)              { l.p("ERROR", "%s", fmt.Sprint(v...)) }
func (l *raftLogger) Errorf(f string, v ...any)   { l.p("ERROR", f, v...) }
func (l *raftLogger) Fatal(v ...any)              { panic(fmt.Sprint(v...)) }
func (l *raftLogger) Fatalf(f string, v ...any)   { panic(fmt.Sprintf(f, v...)) }
func (l *raftLogger) Panic(v ...any)              { panic(fmt.Sprint(v...)) }
func (l *raftLogger) Panicf(f string, v ...any)   { panic(fmt.Sprintf(f, v...)) }
