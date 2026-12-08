# Case study: hashicorp/memberlist

memberlist is the gossip library under Serf, Consul and Nomad. Nodes
find each other with `Join`, probe each other (SWIM, with Lifeguard's
adaptive timeouts), mark silent nodes suspect and then dead, spread
membership changes and user data by gossip, and run a periodic push-pull
state exchange. Its own docs promise little in writing ("eventually
consistent but converges quickly on average"). What Serf and Consul rely
on is stated in section 1 as properties a test can check. memberlist
keeps everything in memory, so there is no disk; the faults are all
about the network, time and processes.

## 1. How it was put under simulation

**What moved onto the World.** `dstmigrate` did the mechanical part and
hand edits did the rest. Together they cover about 14 goroutine sites,
the selects, timers and tickers, the clock reads, the locks, the random
draws, and `crypto/rand` for AES-GCM nonces (`dst.CryptoReader`).

- `Config.World` and `NetTransportConfig.World`: nil means the real
  World.
- The real `NetTransport` runs in the simulation, over the simulated
  TCP-like streams and UDP. It is what Nomad and most Serf users run,
  so its UDP and TCP handling is part of what is tested.
- The public `Transport` interface stays as it is.
- Nodes are named by IP literals (`10.0.0.1` and so on), so no DNS is
  touched.

**The contract, from its users' side.** Views converge once the network
is quiet. Events (`NotifyJoin` and `NotifyLeave`) alternate per name and
agree with `Members()`. A node that failed is marked dead by every live,
connected node within a bound. A live, reachable node is not declared
dead (inside the envelope Lifeguard targets). After `Leave`, others mark
the node left, not failed. `UpdateNode` reaches every node.
`SendReliable` claims "delivery is guaranteed if no error is returned".

memberlist alone does not re-merge a cluster after a partition that
outlasts suspicion plus `GossipToTheDeadTime`. Serf's reconnect loop does
that. So each simulated machine runs a small Serf-like agent: retry-join
at boot, a reconnect loop, and random `UpdateNode`, `Leave` and restart,
user broadcasts, user state, and `SendBestEffort` and `SendReliable`.
"Convergence" is a property of memberlist plus that agent.

**Configurations per seed.** Each seed draws a base (LAN, WAN or local),
a time scale (1, 1/2, 1/5 or 1/10, applied to every interval so the ratio
of fault length to protocol time changes), Lifeguard and SWIM settings,
protocol version (sometimes mixed across nodes), compression, encryption,
a label, small limits (`HandoffQueueDepth`, `UDPBufferSize`), and a
cluster of 1 to 9 nodes, sometimes 12 to 16.

**Faults.** Process crash and power loss, permanent loss of a node,
symmetric and one-way partitions, UDP loss and duplication, TCP resets,
latency, gray failure (slow and lossy links, slow machines), pauses of 10
ms to 2 s, a UDP-only blackhole, and a mass restart. Disk faults do not
apply. Strict accuracy checks apply only to seeds whose faults stay in
an envelope computed per seed.

**Checks.** The harness has 27 numbered checks. Some examples, named as
the tests name them:

| Check | What it requires |
|---|---|
| C1 | per observer and subject, (incarnation, state) only moves forward |
| C2 | a node that has not left never holds itself non-alive |
| C5 | convergence: within a bound after faults stop, every running node's view is exactly the running, not-left nodes, all alive, same incarnation and meta |
| C6 | completeness: a node lost for good is marked dead by every live node within a bound |
| C8 | accuracy inside the envelope: no live node is declared dead |
| C9 | events: `NotifyJoin` and `NotifyLeave` alternate per name and match `Members()` |
| C14 | `SendReliable` that returned nil to a target that stayed up arrives |
| C15 | a direct probe of X that `NotifyPingComplete` reports came from X (the ack payload names the responder) |

**Planted bugs.** Each check has a bug planted for it behind a `dstbugs`
switch, shown to make the check fail before any sweep counts as a
baseline. There are 32 plants, caught by the plant table
`TestDSTChecksCatchBugs`. Examples: `alive-equal-inc` (C1: an alive at
the same incarnation overrides suspect or dead), `ack-any-seq` (C15: an
ack for the previous sequence number is accepted), `confirm-stops-timer`
(C6), and `pushpull-revives-dead` (C19).

## 2. What it found

There are 11 findings: S1, S2, S3, S4, S6, S7, S10 and N4 to N7 (S2 and
S3 share a test). Each has a test that fails on upstream code, and a fix
behind a `dstbugs.Fix` switch. The default build keeps upstream's
behaviour. S6 is also open issue [#306](https://github.com/hashicorp/memberlist/issues/306),
so it appears in the second table
too. N2 and N3 are listed but not counted: N2 is a design limit with no
fix, and N3 is a doc gap shown by a baseline scenario, not a dedicated
test. The open issues below are counted separately.

Measured on upstream hashicorp/memberlist @ `5cd2c4b` with go-dst-kit
v0.3.0. memberlist keeps nothing on disk, so every finding's fault
profile is **default** — the network, time and process faults of the
ordinary sweeps; the strict-POSIX disk profiles do not apply.

| # | Bug | Test that fails upstream | Found by | Upstream status |
|---|---|---|---|---|
| S1 | `Node.State` is never maintained (a shadowed field): `Members()` and events say alive for left and dead nodes | `TestNodeStateInEvents`, every run | reading the code; check C21 in sweeps | not reported |
| S2, S3 | a refutation racing `UpdateNode` or `Leave` makes the update vanish, or `Leave` silently not leave | `TestRefutationRacesUpdateAndLeave`, 5 of 5 | reading the code; a scripted test | not reported |
| S4 | an ack for a restarted node's previous process completes its new process's probe of another node | `TestStaleAckAfterRestart`, 10 of 10 | plain sweep | not reported |
| S6 | `Members()` and `LocalNode()` return pointers memberlist later rewrites: a data race | `TestMembersRace`, under `-race` on the real World | the race detector | known upstream (issue [#306](https://github.com/hashicorp/memberlist/issues/306)) |
| S7 | `SendReliable` returns nil for messages the receiver drops, against "delivery is guaranteed" | `TestReliableLostAfterStall`, 10 of 10 | plain sweep | not reported |
| S10 | events after `Shutdown` run under the node lock, so a stopped `ChannelEventDelegate` reader leaves the lock held | `TestEventAfterShutdownWedgesNodeLock`, 10 of 10 | plain sweep | not reported |
| N4 | a reliable message to a node's old address reaches whoever holds that address now | `TestUserMessageToReusedAddress` | plain sweep, with nodes that move | not reported |
| N5 | a probe's TCP fallback can dial with no timeout, stalling the probe loop | `TestFallbackDialWithoutTimeout` | plain sweep, in the configurations of #149 | not reported (next to [#149](https://github.com/hashicorp/memberlist/issues/149)) |
| N6 | a meta no gossip packet holds: `UpdateNode` waits for good. Accepted at `Create`, every alive of the node spreads by push-pull alone, and never with push-pull off | `TestUpdateNodeMetaTooLargeForPacket`, 5 of 5; `TestN6CreatePath` | `UpdateNode`: plain. `Create`: **guided exploration only** | not reported |
| N7 | a `Join` or push-pull under way at `Shutdown` pushes the shut-down instance's stale state | `TestJoinInFlightAfterShutdown`, 5 of 5 | plain sweep, in a long hunt | not reported |
| N2 | incarnations are not persisted. With push-pull off, observers keep a restarted node's old metadata indefinitely | the join-flood seeds | plain sweep | not reported. A design limit, masked and counted |
| N3 | `GossipToTheDeadTime` helps only while a dead message is still queued | a baseline scenario | plain sweep | a doc gap, not reported |

**Open upstream issues the checks reproduce.** These were chosen before
the work from memberlist's open issues, and went in as targeted tests.

| Issue | What | Result |
|---|---|---|
| #132 | a `MergeDelegate`'s refusal leaves the joiner believing it joined | reproduced (check C16) |
| #149 | `ProbeTimeout` at or above `ProbeInterval` leaves the TCP fallback no time | reproduced (C17) |
| #217, #140 | `Join` after `Leave` on the same instance | reproduced (C20), with a contract proposed by the adoption |
| #306 | the data race in S6 | reproduced under `-race` |
| #312 | push-pull revives a gone node: a process that reaped it learns it alive from a third party | the mechanism, after a detection: found by **guided exploration only**. Its persistence ("for hours") was not seen |

Of the 11 open issues, 5 were reproduced, #312's mechanism was reached,
#75 is not a bug, #261 has been fixed upstream since, #229 did not
reproduce, #259 is out of reach of the hunt mix and #311 is reached but
does not fail (both below). The sweeps run blind, before the issues were
read, found none of the 11.

### Notable findings

**An ack for the wrong process (S4).** An ack carries only a sequence
number, and a process's sequence numbers start at 0. A pings B while B is
paused. A's process is killed and restarted. The new process pings C, a
host with no memberlist on it. B resumes and acks the old ping, number 1,
and A's `Ping` of C succeeds. A dead node looks alive for a probe
interval. On upstream it happens in 10 of 10 scripted seeds. A plain
combined sweep reaches it about once in 20 seeds. The candidate fix
(`fix-random-seq`) starts each process's sequence number at a random
value. Binding the ack to the probed node would be stronger, but it
changes the wire format.

**"Delivery is guaranteed if no error is returned" (S7).** `SendReliable`
returns once the bytes are buffered. The receiver has one read deadline,
`TCPTimeout`, counted from accept, and drops bytes that come later. So
after a stall, `SendReliable` returns nil and the message is lost, in 10
of 10 scripted seeds. The candidate fix (`fix-reliable-ack`) has the
receiver ack after `NotifyMsg` and the sender wait.

**A node revived after it was reaped (#312, guided only).** A node that
was declared dead and reaped is learned alive again from a third party's
push-pull. Two 1,000-seed plain hunts never reached it. Guided
exploration did: forks from rare abstract states of the cluster, two
deep, with no fault injected at the fork. A candidate fix, `fix-reaped-tombstone`, keeps a
reaped node's incarnation and refuses an alive at or below it. It is a
design change, so it is not on by default.

**A meta that fits no packet (N6).** Gossip skips a message larger than a
packet. With a meta near `MetaMaxSize` and a 512-byte `UDPBufferSize`,
`UpdateNode`'s alive is never broadcast, and `UpdateNode(0)` waits for
good. The creation path has the same hole: a meta accepted at `Create`
spreads by push-pull alone. A plain sweep found the `UpdateNode` case.
The `Create` case came out of the join flood, a workload that floods
the cluster with joins. Guided exploration found it by forking from a
progress level (the longest a process had held another node's current
process dead), with the count of refused push-pulls as a second progress
quantity. 200 plain seeds did not hit it.

**Not found.** Issue #259, handlers piling up under a join flood, needs
128 concurrent push-pull handlers. The hunt mix tops out near 24
(`TestDSTJoinFlood` reaches 128 and the refusal path; no node went
unresponsive). Issue #311 is reached (hunt seeds show a stale
death) but never fails the bound.

**Where guidance did not help.** Common planted bugs are not what
guidance is for: on five of them plain sweeps found every bug at least
as soon as guided exploration. A state measure capped at 128
saturated (most plain runs hit the cap) and steered nothing, and a
refusal count that kept climbing did steer.
See [Guided exploration](/guides/guided-exploration).

## 3. Confirmation

Every plant is still caught by the check meant for it on go-dst-kit
v0.3.0, and all 11 scripted reproducers pass in both directions (the bug
on upstream, gone with its fix). All the simulation sweeps pass at their
own seed counts, and no check or fault mix changed.

- **The plant table.** 30 of 32 plants land in their expected range, in
  rates and in the checks that catch them, usually at seed 1.
  `merge-ignores-dead-self` was 0 of 100 in the table, but 400 more seeds
  found it 4 times (C5 at seeds 146, 228 and 357, and C18 at 339), about
  1%: a weak plant that stays weak, not a lost catch.
  `join-counts-failures` is caught by its check (C16) on 7 of 20 seeds,
  and seed 11 fails by C5 instead, a check the plant does not name. The
  plant's own test is strict about that, so it reports it.
- **A scripted test can pass empty.** Seeds run in worker processes, so
  a scripted test that collected its outcomes in variables captured by
  the setup closure saw zeros. Four failed loudly, and three passed
  without testing anything because they had no count guard. They now
  report their outcomes with `Harness.Note`. See
  [Migrating](/guides/migrating).
- **Recorded-history regression controls don't carry over.** The fork
  pins a guided path or a hunt seed and asserts the run passes as built
  and fails with a harness switch that reverts a premise. Pins recorded
  on an earlier, unreleased version of the kit replay to different
  histories, and each test reports that the path no longer reaches its
  situation. The bugs are still covered by the plant table. Re-deriving
  the pins means rerunning the guided exploration and the join flood.
- **The combined sweep's seed window is 150 seeds.** Its first 50 seeds
  do not reach three required markers. The required markers are
  unchanged.
- **Two side failures, since classified.** Widening the
  `merge-ignores-dead-self` cell past its 100 seeds exposed seed 498:
  node 6 declared node 2 dead at 8.353 s with the bug off and every fix
  on, when node 2 had been healthy and reachable for the 900 ms before.
  It was a merge-born suspicion at an incarnation node 2's process had
  never announced — a check gap, not a system bug: C8 now excuses exactly
  that shape (any uncertainty refuses the excuse), and seed 498 passes.
  A second, seed 106 of a join-flood run with the fixes off, is a
  correlated false death of a live process from documented upstream
  behaviour (merge-fabricated suspicion, bounded retransmit, re-adoption
  after a reap); C8 does not excuse it, and it stays a known base failure
  of the fixes-off cell.

## 4. How to replay

From the fork's checkout, with `go.work` pointing at a go-dst-kit
checkout:

```sh
go test -run '^TestDST(Smoke|Crashes|Partitions|Network|Pauses|Gray|Everything)$' .   # the quick tier
go test -tags dstbugs -run '^(TestDSTChecksCatchBugs|TestStaleAckAfterRestart)$' .   # plants and S4
go test -run '^TestDSTGray$' -dst.seed=N -dst.v .                                     # replay one seed
DST_FULL=1 go test -run TestDSTFull .                                                 # every base and fault class, about 20 minutes
```

Upstream's own tests need `127.0.0.N` loopback aliases (`make subnet`,
or Docker). The fork's suite runs with `-tags dstbugs`.
