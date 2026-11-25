// Package raftkv is etcd's contrib/raftexample (a replicated key-value store on
// etcd-io/raft), rewritten so that it can run under deterministic simulation.
//
// What changed versus upstream raftexample, and why:
//
//   - raft.Node (which starts goroutines and uses channels internally) is
//     replaced by raft.RawNode, driven synchronously. The node never starts a
//     goroutine.
//   - The 100ms time.Ticker is gone. Whoever drives the node calls Tick().
//   - rafthttp is gone. Outbound messages go to platform.Transport; inbound ones
//     arrive through Receive().
//   - etcd's WAL and snapshotter (which use *os.File directly) are replaced
//     by a small WAL over platform.FS (see wal.go).
//   - Election jitter comes from platform.Rand instead of crypto/rand (this needs
//     a one-line patch to etcd raft, see third_party/raft-determinism.patch).
//   - Requests have identities, so writes are acknowledged after they commit
//     and reads go through the log, which makes them linearizable.
//     raftexample acknowledged PUTs before replication and served GETs from
//     local, possibly stale, memory. Both behaviours are kept as Bugs knobs
//     so the simulator can show what they break.
//
// The cluster-level laws (linearizable client history, one leader per
// term, the same entry at every index, convergence after faults) are
// checked by package clustersim over sweeps of seeds. The laws below are
// the fixes those sweeps forced, each pinned by a unit test.
//
// Verified:
//   - [exactly-once-apply] A request committed more than once (a duplicated
//     or retried proposal) changes the state once. The client session table
//     that ensures it is part of the snapshot.
//   - [snapshot-is-a-commit-point] On recovery, a durable snapshot raises the
//     commit index to at least its own index. This holds even when the WAL's
//     HardState lags behind it.
//   - [replay-restarts-at-gap] WAL replay restarts the log where entries jump
//     ahead, instead of treating the jump as contiguous. A jump means a leader
//     snapshot was installed between them.
//   - [refuses-log-hole] Open fails, instead of starting raft, when the
//     replayed log starts above the snapshot.
//
// Children: Node, Config, Env, Request, Response, Bugs
// Depends on: platform
package raftkv

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/prince776/go-dst-kit/platform"
	"go.etcd.io/raft/v3"
	pb "go.etcd.io/raft/v3/raftpb"
)

// Bugs re-enable known-unsafe behaviours. The simulator uses them to prove
// that its checkers catch real bugs. Everything is off in production.
type Bugs struct {
	// LocalReads serves GETs from local state without going through raft
	// (upstream raftexample behaviour). Stale reads are possible.
	LocalReads bool
	// AckBeforeCommit replies OK to a PUT as soon as it is proposed
	// (upstream raftexample httpapi behaviour: "Optimistic- no waiting for
	// ack from raft").
	AckBeforeCommit bool
	// NoFsync never calls File.Sync / SyncDir.
	NoFsync bool
	// SendBeforePersist sends raft messages before persisting the Ready,
	// which violates raft's contract.
	SendBeforePersist bool
}

type Config struct {
	ID    uint64
	Peers []uint64 // all voter IDs, including ID

	ElectionTick  int
	HeartbeatTick int
	// SnapshotEvery triggers a local snapshot and log compaction once this
	// many entries have been applied since the last one. 0 disables.
	SnapshotEvery uint64
	// CatchUpEntries are kept in the log after compaction so slow followers
	// can catch up without a snapshot.
	CatchUpEntries uint64
	MaxSizePerMsg  uint64
	MaxInflight    int
	PreVote        bool
	CheckQuorum    bool

	Bugs Bugs
}

// Observer receives events for test oracles. All methods are optional.
type Observer interface {
	// Applied is called for every committed entry this node applies.
	Applied(node, index, term uint64, data []byte)
	// Coverage counts interesting events ("sometimes" assertions).
	Coverage(site string)
}

type Env struct {
	FS        platform.FS
	Transport platform.Transport
	Rand      platform.Rand
	Reply     func(Response) // called for requests submitted to this node
	Logger    raft.Logger    // nil discards
	Observer  Observer       // nil ignores
}

type pendingKey struct{ client, seq uint64 }

type Node struct {
	cfg Config
	env Env

	rn      *raft.RawNode
	storage *raft.MemoryStorage
	wal     platform.File

	confState *pb.ConfState
	snapIndex uint64
	applied   uint64
	kv        map[string]string
	// sessions is the client session table (Raft dissertation §6.3): the
	// highest Seq applied per client. It is replicated state (it is in
	// snapshots). Without it, a proposal that reaches the leader twice
	// (a duplicated or retried MsgProp) is applied twice, and a stale PUT
	// can overwrite a newer one. The simulator found exactly that.
	sessions map[uint64]uint64
	pending  map[pendingKey]Request
}

// Open recovers the node from platform.FS, or bootstraps it if the disk is empty.
func Open(cfg Config, e Env) (*Node, error) {
	if e.Logger == nil {
		e.Logger = discardLogger{}
	}
	n := &Node{cfg: cfg, env: e, kv: map[string]string{},
		sessions: map[uint64]uint64{}, pending: map[pendingKey]Request{}}
	st, w, err := loadDisk(e.FS)
	if err != nil {
		return nil, fmt.Errorf("load disk: %w", err)
	}
	n.wal = w
	if st.tornAt > 0 {
		n.cover("wal.torn_tail_truncated")
	}
	n.storage = raft.NewMemoryStorage()
	if st.snap != nil {
		if err := n.storage.ApplySnapshot(st.snap); err != nil {
			return nil, err
		}
		n.restoreKV(st.snap.GetData())
		n.confState = st.snap.GetMetadata().GetConfState()
		n.snapIndex = st.snap.GetMetadata().GetIndex()
		n.applied = n.snapIndex
		n.cover("recover.from_snapshot")
	}
	ents := st.entries
	if len(ents) > 0 && ents[0].GetIndex() <= n.snapIndex {
		i, _ := slices.BinarySearchFunc(ents, n.snapIndex+1, func(e *pb.Entry, idx uint64) int {
			return cmp.Compare(e.GetIndex(), idx)
		})
		ents = ents[i:]
	}
	if len(ents) > 0 && ents[0].GetIndex() > n.snapIndex+1 {
		return nil, fmt.Errorf("wal starts at index %d but snapshot only covers up to %d: log hole", ents[0].GetIndex(), n.snapIndex)
	}
	if err := n.storage.Append(ents); err != nil {
		return nil, err
	}
	// A snapshot only ever contains committed state, so a durable snapshot
	// is a durable commit point. The WAL's HardState can lag it: the
	// snapshot file is fsynced, but a commit-only HardState is not
	// (raft.MustSync is false for it), and there is always a crash window
	// between the two. Without this, raft panics on restart with "commit
	// out of range". Found by vopr seed 1547.
	if st.snap != nil && st.hs.GetCommit() < n.snapIndex {
		st.hs.Commit = new(n.snapIndex)
		n.cover("recover.commit_advanced_to_snapshot")
	}
	if err := n.storage.SetHardState(st.hs); err != nil {
		return nil, err
	}

	rc := &raft.Config{
		ID:                        cfg.ID,
		ElectionTick:              cfg.ElectionTick,
		HeartbeatTick:             cfg.HeartbeatTick,
		Storage:                   n.storage,
		Applied:                   n.applied,
		MaxSizePerMsg:             cfg.MaxSizePerMsg,
		MaxInflightMsgs:           cfg.MaxInflight,
		MaxUncommittedEntriesSize: 1 << 30,
		PreVote:                   cfg.PreVote,
		CheckQuorum:               cfg.CheckQuorum,
		Logger:                    e.Logger,
		Rand:                      e.Rand,
	}
	n.rn, err = raft.NewRawNode(rc)
	if err != nil {
		return nil, err
	}
	if st.fresh {
		peers := make([]raft.Peer, len(cfg.Peers))
		for i, id := range cfg.Peers {
			peers[i] = raft.Peer{ID: id}
		}
		if err := n.rn.Bootstrap(peers); err != nil {
			return nil, err
		}
	} else {
		n.cover("recover.from_wal")
	}
	return n, n.process()
}

// Tick advances raft's logical clock by one tick.
func (n *Node) Tick() error {
	n.rn.Tick()
	return n.process()
}

// Receive handles a payload from a peer.
func (n *Node) Receive(p []byte) error {
	m := &pb.Message{}
	if err := proto.Unmarshal(p, m); err != nil {
		return fmt.Errorf("bad message: %w", err)
	}
	// Errors here are expected (messages from unknown peers, local message
	// types, etc.); raft ignores them, so do we.
	_ = n.rn.Step(m)
	return n.process()
}

// Submit handles a client request. The response comes back via Env.Reply,
// possibly much later, or never (if leadership changes, the proposal can be
// silently lost; clients must time out).
func (n *Node) Submit(req Request) error {
	if req.Op == OpGet && n.cfg.Bugs.LocalReads {
		v, ok := n.kv[req.Key]
		n.reply(Response{Client: req.Client, Seq: req.Seq, OK: true, Value: v, Found: ok})
		return nil
	}
	if err := n.rn.Propose(encodeRequest(req)); err != nil {
		if errors.Is(err, raft.ErrProposalDropped) {
			n.cover("propose.dropped")
			n.reply(Response{Client: req.Client, Seq: req.Seq, Err: "proposal dropped"})
			return nil
		}
		return err
	}
	if req.Op == OpPut && n.cfg.Bugs.AckBeforeCommit {
		n.reply(Response{Client: req.Client, Seq: req.Seq, OK: true})
	} else {
		n.pending[pendingKey{req.Client, req.Seq}] = req
	}
	return n.process()
}

func (n *Node) Status() raft.BasicStatus { return n.rn.BasicStatus() }
func (n *Node) Applied() uint64          { return n.applied }

// StateDigest returns the replicated state, canonically encoded, for
// convergence checks.
func (n *Node) StateDigest() string { return string(n.snapshotData()) }

// process drains raft's Ready queue. This is raftexample's serveChannels loop
// body, minus the goroutines and channels.
func (n *Node) process() error {
	for n.rn.HasReady() {
		rd := n.rn.Ready()

		if n.cfg.Bugs.SendBeforePersist {
			n.send(rd.Messages)
		}
		// 1. Persist. Raft requires HardState and Entries to be durable
		// before messages are sent.
		if !raft.IsEmptySnap(rd.Snapshot) {
			if err := n.saveSnapshot(rd.Snapshot); err != nil {
				return err
			}
			n.cover("snapshot.received")
		}
		if err := n.appendWAL(rd.HardState, rd.Entries, rd.MustSync); err != nil {
			return err
		}
		// 2. Update the in-memory raft log.
		if !raft.IsEmptySnap(rd.Snapshot) {
			if err := n.storage.ApplySnapshot(rd.Snapshot); err != nil {
				return err
			}
			n.installSnapshot(rd.Snapshot)
		}
		if rd.HardState != nil {
			if err := n.storage.SetHardState(rd.HardState); err != nil {
				return err
			}
		}
		if err := n.storage.Append(rd.Entries); err != nil {
			return err
		}
		// 3. Send.
		if !n.cfg.Bugs.SendBeforePersist {
			n.send(rd.Messages)
		}
		// 4. Apply.
		if err := n.apply(rd.CommittedEntries); err != nil {
			return err
		}
		if err := n.maybeSnapshot(); err != nil {
			return err
		}
		n.rn.Advance(rd)
	}
	return nil
}

func (n *Node) send(msgs []*pb.Message) {
	for _, m := range msgs {
		if m.GetType() == pb.MsgSnap {
			// raftexample patched the ConfState here; with no membership
			// changes it is already correct.
			n.cover("snapshot.sent")
		}
		p, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
		if err != nil {
			panic(err)
		}
		n.env.Transport.Send(m.GetTo(), p)
		if m.GetType() == pb.MsgSnap {
			// Fire-and-forget transport: report success. If it was lost the
			// follower rejects the next append and raft retries.
			n.rn.ReportSnapshot(m.GetTo(), raft.SnapshotFinish)
		}
	}
}

func (n *Node) apply(ents []*pb.Entry) error {
	for _, e := range ents {
		idx := e.GetIndex()
		if idx <= n.applied {
			continue // already reflected in a snapshot
		}
		// TigerStyle-ish assertion: applies are gapless.
		if idx != n.applied+1 {
			panic(fmt.Sprintf("node %d: apply gap: applied=%d next=%d", n.cfg.ID, n.applied, idx))
		}
		if n.env.Observer != nil {
			n.env.Observer.Applied(n.cfg.ID, idx, e.GetTerm(), e.GetData())
		}
		switch e.GetType() {
		case pb.EntryConfChange:
			var cc pb.ConfChange
			if err := proto.Unmarshal(e.GetData(), &cc); err != nil {
				return err
			}
			n.confState = n.rn.ApplyConfChange(&cc)
		case pb.EntryNormal:
			if len(e.GetData()) > 0 {
				n.applyRequest(e.GetData())
			}
		}
		n.applied = idx
	}
	return nil
}

func (n *Node) applyRequest(data []byte) {
	req, err := decodeRequest(data)
	if err != nil {
		panic(fmt.Sprintf("node %d: undecodable entry: %v", n.cfg.ID, err))
	}
	resp := Response{Client: req.Client, Seq: req.Seq, OK: true}
	// Clients have one operation outstanding and increase Seq, so anything
	// at or below the session's last Seq is a duplicate. Skip it.
	if req.Seq <= n.sessions[req.Client] {
		n.cover("apply.duplicate_skipped")
		return
	}
	n.sessions[req.Client] = req.Seq
	switch req.Op {
	case OpPut:
		n.kv[req.Key] = req.Value
	case OpGet:
		resp.Value, resp.Found = n.kv[req.Key]
	}
	k := pendingKey{req.Client, req.Seq}
	if _, ok := n.pending[k]; ok {
		delete(n.pending, k)
		n.reply(resp)
	}
}

func (n *Node) reply(r Response) {
	if n.env.Reply != nil {
		n.env.Reply(r)
	}
}

func (n *Node) cover(site string) {
	if n.env.Observer != nil {
		n.env.Observer.Coverage(site)
	}
}

// ---- persistence ----

func (n *Node) appendWAL(hs *pb.HardState, ents []*pb.Entry, mustSync bool) error {
	if hs == nil && len(ents) == 0 {
		return nil
	}
	var buf []byte
	// Entries before HardState: a torn write must never leave a durable
	// commit index that points past the durable log.
	for _, e := range ents {
		buf = appendRecord(buf, recEntry, e)
	}
	if hs != nil {
		buf = appendRecord(buf, recHardState, hs)
	}
	if _, err := n.wal.Write(buf); err != nil {
		return err
	}
	if mustSync && !n.cfg.Bugs.NoFsync {
		return n.wal.Sync()
	}
	return nil
}

func (n *Node) saveSnapshot(s *pb.Snapshot) error {
	data := appendRecord(nil, recSnapshot, s)
	return writeAtomic(n.env.FS, snapTmpName, snapName, data, !n.cfg.Bugs.NoFsync)
}

// rewriteWAL replaces the WAL with one holding only the current hard state
// and the entries still in memory (after compaction).
func (n *Node) rewriteWAL() error {
	hs, _, err := n.storage.InitialState()
	if err != nil {
		return err
	}
	first, _ := n.storage.FirstIndex()
	last, _ := n.storage.LastIndex()
	var buf []byte
	if last >= first {
		ents, err := n.storage.Entries(first, last+1, ^uint64(0))
		if err != nil {
			return err
		}
		for _, e := range ents {
			buf = appendRecord(buf, recEntry, e)
		}
	}
	buf = appendRecord(buf, recHardState, hs)
	if err := n.wal.Close(); err != nil {
		return err
	}
	if err := writeAtomic(n.env.FS, walTmpName, walName, buf, !n.cfg.Bugs.NoFsync); err != nil {
		return err
	}
	n.wal, err = n.env.FS.OpenAppend(walName)
	return err
}

func (n *Node) installSnapshot(s *pb.Snapshot) {
	if s.GetMetadata().GetIndex() <= n.applied {
		panic(fmt.Sprintf("node %d: snapshot index %d <= applied %d", n.cfg.ID, s.GetMetadata().GetIndex(), n.applied))
	}
	n.restoreKV(s.GetData())
	n.confState = s.GetMetadata().GetConfState()
	n.snapIndex = s.GetMetadata().GetIndex()
	n.applied = n.snapIndex
	n.cover("snapshot.installed")
}

func (n *Node) maybeSnapshot() error {
	if n.cfg.SnapshotEvery == 0 || n.applied-n.snapIndex < n.cfg.SnapshotEvery {
		return nil
	}
	s, err := n.storage.CreateSnapshot(n.applied, n.confState, n.snapshotData())
	if err != nil {
		return err
	}
	if err := n.saveSnapshot(s); err != nil {
		return err
	}
	compact := uint64(1)
	if n.applied > n.cfg.CatchUpEntries {
		compact = n.applied - n.cfg.CatchUpEntries
	}
	if err := n.storage.Compact(compact); err != nil && !errors.Is(err, raft.ErrCompacted) {
		return err
	}
	n.snapIndex = n.applied
	n.cover("snapshot.created")
	return n.rewriteWAL()
}

// snapshotData encodes the replicated state canonically: kv pairs and the
// session table, both in sorted key order (never map order).
func (n *Node) snapshotData() []byte {
	buf := binary.AppendUvarint(nil, uint64(len(n.kv)))
	for _, k := range slices.Sorted(maps.Keys(n.kv)) {
		buf = appendString(buf, k)
		buf = appendString(buf, n.kv[k])
	}
	buf = binary.AppendUvarint(buf, uint64(len(n.sessions)))
	for _, c := range slices.Sorted(maps.Keys(n.sessions)) {
		buf = binary.AppendUvarint(buf, c)
		buf = binary.AppendUvarint(buf, n.sessions[c])
	}
	return buf
}

func (n *Node) restoreKV(b []byte) {
	n.kv = map[string]string{}
	n.sessions = map[uint64]uint64{}
	if len(b) == 0 {
		return
	}
	cnt, b := readUvarint(b)
	for range cnt {
		var k, v string
		k, b = readString(b)
		v, b = readString(b)
		n.kv[k] = v
	}
	cnt, b = readUvarint(b)
	for range cnt {
		var c, seq uint64
		c, b = readUvarint(b)
		seq, b = readUvarint(b)
		n.sessions[c] = seq
	}
}
