# What it found

Each adoption migrated a real project onto a World (mostly with
`dstmigrate`), modelled the faults in its contract, added workloads and
checks proven on planted bugs, and swept seeds. Nothing is reported
upstream yet; the forks hold the evidence and replay commands.

## The systems

| Project | What it is | Found |
|---|---|---|
| [hashicorp/raft](https://github.com/prince776/raft/tree/dst) | Raft consensus (Consul, Nomad, Vault) | **15 bugs**, from a live majority that never elects a leader to a transient read error that makes a node forget a snapshot and vote away committed entries |
| [rosedb](https://github.com/prince776/rosedb/tree/dst) | Bitcask key-value store and its WAL | **11 bugs**, 7 not reported before, most losing acknowledged data |
| [cockroachdb/pebble](https://github.com/prince776/pebble/tree/dst) | LSM storage engine (CockroachDB) | **38 findings**; three only by guided exploration; 7 of 13 later upstream fixes found, against 0 at the start |
| [hashicorp/memberlist](https://github.com/prince776/memberlist/tree/dst) | gossip membership, SWIM and Lifeguard | **11 findings**, each with a test that fails upstream; two only by guided exploration |
| [go-diskqueue](https://github.com/prince776/go-diskqueue) | NSQ's disk-backed queue | **5 bugs**, one known upstream and found unprompted |
| [LLM-Tor](https://github.com/prince776/LLM-Tor) | a backend's payment and token flows | **10 findings**: double credits, lost updates, double charges |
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
finished just after the leader installed a newer one, setting the
last-snapshot index back. Once leader, that node could never build the
append a follower needed, so it resent the same snapshot forever: 27,593
times in one run.

**Every key lost by a Close racing a merge** (rosedb). The merge
installed an empty result.

**A compaction that deletes its inputs** (pebble). One read error on a
range-key block made a compaction succeed with no output and delete its
inputs.

**Durable writes built on an unsynced record** (pebble). A failed
MANIFEST sync stopped the process; the next one served the unsynced
record from the page cache and acknowledged new durable writes on top of
it. A power loss then dropped the old writes but kept the new. Upstream
described this in 2022 (#984) and closed it as stale.

**An ack for the wrong process** (memberlist). An ack meant for a
restarted node's previous process completes the new process's probe of
another node, so a dead node looks alive.

## What the adoptions taught

- **The harness is half the work, and half the bugs.** Several "system"
  failures were checks promising too much or impossible harness states.
  Classify before fixing ([Checks that mean something](/guides/checks)).
- **Two faults at the right moment.** The hardest bugs needed a fault
  during recovery from another, such as a crash during a merge, then
  another during its recovery. Swarm testing and strikes exist for these.
- **Durability lives in directories.** A synced file in an unsynced
  directory loses its name and data: the most common single bug across
  storage systems.
- **The disk you test on is kinder than the disk you'll get.** Several
  bugs needed directory changes landing out of order, which POSIX allows
  and XFS does under load.
- **Wide hunts validate fixes.** One fix, right for its bug, broke
  liveness elsewhere once in a thousand seeds.
- **Guided exploration reaches what sweeps can't.** Raft's 6.21 and 6.22
  and memberlist's revival of a lost node needed forks from rare states.

## The library got better too

Each adoption needed something the library lacked, and it's in the
library now: kills that keep the page cache, file locks, gray failure,
clock drift, disks that stall, several disks per host, out-of-order
directory changes, and the first-difference report for nondeterminism.

## Measurements

Evidence from these adoptions behind claims the guides make in general
terms.

### Guided exploration against plain sweeps

| Bugs | Result |
|---|---|
| memberlist, five common planted bugs (found in 10 to 200 seeds) | guided needed 1,197 runs to first finds, plain sweeps 906 |
| rosedb, the rarest planted bugs (under one in 1,000 seeds) | guided found them 1.8× to 17× sooner |
| raft 6.21 and 6.22; memberlist's revival of a node already detected as lost | found only by guided runs; memberlist's took two forks from a rare cluster state, where two 1,000-seed sweeps never reached it |

- **Strikes.** Most guided finds on raft and rosedb were strike forks;
  raft's 6.21 and memberlist's guided-only find were not.
- **Features that steered.** Progress quantities anchored most finds on
  raft and rosedb; the log message "failed to restore snapshot", as a
  marker, anchored two of raft's.
- **Features that didn't.** rosedb's first abstract state had 100
  values, every run reached them all, and it steered nothing; a few
  hundred found its rarest bugs. memberlist's "concurrent sync handlers"
  was capped at 128, every run hit the cap, and guidance did no better
  than plain; "most refusals at one node" kept climbing and gave 33% more
  refusals per run. A pebble near-miss marker was reached in 38 runs and
  never forked from: about 100 markers and thousands of interleaving
  pairs shared its class.
- **What it couldn't reach.** A pebble bug needs 8,192 records waiting
  in one log file, but the workload's largest memtable fills first; and
  it needs exactly 8,192 entries and a sync before the next write.
- **Controls.** memberlist's guided control (every bug off) found two
  checks promising more than the system, and one real mechanism.
- **Defaults.** A fresh share of 0.75 (raft, rosedb) helped bugs fresh
  seeds find and cost the ones only forks found; a strike share of 0.9
  lost on both, starving forks that need no fault; root budgets of 12
  and 16 lost to 8 across five small systems.

### Shrinking

| Run | Fault events | Steps |
|---|---|---|
| a small system needing one crash | 10 → 1 | 12,198 → 6,771 |
| raft bug 6.23 | 3 → 2 | unchanged |
| memberlist seed 292 | 249 → 113 | went *up* |
| rosedb finds | all needed | unchanged |

### Other lessons the guides generalize

- **Over-strong checks.** In one round on raft, two of three new
  failures were checks promising more than raft does: "every leader
  holds every committed entry" failed on a candidate that won while
  paused and lacked entries committed in a *later* term (Leader
  Completeness covers only earlier terms). Elsewhere the harness itself
  lost a server for good and then promoted it; raft was right to stall.
- **Hunting wide.** On raft, a correct fix made a long-removed server
  campaign forever in about one seed in a thousand; a 300-seed hunt
  missed it.
- **Fix switches.** A raft fix whose condition read state through a
  lock changed every run, fix on or off.
- **Unwinding killed goroutines.** On pebble, a killed goroutine's
  `defer pool.Put(buf)` put half-written buffers back into a
  process-wide pool, and later seeds picked them up.
- **Workload features.** On go-diskqueue, lagging consumers hide one bug
  and expose another.
- **Migration size.** On upstream go-diskqueue (726 lines), `dstmigrate`
  made 57 changes to the queue and 166 to its tests, leaving the
  constructor's World and two `sync/atomic` counters in the tests that
  `dstlint` then flagged; the upstream tests gave the same result before
  and after. yamux took one `dstmigrate` command and two hand edits.
- **Levels.** By [the migration guide's
  levels](/guides/migrating#how-hard-will-it-be): go-diskqueue is L1;
  rosedb and hashicorp/raft L2; `examples/systems/payments` and
  `examples/systems/hsm` L3; cockroachdb/pebble and hashicorp/memberlist
  L4.
