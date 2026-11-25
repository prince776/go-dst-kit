package raftkv

import (
	"testing"

	"github.com/prince776/go-dst-kit/sim"
	"github.com/prince776/go-dst-kit/simfs"
	pb "go.etcd.io/raft/v3/raftpb"
)

type nopTransport struct{}

func (nopTransport) Send(uint64, []byte) {}

func testConfig(id uint64) Config {
	return Config{ID: id, Peers: []uint64{1, 2, 3}, ElectionTick: 10, HeartbeatTick: 1,
		MaxSizePerMsg: 1 << 20, MaxInflight: 16}
}

func testEnv(fs *simfs.FS) Env {
	return Env{FS: fs, Transport: nopTransport{}, Rand: sim.NewRand(1)}
}

func ent(index, term uint64) *pb.Entry {
	return &pb.Entry{Index: &index, Term: &term, Type: pb.EntryNormal.Enum()}
}

func indexes(es []*pb.Entry) []uint64 {
	var out []uint64
	for _, e := range es {
		out = append(out, e.GetIndex())
	}
	return out
}

// Found by the simulator (seed 2891 of the prototype): after a follower
// installs a leader snapshot, the WAL holds old entries followed by entries
// above the snapshot, with a gap between. Replay assumed a contiguous log.
func TestLaw_ReplayRestartsAtGap(t *testing.T) {
	var es []*pb.Entry
	for i := uint64(1); i <= 5; i++ {
		es = appendEntry(es, ent(i, 1))
	}
	es = appendEntry(es, ent(9, 2)) // a snapshot at 8 was installed
	es = appendEntry(es, ent(10, 2))
	es = appendEntry(es, ent(10, 3)) // and a later overwrite at 10
	if got := indexes(es); len(got) != 2 || got[0] != 9 || got[1] != 10 || es[1].GetTerm() != 3 {
		t.Fatalf("replayed %v (term of last %d), want [9 10] with term 3", got, es[1].GetTerm())
	}
	// The ordinary overwrite rule still holds.
	var o []*pb.Entry
	for i := uint64(1); i <= 5; i++ {
		o = appendEntry(o, ent(i, 1))
	}
	o = appendEntry(o, ent(3, 2))
	if got := indexes(o); len(got) != 3 || o[2].GetTerm() != 2 {
		t.Fatalf("overwrite replayed %v", got)
	}
}

// A log that starts above the snapshot has a hole nothing can fill. Open
// must refuse it instead of starting raft on a broken log.
func TestLaw_RefusesLogHole(t *testing.T) {
	fs := simfs.New(sim.NewRand(1))
	w, _ := fs.Create(walName)
	w.Write(appendRecord(nil, recEntry, ent(5, 1)))
	if _, err := Open(testConfig(1), testEnv(fs)); err == nil {
		t.Fatal("Open accepted a WAL starting at index 5 with no snapshot")
	}
}

// Found by the simulator (seed 1547 of the prototype): a follower crashes
// after the leader's snapshot file is durable but before the commit-only
// HardState is. On restart the WAL's commit is below the snapshot, and raft
// refuses to start ("commit out of range").
func TestLaw_SnapshotIsACommitPoint(t *testing.T) {
	fs := simfs.New(sim.NewRand(1))
	snapIdx, snapTerm := uint64(10), uint64(2)
	snap := &pb.Snapshot{Metadata: &pb.SnapshotMetadata{Index: &snapIdx, Term: &snapTerm,
		ConfState: &pb.ConfState{Voters: []uint64{1, 2, 3}}}}
	if err := writeAtomic(fs, snapTmpName, snapName, appendRecord(nil, recSnapshot, snap), true); err != nil {
		t.Fatal(err)
	}
	term, vote, commit := uint64(2), uint64(1), uint64(7)
	w, _ := fs.Create(walName)
	w.Write(appendRecord(nil, recHardState, &pb.HardState{Term: &term, Vote: &vote, Commit: &commit}))
	w.Sync()
	fs.SyncDir()

	n, err := Open(testConfig(2), testEnv(fs))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := n.Status().GetCommit(); got != snapIdx {
		t.Fatalf("commit after recovery = %d, want the snapshot index %d", got, snapIdx)
	}
}

// Raft can commit one proposal twice (a duplicated or retried MsgProp).
// The session table makes applying it idempotent, and it survives a
// snapshot.
func TestLaw_ExactlyOnceApply(t *testing.T) {
	n := &Node{kv: map[string]string{}, sessions: map[uint64]uint64{}, pending: map[pendingKey]Request{}}
	put := func(seq uint64, v string) []byte {
		return encodeRequest(Request{Client: 1, Seq: seq, Op: OpPut, Key: "k", Value: v})
	}
	n.applyRequest(put(1, "old"))
	n.applyRequest(encodeRequest(Request{Client: 2, Seq: 1, Op: OpPut, Key: "k", Value: "new"}))
	n.applyRequest(put(1, "old")) // the duplicate
	if n.kv["k"] != "new" {
		t.Fatalf("a duplicate put reverted k to %q", n.kv["k"])
	}
	// The session table is part of the snapshot.
	m := &Node{}
	m.restoreKV(n.snapshotData())
	m.pending = map[pendingKey]Request{}
	m.applyRequest(put(1, "old"))
	if m.kv["k"] != "new" || m.sessions[1] != 1 || m.sessions[2] != 1 {
		t.Fatalf("after restoring a snapshot: kv=%v sessions=%v", m.kv, m.sessions)
	}
}
