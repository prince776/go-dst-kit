# What it found

The library was built by adopting it on real systems, one after another,
and fixing whatever each adoption needed. Each adoption migrated an
existing project onto a World (mostly with `dstmigrate`), modelled the
faults inside its contract, wrote workloads and checks (each shown to fail
on a bug planted for it), and swept seeds. Nothing has been reported
upstream yet; the forks hold the evidence and replay commands.

## The systems

| Project | What it is | Found |
|---|---|---|
| [hashicorp/raft](https://github.com/prince776/raft/tree/dst) | Raft consensus (Consul, Nomad, Vault) | **15 bugs**, from a live majority that can never elect a leader to a transient read error that makes a node forget a snapshot and vote away committed entries |
| [rosedb](https://github.com/prince776/rosedb/tree/dst) | Bitcask key-value store and its WAL | **11 bugs**, 7 not reported before, most losing acknowledged data |
| [cockroachdb/pebble](https://github.com/prince776/pebble/tree/dst) | LSM storage engine (CockroachDB) | **38 findings**; three reached only by guided exploration; 7 of 13 later upstream fixes found, against 0 at the start |
| [hashicorp/memberlist](https://github.com/prince776/memberlist/tree/dst) | gossip membership, SWIM and Lifeguard | **11 findings**, each with a test that fails upstream; two reached only by guided exploration |
| [go-diskqueue](https://github.com/prince776/go-diskqueue) | NSQ's disk-backed queue | **5 bugs**, one known upstream and found unprompted |
| [LLM-Tor](https://github.com/prince776/LLM-Tor) | a backend's payment and token flows | **10 findings**: double credits, lost updates, double charges |
| [hashicorp/yamux](/case-studies/yamux) | stream multiplexer | a cut-short stream read as a whole one; [worked example](/case-studies/yamux) |

## How a finding is recorded

Each finding in a case study is written up the same way, so a reader can
judge it and rerun it:

| Field | What it says |
|---|---|
| **Bug** | what goes wrong, in the system's own terms |
| **Invariant** | the promise it breaks, as the check that caught it names it |
| **Faults and plants** | the faults enabled when it was found, and the planted bugs that show the check catches what it should |
| **Seeds to catch** | how often a sweep finds it: failing seeds out of seeds run, or runs to first failure |
| **Upstream status** | not reported, reported (with a link), known upstream, or fixed upstream |
| **Fix** | the candidate fix, behind a `dstbugs.Fix` switch, and the sweep it passes |

The [yamux worked example](/case-studies/yamux#the-finding-as-a-record)
uses it in full. The adoptions' own write-ups, linked from the table
above, hold the evidence and replay commands for theirs.

## A few of the bugs

**A cluster that can't elect a leader, ever** (raft). A voter that was
partitioned during a server replacement keeps a stale configuration, and
rejects the only candidate that could win. With one more server lost, a
live majority of voters stays leaderless for good. Nothing exotic
happened: one partition, one routine replacement, one dead server.

**A snapshot index that goes backwards** (raft). A follower's own
snapshot finished just after the leader installed a newer one, and set
the last-snapshot index back. Once that follower became leader, it could
never build an append for a follower that needed the next entry, so it
resent the same snapshot, forever: 27,593 times in one run.

**Every key lost by a Close racing a merge** (rosedb). The merge
installed an empty result.

**A compaction that deletes its inputs** (pebble). One read error on a
range-key block made the compaction succeed with no output, then delete
all its inputs.

**Durable writes built on an unsynced record** (pebble). After a
failed MANIFEST sync stopped the process, the next process read the
unsynced record from the page cache, served it, and acknowledged new
durable writes on top of it. A power loss then dropped the old writes
and kept the new ones. Upstream described the sequence in 2022 (#984) and
closed it as stale.

**An ack for the wrong process** (memberlist). An ack meant for a
restarted node's previous process completes the new process's probe of
another node, so a dead node looks alive.

## What the adoptions taught

- **The harness is half the work, and half the bugs.** Several failures
  first blamed on the system were checks promising more than the system
  does, or a harness creating an impossible situation. Classify before
  fixing. See [Checks that mean something](/guides/checks).
- **Two faults at the right moment.** The hardest bugs needed a fault
  during recovery from a fault: a crash during a merge, then another
  during the merge's recovery; a kill, then a power loss. Swarm testing
  and strikes exist to reach these.
- **Durability lives in directories.** A synced file whose directory
  wasn't synced loses its name, and with it the data. This was the most
  common single bug across storage systems.
- **The disk you test on is kinder than the disk you'll get.** Several
  bugs showed only on a disk that keeps directory changes out of order,
  which POSIX allows and XFS does under load.
- **Wide hunts validate fixes.** A fix that was right for its bug broke
  liveness elsewhere, once in a thousand seeds.
- **Guided exploration reaches what sweeps can't.** Raft's 6.21 and 6.22
  and memberlist's revival of a lost node were found only by forking from
  rare states.

## The library got better too

Each adoption needed something the library lacked: kills that keep the
page cache, file locks, gray failure, clock drift, disks that stall,
several disks per host, directory changes out of order, the
first-difference report for nondeterminism. They're all in the library
now, because a real system needed them.
