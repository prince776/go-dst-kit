# Case study: hashicorp/raft

hashicorp/raft is the Raft consensus library under Consul, Nomad and
Vault. A cluster elects a leader, replicates a log of commands to a
majority before they commit, applies them to a state machine, takes
snapshots and compacts the log, and changes its membership one server at
a time. Its fault model is crash-recovery with reliable storage: a
node's storage holds everything it acknowledged, or the node is gone for
good and is replaced through a membership change. Corruption, and a node
coming back empty under its old identity, are outside it. Inside that
model it promises one leader per term, that committed entries are never
lost, and that a cluster with a live majority elects a leader.

## 1. How it was put under simulation

**What moved onto the World.** `dstmigrate` did most of the rewrite (about
120 channel sites and 66 selects), and hand edits did the rest: which
World a constructor or helper uses, the notify helpers, and the bug
switches. A script reruns the whole migration from the base commit.

- `Config.World` and `NetworkTransportConfig.World`: nil means the real
  World. Public channel-typed APIs became `dst.Chan`.
- Raft ranges over maps while starting goroutines and sending, and Go
  randomizes map order. A small shim keeps Go's order in the real World,
  and in a simulation shuffles sorted keys from the World's randomness,
  so a run replays and the orders are still explored.
- Raft's own test suite passes on the real World.
  `TestRaft_ProtocolVersion_Upgrade_2_3` fails about 1 run in 20 on the
  unmigrated upstream code too.

**The cluster.** One to seven real raft nodes, each on its own simulated
host with its own disk, using raft's real `NetworkTransport` over the
simulated network's TCP-like streams. Each node keeps its log, term and
vote in a file-backed store whose contract the test states: durable on
return, a crash during a call keeps a prefix of its entries, and reads
see every completed call. Snapshots are on the simulated disk. Most
sweeps use raft's timeouts divided by 5, to fit more leader changes into
a 10 second fault phase. The gray sweeps use raft's own defaults, because on a fifth of the defaults a
round trip over a slow link outlasts an election timeout (some gray
seeds never elected a leader again). A run is a 10 second fault phase and
a 10 second recovery phase without faults.

**Faults.** Crash and restart with a random downtime; disk faults (torn
writes, power loss inside an I/O call, writes reaching the disk out of
order, EIO, full disks); partitions, symmetric and one way, with traffic
held and flowing after the heal; latency and connection resets; pauses
(a GC or VM stall); clock offsets and drift, and start times near day,
month and year boundaries; permanent loss of a machine with its disk (the
test is told and replaces it); and gray failure (slow and lossy links,
slow machines, slow disks).

**Workloads.** A key-value service on each node's state machine, with a
client in the leader's process issuing puts through the log and gets
through the log or by ReadIndex. A membership operator, like autopilot or
a person: it adds servers as non-voters, promotes them once caught up,
demotes and removes, replaces servers that were lost for good, sometimes
runs two changes at once, and never drops below three voters.
Leadership transfers, and manual outage recovery, were added later.

**Checks.**

| Check | When | What it catches |
|---|---|---|
| at most one leader per term | after every step | split brain |
| only voters are elected | after every step | non-voters leading |
| terms never go back | after every step | a node's term lowered |
| the cluster recovers | at the end: a leader, and a probe write committing, within 5 s | lost liveness |
| the clients' history is linearizable | at the end | stale reads, lost or reordered writes |
| acknowledged writes survive | at the end, on members of the final configuration | durability |
| the nodes applied the same sequence | at the end | divergent logs, double applies |
| the members agree on the configuration | at the end | divergent membership |
| membership changes are linearizable | at the end | lost or reordered changes |
| every member catches up | after the faults | a follower that stops advancing |
| leaders hold every committed entry (earlier terms) | after every step | a leader missing committed entries |

**Planted bugs.** Each check is shown to fail on a bug meant for it.
Examples: `vote-twice` fails "at most one leader per term",
`skip-prev-log-term` fails "the nodes applied the same sequence",
`readindex-without-barrier` (a naive ReadIndex) and `accept-stale-leader`
fail the linearizability check, a store that skips fsync fails
"acknowledged writes survive", `vote-ignores-log` fails "leaders hold
every committed entry", `nonvoter-can-lead` fails "only voters are
elected", and `transfer-flag-sticks` fails "the cluster recovers".
Section 3 has their measured rates on v0.3.0.

`quorum-off-by-one` (an upstream bug: even configurations commit on half
their voters) is invisible inside raft's model, because a commit quorum
of N/2 still intersects every election quorum. It loses writes only if a
node forgets what it acknowledged, and a scripted test with amnesia shows
that. One planted bug, `config-change-before-noop`, was never found, by
plain sweeps, guided exploration or signals built from its preconditions:
it needs an interleaving of term changes and membership changes that
the workloads rarely make. (`commit-previous-term`, Raft's Figure 8, was
in the same position until v0.3.0 caught it — see section 3.)

## 2. What it found

15 findings. Each is in the fork with its trace. 14 have a candidate fix
behind a `dstbugs` switch (6.3 is a question for upstream), and with every
fix on, a 1,000-seed plain hunt is clean. Nothing has been posted
upstream. Findings 6.1 and 6.19 to 6.23 have drafts, and 6.20 to 6.23
each have a test on upstream's own helpers, with no simulation, that
fails on upstream `main` and passes with the fix.

Measured on upstream hashicorp/raft @ `dd4346d` with go-dst-kit v0.3.0.
"Fault profile" names what a finding needs to show: **default** (the
ordinary sweeps' faults), **writeback** (power-loss effects on the disk:
torn writes, holes, lost unsynced data), or **strict POSIX**
(`disk.fsync-strict`, `disk.torn-bytes` — what POSIX allows and a default
Linux file system does not do). "How often" is the v0.3.0 rate; the
scripted reproducers and phase3 cells are described in section 3.

| # | Bug | Caught by | Fault profile | How often (v0.3.0) | Upstream status |
|---|---|---|---|---|---|
| 6.1 | A lagging voter's stale configuration rejects the only candidate that could win: a live majority, no leader ever | the cluster recovers | default (one partition, one server replaced, one server lost for good) | scripted reproducer: 20 of 20 seeds stall, 20 of 20 recover with the fix | not reported. The symptom matches open issue [#472](https://github.com/hashicorp/raft/issues/472) |
| 6.2 | A crash inside `BootstrapCluster` leaves a node that can never lead (it saved the term, then crashed before the configuration entry) | the cluster recovers | writeback (a crash in the one-write window, widened by a slow disk) | scripted reproducer, both directions | not reported |
| 6.3 | A demoted leader shuts down (with `ShutdownOnRemove`, the default), while a demoted follower does not | | | a question, not a bug | not reported |
| 6.11 | A follower mishandles its own snapshot boundary: a livelock, then a panic (`log not found`) | a panic in the sweep | default | seed 199 of the membership sweep (1 of 300); the scripted reproducer fails on upstream both ways | overlaps open issue [#697](https://github.com/hashicorp/raft/issues/697) |
| 6.12 | An unreadable newest snapshot makes startup panic | a panic at start | writeback (EIO reading a snapshot) | scripted reproducer: upstream panics, the fix errors instead | not reported |
| 6.13 | A heartbeat handled on the transport's goroutine sets the term back, on disk too | terms never go back | default | 5 of 200 phase3 seeds (stopped at the 5-failure limit), first seed 9 | already open: [#695](https://github.com/hashicorp/raft/issues/695) |
| 6.14 | A transfer goroutine stuck on a send: the re-elected leader refuses every write | the cluster recovers | default (leadership transfers) | not found at 300 seeds; found 2 of 3,000 (first seed 2063) and by guided exploration at the recorded budget | already open: [#696](https://github.com/hashicorp/raft/issues/696) |
| 6.16 | A rejected pipelined append deadlocks replication to that follower for good | every member catches up | writeback (a failed fsync on a follower) | scripted reproducer: 5 of 5 stall upstream, 0 with the fix; 6 of 125 phase3 seeds (5-failure limit), first seed 28 | the root cause of open issue [#612](https://github.com/hashicorp/raft/issues/612) |
| 6.17 | `InstallSnapshot` keeps a log that conflicts with the snapshot (Figure 13, rule 7) | the logs match | default | not found at 300 seeds or at the recorded guided budget on v0.3.0; the interleaving is rarer than those budgets | already open: [#697](https://github.com/hashicorp/raft/issues/697) |
| 6.18 | A leader keeps a configuration its log never got, after a failed log write | the members agree on the configuration | writeback (an fsync EIO while demoting a server) | scripted reproducer, both directions | not reported |
| 6.19 | A snapshot's files can vanish in a power loss: the snapshot directory is never synced | start failure, every member catches up, the cluster recovers | strict POSIX (a missing directory fsync, hidden by the default disk) | not found at 300 seeds by default; 5 of 125 under `faults.StrictPOSIX()` (bug-free control 0 of 300) | already open: [#744](https://github.com/hashicorp/raft/issues/744), with a pull request ([#745](https://github.com/hashicorp/raft/pull/745)) |
| 6.20 | A failed append after a log truncation leaves the follower's last index naming deleted entries: a panic | a panic (`log not found`) | writeback (kills and an fsync EIO) | scripted reproducer, both directions | a 2016 TODO in the code; not reported |
| 6.21 | A voter that a pending change removes holds the only copy of it and will not run: no leader, ever | the cluster recovers | default (a server added then removed, the leader lost for good) | guided only: not found in 1,000 guided runs on v0.3.0; the scripted reproducer fails on upstream both ways | not reported. Relates to open issue [#635](https://github.com/hashicorp/raft/issues/635) |
| 6.22 | A transient read error on a snapshot's metadata makes raft forget the snapshot: an empty node votes away committed entries | leaders hold every committed entry | writeback (an EIO on a snapshot's `meta.json` after a compaction) | guided only: not found in 1,000 guided runs on v0.3.0; the scripted reproducer fails on upstream both ways | not reported |
| 6.23 | A follower's snapshot index goes backwards. As leader it resends one snapshot forever | every member catches up | default (an `InstallSnapshot` landing while a local snapshot is written) | found by a plain seed with the other fixes on; the scripted reproducer fails on upstream both ways | not reported |

### Notable findings

**A live majority that can never elect a leader (6.1).** Voters are A, B
and C, with A leading. C is cut off. Meanwhile A replaces B with D the
usual way: add D as a non-voter, promote it once caught up, then remove B.
C misses all of it. A is then lost for good. C and D are two of the three
voters {A, C, D}, and D can only win with C's vote. C is reconnected, but
its latest configuration is still {A, B, C}, without D. D, the most up to
date, asks C for a pre-vote. C rejects it ("node is not a voter": D is not
one in C's stale configuration). C campaigns in its own configuration,
where B rejects it because B's log is longer. Nobody can win, ever. Plain
Raft has no such rule: C would grant D its vote because D's log is ahead.
The rule came with a 2022 change to stop nodes that missed a
configuration change from disrupting elections. The candidate fix applies
the membership checks only when the candidate's log is not ahead of the
receiver's, and keeps that protection. It sits on a branch based on
upstream `main`, with two tests in raft's own style: the stall
reproduces without the fix and is gone with it.

**A snapshot index that goes backwards (6.23).** `takeSnapshot` sets the
last snapshot to the one it just wrote, unconditionally. On a follower, an
`InstallSnapshot` from the leader can land while a local snapshot is being
written. The leader's snapshot (up to index 18) is installed and the log
is compacted through 18. Then the local snapshot (index 15) finishes and
sets the last snapshot back to 15. When this node becomes leader, a
follower needing entry 18 cannot get it: the node finds no entry 18 and
its last snapshot is not 18, so it sends snapshot 18, the follower
installs it and asks for 19, and it goes around for good. In one run it
reconnected 27,593 times. Found by a plain seed, 13725. The fix is that a
completed snapshot only moves the last snapshot forward. The fix's first
version read the last snapshot inside its condition, which takes a lock,
which is a scheduling point, so the fix-off run changed and the seed
passed without the fix. The fix switch is tested first now.

**Found only by guided exploration (6.21, 6.22).** 6.21: the leader adds
n5 as a voter and then removes it. The removal reaches n5 alone, and then
the leader is lost for good. n5 has the longest log, but its latest
configuration excludes it, so it will not campaign. The others cannot win
without its vote. 6.22: n0 takes a snapshot and compacts its log through
79. On its next restart, reading the snapshot's `meta.json` fails with
EIO, and raft skips it as if it did not exist. n0 starts as an empty
node with only its term, votes for n1, which lacks committed entries
76 to 79, and n1 leads without them. 6.21 came from a fork at an abstract
state of the cluster, and 6.22 from a chain of forks with fault strikes
(a kill and a crash just after two forks). Neither was hit in 300 plain
seeds. On bugs a plain sweep finds about once in 200 seeds, guided
exploration ties it, since half its runs are forks. See
[Guided exploration](/guides/guided-exploration).

**A correct fix that broke something else (6.21).** The first version of
the fix let any such voter campaign. That brought back the hazard that
upstream's rule guards against: a server removed long ago, which never
learned its removal committed, campaigned forever with rising terms and
deposed every leader (plain seed 898, with pre-vote off). The fix now
applies only with pre-vote on. A 300-seed sweep had missed the problem.
It appeared once in about 1,000 seeds, which is why fixes are validated
with wide sweeps.

## 3. Confirmation

Every known bug was run on go-dst-kit v0.3.0 at 300 seeds per cell on
unmodified upstream code with only the bug's switch set.

- **Every planted bug is caught, usually from the first seeds.**
  `vote-twice` fails on 77/65/141/125 seeds per 300 across the Crashes,
  Partitions, Everything and FourNodes cells; `vote-ignores-log` on
  80/52/112/56; `accept-stale-leader` on 6/28/23/10;
  `skip-prev-log-term` on 12/17/23/11; `readindex-without-barrier` on
  54/32/48/44. `quorum-off-by-one` is caught on every FourNodes seed
  (300 of 300).
- **Rare bugs stay rare.** `two-changes-in-flight` was caught 3 times in
  750 Membership seeds. The check that fired first, "every member
  catches up", can also fail without a bug, so each failing seed was
  replayed with the bug switched off: all three passed, so all three are
  real catches. Two of them tripped safety invariants ("at most one
  leader per term", "leaders hold every committed entry").
- **A first catch.** `commit-previous-term` (the leader counts an entry
  from an earlier term as committed, the Figure 8 case in the Raft
  paper) had never been caught by any sweep. It still isn't caught in
  the four fixed-membership cells (9,750 seeds), because the wrong
  commit only shows once a configuration change lets a later election
  overwrite it. One targeted Membership run caught it once in 300 seeds,
  and that seed passes with the bug off.
- **Two test fixes**, each cited to the code: the snapshot-store
  contract test now accepts a `Close` that was never acknowledged and
  retries read errors, and the bug-catching test's window went from 50
  to 100 seeds.
- **Under study:** one deterministic liveness failure with no planted
  bug (Crashes, seed 165).

## 4. How to replay

From the fork's checkout, with a `go.work` that points at a go-dst-kit
checkout. Go 1.25.

```sh
go test -run TestDST .                                       # every sweep
go test -run TestDSTMembership . -dst.seeds=200              # more seeds
go test -run '^TestDSTMembership$' . -dst.seed=6 -dst.v      # replay one seed, with the event log
DST_RAFT_LOG=1 go test -run ... -dst.seed=N .                # with raft's own log too
go test -tags dstbugs -run 'TestDSTChecksCatchBugs|TestDSTStaleConfigStall|TestBootstrapCrash|TestDSTMembershipGrayFixed' -v .
DSTBUG=vote-twice go test -tags dstbugs -run TestDSTPartitions .   # a planted bug
dstbench -seeds 100                                          # the benchmark
```

A fixed seed replays only on the code and kit it was found on, so the
fork's record gives the commands for the later findings as tests instead:
`TestRaft_FailedAppendAfterTruncationKeepsLastLogStored` (6.20) and
`TestRaft_RemovedVoterWithNewestLogLetsClusterElect` (6.21) are
regression tests on raft's own helpers that fail on upstream `main` with
the fix off. `TestDSTStaleConfigStall` shows 6.1 directly. A failing
path shrinks with `TestDSTPhase4Shrink`.
