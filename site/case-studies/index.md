# Case studies

To try the kit on real code, we adopted it on these codebases. Each
adoption took a real project and:

1. migrated it onto a World, mostly with `dstmigrate`;
2. enabled the faults its contract has to survive;
3. added workloads, and checks proven on planted bugs;
4. swept seeds, with plain sweeps and guided exploration.

Read the findings as strong candidates, not confirmed bugs. Each
replays from a seed, and several have a plain Go test against the
unmodified upstream code, but most haven't been reported upstream yet,
and a maintainer may judge some to be expected behaviour. Each fork
holds the evidence and the commands that replay each finding.

## The systems

| Project | What it is | Found |
|---|---|---|
| [hashicorp/raft](https://github.com/prince776/raft/tree/dst) ([case study](/case-studies/raft)) | Raft consensus (Consul, Nomad, Vault) | **15 bugs**, from a live majority that never elects a leader to a transient read error that makes a node forget a snapshot and vote away committed entries |
| [rosedb](https://github.com/prince776/rosedb/tree/dst) ([case study](/case-studies/rosedb)) | Bitcask key-value store and its WAL | **15 bugs**, most losing acknowledged data. The newest, 15, joins orphaned WAL chunks into one record that passes its checksums |
| [cockroachdb/pebble](https://github.com/prince776/pebble/tree/dst) ([case study](/case-studies/pebble)) | LSM storage engine (CockroachDB) | **38 findings**, three of them only by guided exploration |
| [hashicorp/memberlist](https://github.com/prince776/memberlist/tree/dst) ([case study](/case-studies/memberlist)) | gossip membership, SWIM and Lifeguard | **11 findings**, each with a test that fails upstream (not counted: a design limit, a doc gap, and 5 open issues reproduced). Guided exploration alone reached N6's creation path and the mechanism of issue #312 |
| [go-diskqueue](https://github.com/prince776/go-diskqueue) ([case study](/case-studies/go-diskqueue)) | NSQ's disk-backed queue | **5 bugs**, one known upstream and found unprompted |
| [wal-g](/case-studies/wal-g) | PostgreSQL backup, restore and retention tool | **14 findings** (F1 to F14; F2 in two parts), several losing acknowledged WAL or a backup: a retry acknowledges a segment whose rename was never durable, and a retention run deletes a backup that is uploading or was just marked permanent. The suite catches 11 of the 19 reachable bugs in a list of 36 known ones |
| [LLM-Tor](https://github.com/prince776/LLM-Tor) ([case study](/case-studies/llm-tor)) | a backend's payment and token flows | **10 findings**: double credits, lost updates, double charges |
| [tidwall/wal](/case-studies/tidwall-wal) | write-ahead log | **2 bugs**: `Open` fails after a torn last write, and new segment files are never made durable |
| [hashicorp/yamux](/case-studies/yamux) | stream multiplexer | a cut-short stream read as a whole one; [worked example](/case-studies/yamux) |

## How a finding is recorded

Each finding has these fields:

| Field | What it says |
|---|---|
| **Bug** | what goes wrong, in the system's own terms |
| **Invariant** | the promise it breaks, as the check that caught it names it |
| **Faults and plants** | the faults enabled when found, and the planted bugs that show the check works |
| **Seeds to catch** | failing seeds out of seeds run, or runs to first failure |
| **Upstream status** | not reported, reported (with a link), known upstream, or fixed upstream |
| **Fix** | the candidate fix, behind a `dstbugs.Fix` switch, and the sweep it passes |

The [yamux worked example](/case-studies/yamux#the-finding-as-a-record)
uses it in full.

## A few of the bugs

**A cluster that can't elect a leader, ever** (raft). A voter partitioned
during a server replacement keeps a stale configuration and rejects the
only candidate that could win. Lose one more server and a live majority
stays leaderless for good. A partition like this is an everyday event on a
real network, and a disk that survives a crash keeps the stale
configuration exactly as the simulation's does. New: not reported
upstream; the symptom matches open issue
[#472](https://github.com/hashicorp/raft/issues/472).

**A snapshot index that goes backwards** (raft). A follower's snapshot
finished just after the leader installed a newer one, which set the
last-snapshot index back. Once that node became leader, it could never
build the append a follower needed, so it resent the same snapshot
forever: 27,593 times in one run. Two snapshots racing like this needs no
exotic fault at all — an `InstallSnapshot` arriving while a local snapshot
is being written is ordinary operation under the default fault mix. New:
not reported upstream.

**Every key lost by a Close racing a merge** (rosedb). When `Close` ran
during a merge, the merge installed an empty result. A plain race, found
with no fault injected: any shutdown during a merge on a real system hits
the same window. New: not reported upstream.

**A compaction that deletes its inputs** (pebble). One read error on a
range-key block made a compaction succeed with no output and delete its
inputs. A single EIO is what any disk, controller or cable can return on a
real system. New: not reported upstream; the code is unchanged on later
upstream commits.

**Durable writes built on an unsynced record** (pebble). A failed
MANIFEST sync stopped the process. The next process served the unsynced
record from the page cache, and acknowledged new durable writes on top
of it. A power loss then dropped the old writes but kept the new ones.
Every step is legal on real hardware: a failed fsync is an ordinary I/O
error, serving unsynced data from the page cache is what a kernel does,
and a power loss keeps only what was durable. Already known upstream:
described in 2022 as [#984](https://github.com/cockroachdb/pebble/issues/984)
and closed as stale.

**An ack for the wrong process** (memberlist). An ack meant for a
restarted node's previous process completes the new process's probe of
another node, so a dead node looks alive. A delayed UDP packet arriving
after a restart is ordinary network behaviour; the faults here are the
default mix's process kills and latency. New: not reported upstream.

## What the adoptions showed

- **The harness is half the work, and half the failures.** Several
  failures that looked like system bugs were checks promising too much,
  or harness states that can't happen. Classify a failure before fixing
  it ([Checks that mean something](/guides/checks)).
- **The hardest bugs need two faults at the right moment.** They needed
  a fault during recovery from another fault, such as a crash during a
  merge, then another crash during its recovery. Swarm testing and
  strikes exist for these.
- **Durability lives in directories.** A synced file in an unsynced
  directory can lose its name, and with it its data. This was the most
  common single bug across the storage systems.
- **Portability needs stricter faults.** Several bugs needed directory
  changes to survive a crash out of order, which POSIX allows and file
  systems without a journal do (`faults.StrictPOSIX()`).
- **Wide sweeps validate fixes.** One fix, correct for its bug, broke
  liveness elsewhere in about one seed in a thousand.
- **Guided exploration reaches what sweeps can't.** Two raft bugs (6.21
  and 6.22 in the fork's list) and memberlist's revival of a lost node
  needed forks from rare states.

## Measurements

These measurements from the adoptions are the evidence behind claims
that the guides make in general terms. Bug numbers such as "6.21" refer
to each fork's own list of findings. Each project's page says what holds
on v0.3.0, the first release.

### Guided exploration against plain sweeps

A head-to-head on v0.3.0 drove the raft fork's four recorded rare-bug
cells (6.14, 6.17, 6.21, 6.22) with guided exploration and with plain
sweeps, at the same budgets (8 first seeds × 1,000 runs each):

| Bug | Guided | Plain |
|---|---|---|
| 6.14, a stuck leadership transfer | found in 5 of 8 budgets | 5 of 8, on partly different seeds |
| 6.17, a log kept that conflicts with an installed snapshot | 2 of 8 | 1 of 8 |
| 6.21, a removed voter holding the only copy of its removal | 0 of 8 | 1 of 8 |
| 6.22, a transient read error making a node forget a snapshot | 0 of 8 | 0 of 8 |

The two arms are complementary, not redundant: plain reaches a bare
seed's bug-region earlier, and guided reaches other seeds' regions
through forks (two of its 6.14 catches were fork paths plain never
reached). Guided exploration's own finds in the adoptions — raft's 6.21
and 6.22, memberlist's revival of a lost node, pebble's F34, F37 and
F38 — are on each project's page.

### Shrinking

Shrinking keeps what matters and drops the rest: on a small system
needing one crash it took a failing run from 10 fault events to 1. On
large memberlist runs it kept the fault classes and removed next to
nothing — the failures there need most of what happens.

### Other observations the guides generalize

- **Over-strong checks.** In one round on raft, two of three new
  failures were checks promising more than raft does. "Every leader
  holds every committed entry" failed on a candidate that won while
  paused and lacked entries committed in a *later* term, while Leader
  Completeness covers only earlier terms. In another case, the harness
  itself lost a server for good and then promoted it, and raft was right
  to stall.
- **Sweeping wide.** On raft, a correct fix made a long-removed server
  campaign forever in about one seed in a thousand. A 300-seed sweep
  missed it.
- **Fix switches.** A raft fix whose switch condition read state through
  a lock changed every run, whether the fix was on or off.
- **Unwinding killed goroutines.** On pebble, a killed goroutine's
  `defer pool.Put(buf)` put half-written buffers back into a
  process-wide pool, and later seeds picked them up.
- **Workload features.** On go-diskqueue, lagging consumers hide one bug
  and expose another.
- **Migration size.** On upstream go-diskqueue (726 lines), `dstmigrate`
  rewrote the queue and its tests. It left the
  constructor's World, and two `sync/atomic` counters in the tests that
  `dstlint` then flagged. The upstream tests gave the same result before
  and after. yamux took one `dstmigrate` command and two hand edits.
- **Levels.** By [the migration guide's
  levels](/guides/migrating#how-hard-will-it-be):
  - L1: go-diskqueue.
  - L2: rosedb and hashicorp/raft.
  - L3: `examples/systems/payments` and `examples/systems/hsm`.
  - L4: cockroachdb/pebble and hashicorp/memberlist.
