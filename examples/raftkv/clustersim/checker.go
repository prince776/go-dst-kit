package clustersim

import "fmt"

// invariants are the protocol-aware oracles. They are checked from inside
// the cluster on every step, not only from the client's point of view
// (TigerBeetle's "inside out" testing). Client-visible correctness is
// checked separately, by linearizability over the history.
//
// Verified:
//   - [election-safety] Two different nodes reporting themselves leader of
//     the same term is reported as a violation.
//   - [state-machine-safety] Two nodes applying different entries (term or
//     data) at the same index is reported as a violation.
type invariants struct {
	leaders map[uint64]uint64 // term -> leader
	log     map[uint64]entryRec
}

type entryRec struct {
	term, sum, node uint64
}

func newInvariants() *invariants {
	return &invariants{leaders: map[uint64]uint64{}, log: map[uint64]entryRec{}}
}

// leader records that id is leader of term. It reports whether this is
// the first time term has a leader, or an error if term already had a
// different one.
func (c *invariants) leader(term, id uint64) (first bool, err error) {
	prev, ok := c.leaders[term]
	if !ok {
		c.leaders[term] = id
		return true, nil
	}
	if prev != id {
		return false, fmt.Errorf("election safety violated: term %d has two leaders: %d and %d", term, prev, id)
	}
	return false, nil
}

// applied records that node applied the entry (term, sum) at index.
func (c *invariants) applied(node, index, term, sum uint64) error {
	prev, ok := c.log[index]
	if !ok {
		c.log[index] = entryRec{term, sum, node}
		return nil
	}
	if prev.term != term || prev.sum != sum {
		return fmt.Errorf("state machine safety violated: index %d applied as (term %d, hash %x) on node %d but (term %d, hash %x) on node %d",
			index, prev.term, prev.sum, prev.node, term, sum, node)
	}
	return nil
}

// CoverageSites are behaviours a healthy sweep should reach. A site with a
// zero count after a sweep means the simulation never exercised it.
var CoverageSites = []string{
	"raft.leader_elected",
	"nemesis.crash",
	"nemesis.restart",
	"nemesis.crash_during_io",
	"nemesis.partition",
	"nemesis.partition_asymmetric",
	"fs.lost_unsynced_writes",
	"fs.lost_unsynced_writes_ordered",
	"fs.torn_write",
	"wal.torn_tail_truncated",
	"recover.from_wal",
	"recover.from_snapshot",
	"recover.commit_advanced_to_snapshot",
	"snapshot.created",
	"snapshot.sent",
	"snapshot.received",
	"snapshot.installed",
	"propose.dropped",
	"apply.duplicate_skipped",
	"client.ok",
	"client.timeout",
	"client.read_ok",
}
