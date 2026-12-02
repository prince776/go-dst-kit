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
