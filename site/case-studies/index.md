# What it found

Each of these adoptions took a real open-source project and:

1. migrated it onto a World, mostly with `dstmigrate`;
2. enabled the faults its contract has to survive;
3. added workloads, and checks proven on planted bugs;
4. swept seeds, with plain sweeps and guided exploration.

None of the findings has been reported upstream yet. Each fork holds the
evidence and the commands that replay each finding.

## The systems

| Project | What it is | Found |
|---|---|---|
| [hashicorp/raft](https://github.com/prince776/raft/tree/dst) ([case study](/case-studies/raft)) | Raft consensus (Consul, Nomad, Vault) | **15 bugs**, from a live majority that never elects a leader to a transient read error that makes a node forget a snapshot and vote away committed entries |
| [rosedb](https://github.com/prince776/rosedb/tree/dst) ([case study](/case-studies/rosedb)) | Bitcask key-value store and its WAL | **15 bugs**, most losing acknowledged data. Of the first 11, 7 were not reported before. The newest, 15, joins orphaned WAL chunks into one record that passes its checksums |
| [cockroachdb/pebble](https://github.com/prince776/pebble/tree/dst) ([case study](/case-studies/pebble)) | LSM storage engine (CockroachDB) | **38 findings**, three of them only by guided exploration. Of 13 items scored blind (later upstream fixes and open issues), the tests found 7, one in part |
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
stays leaderless for good.

**A snapshot index that goes backwards** (raft). A follower's snapshot
finished just after the leader installed a newer one, which set the
last-snapshot index back. Once that node became leader, it could never
build the append a follower needed, so it resent the same snapshot
forever: 27,593 times in one run.

**Every key lost by a Close racing a merge** (rosedb). When `Close` ran
during a merge, the merge installed an empty result.

**A compaction that deletes its inputs** (pebble). One read error on a
range-key block made a compaction succeed with no output and delete its
inputs.

**Durable writes built on an unsynced record** (pebble). A failed
MANIFEST sync stopped the process. The next process served the unsynced
record from the page cache, and acknowledged new durable writes on top
of it. A power loss then dropped the old writes but kept the new ones.
Upstream described this problem in 2022 (#984) and closed it as stale.

**An ack for the wrong process** (memberlist). An ack meant for a
restarted node's previous process completes the new process's probe of
another node, so a dead node looks alive.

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
to each fork's own list of findings. Some were taken on an earlier,
unreleased version of the kit, whose disk defaults differed, so seed
numbers from then do not replay today. Each project's page says what
holds now, except raft's, whose confirmation runs are not in yet.

### Guided exploration against plain sweeps

| Bugs | Result |
|---|---|
| memberlist, five common planted bugs (1-in-10 to 1-in-100 seeds) | guided needed 1,197 runs to first finds in all, plain sweeps 906 (summed over four first seeds each) |
| rosedb, the rarest planted bugs (plain sweeps needed thousands of seeds, or found none) | where guided exploration won, with strike forks, it found them 1.8× to 17× sooner; it found 8 of 12 cells within 2,000 runs, plain 6 |
| raft 6.21 and 6.22; memberlist's revival of a node already detected as lost | found only by guided runs; memberlist's took two forks from a rare cluster state, where two 1,000-seed sweeps never reached it |

- **Strikes.** Most guided finds on raft and rosedb came from strike
  forks. Raft's 6.21 and memberlist's guided-only find did not.
- **Features that steered.** Progress quantities and log markers
  anchored the fork finds on raft and rosedb: two of raft's four came
  after progress levels and two after log messages ("installing snapshot
  on", "failed to restore snapshot").
- **Features that didn't steer.** rosedb's first abstract state had 100
  values and every run reached them all, so it steered nothing. A
  version with a few hundred values found its rarest bugs. memberlist's
  "concurrent sync handlers" was capped at 128 and 118 of 200 plain
  runs hit the cap, so guidance did no better than plain sweeps. Its "most refusals
  at one node" kept climbing, and gave a third more refusals in all. A
  pebble near-miss marker was reached in 48 guided runs and never forked from,
  because about 100 markers and many one-run interleaving pairs shared
  its class.
- **What it couldn't reach.** One pebble bug needs 8,192 records waiting
  in one log file, but the workload's largest memtable fills first. It
  also needs exactly 8,192 entries and a sync before the next write.
- **Controls.** memberlist's guided control run, with every planted bug
  off, found two checks promising more than the system does, and one
  real mechanism.
- **Defaults.** A fresh share of 0.75 (on raft and rosedb) helped with
  bugs that fresh seeds find, but cost the ones only forks found. A
  strike share of 0.9 lost on both, because it starved forks that need
  no fault. Root budgets of 12 and 16 did worse than 8 across five small
  systems.

### Shrinking

| Run | Result |
|---|---|
| a small system needing one crash | fault events 10 → 1, steps 12,198 → 6,771 |
| memberlist seed 292 | kept 8 of its fault classes and dropped the rest, 144,455 → 144,451 steps: next to nothing |
| memberlist seed 982 | kept 9 classes, two of which memberlist never uses; 257,579 steps unchanged |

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
