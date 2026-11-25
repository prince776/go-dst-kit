# The fault model

What `simfs` and `simnet` do to a component, and what they deliberately
don't. A simulator is only as strong as its fault model: a component that
passes against a kind fake has only appeared to handle failure.

## Disk (`simfs`)

The rule: **adversarial but legal.** `simfs` never does what a real disk
and page cache may not do, and it does everything they may do.

| It does | Detail |
|---|---|
| lose unsynced writes on a crash | each file keeps its synced contents plus a random in-order prefix of later writes and truncates |
| tear the first lost write | with `TornWriteProb`, a strict prefix of it survives |
| lose unsynced directory changes | creates, renames and removes survive only as a random prefix of the ones since the last `SyncDir` |
| lose power inside an I/O call | with `IOCrashProb`, `Write`, `Sync` or `SyncDir` panics with `ErrPowerLoss` before taking effect; the harness then calls `Crash` |
| invalidate open files | handles opened before a crash return `ErrStale` |

By default files are independent: one file's later write can survive
while another's earlier write is lost. POSIX allows that, and some real
setups do it (ext4 with `data=writeback`, XFS, many network filesystems).

With `Ordered` set, the disk writes back in issue order, like ext4's
default `data=ordered` journalling: a crash keeps one prefix of all unsynced
operations, across files and the directory, and only the first lost append
may be torn. Ordered outcomes are a subset of the default ones. A harness
should run both: the default finds code that relies on ordering POSIX
doesn't promise, and the ordered mode keeps the common real case from
being drowned out by rarer ones. `clustersim` picks one per seed.

`simfs` is checked against an independent model of each mode in both
directions: every crash outcome is legal, and every legal outcome happens
for some seed. A fake that never loses data would pass the first check and
fail the second.

**Not modelled (yet):** bit rot and latent sector errors, misdirected
writes, reordering of I/O calls still in flight (all calls are
synchronous), out-of-space and permission errors. Consensus protocols such
as Raft assume a disk that never lies, so turning on corruption would mostly
show that assumption; surviving it needs protocol-aware recovery, as
TigerBeetle does.

## Network (`simnet`)

| It does | Detail |
|---|---|
| delay | `MinLatency` plus an exponential tail with mean `MeanLatency` (capped) |
| reorder | a consequence of independent latencies |
| drop | each packet with `LossProb` |
| duplicate | each packet with `DupProb` |
| partition | symmetric or one-way (`Partition`, `Block`), including packets already in flight; `Heal` ends it |
| copy | payloads are copied on send, so nodes never share memory |

The network is datagram-like: no connections, no ordering, no
retransmission. Components that need them build them, as real protocols do.

**Not modelled:** bandwidth limits and congestion, message corruption (real
transports checksum), clock skew between nodes beyond what a harness adds
by ticking nodes at different rates (`clustersim` does).

## Time and scheduling

There is one virtual clock (`sim.Loop`). Events at the same instant run in
the order they were scheduled. Nothing runs in parallel. Per-node clock
skew is the harness's job (tick each node at its own period).
