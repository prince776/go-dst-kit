# Redesign verification: what each adopter can show

The components-and-faults redesign shifts every recorded seed once, so its
equivalence is statistical. This lists, per adopter, every planted bug, every
regression test whose fix can be switched off, and every find only guided
exploration made, with the command that measures each. The scripts in this
directory run them; `compare.py` checks a stage against the baseline.

```sh
verify/all.sh <go-dst-kit commit> <label> [job...]        # every job below, each under ~15 minutes
verify/<adopter>.sh <go-dst-kit commit> <label> [parts]   # results/<label>/<adopter>/summary.tsv
python3 verify/compare.py verify/results/baseline verify/results/<label>
```

Every script builds the adopter at a pinned commit (`lib.sh`, or
`REF_<ADOPTER>=` for a stage that had to update a harness) in a worktree of
its own, and points it at a worktree of the go-dst-kit commit with a
`go.work` that lives in the results directory (`GOWORK=`). Nothing is
written into an adopter's checkout. Where a harness needs a hook to be
driven, a file is added through `go test -overlay` (`overlay/`), never
committed to the adopter.

## The tools used

- `cmd/dstbench` (go-dst-kit): one sweep per (bug, test) with
  `-dst.keepgoing -dst.json`, the failure rate and its Wilson interval. Built
  once from this branch, so every stage uses the same tool.
- `dsttest.Plants` (go-dst-kit): adopters' `TestDSTPlants` (raft, pebble),
  run as pass/fail regressions.
- The adopters' own cell runners where they have one: raft's phase-3
  sweep and phase-4 guided runner, memberlist's `TestDSTCombined`, rosedb's
  `TestDSTChecksCatchBugs`, `TestDSTGuidedRates` and `TestDSTGuidedCompare`.
- Guided runs-to-find elsewhere: the sweep test with `-dst.explore=N
  -dst.first=R -dst.json`, the first failing record's index (`lib.sh`
  `explore`).

## What a measurement is

| Kind | Measured | Flagged by compare.py when |
|---|---|---|
| plant | failures in a fixed seed range (seeds 1..N), any failure counted; its no-bug baseline cell beside it | the new Wilson 95% interval is entirely below the baseline's |
| baseline | the same sweep with no bug | it failed no seed before and fails some now |
| regression | pass/fail; for pebble, the test with its fix on and off | the status changes |
| guided | runs to the first find, per first seed, within a budget | the mean (a miss counts as the budget) exceeds 2x the baseline's, or no root finds it where one did |
| perf | ns/op, steps/s | over 1.25x (for review: timing is noisy) |

## go-dst-kit examples/ (`examples.sh`)

Each example's `Bugs` struct (no dstbugs tag). `overlay/examples` adds
`TestVerifyPlant` to each package: the example's own options and harness
with the field named by `VERIFY_BUG` on, as `dsttest.Run`, so dstbench
gets every seed. 300 seeds each.

| Package | Plants (Bugs fields) | Options |
|---|---|---|
| wal | NoFsync, NoDirSync, NoTruncateTornTail, ChecksumDataOnly; NoRepairAfterError | `opts`; NoRepairAfterError under `diskErrors` (as TestWALDiskErrors) |
| dedupe | InMemorySeen, SeparateSeenFile | `opts` |
| gcounter | MergeSum, NoFsyncBeforeRename | `opts` |
| twophase | DecideAlone, SendBeforeLog, NoPrepareLog | `opts` |
| heartbeat | NoSeq, NoIncarnation, LearnsMembers | `opts()` |
| objstore | BlindRetry, TimeoutAsFailure, NoConditional | `opts()` |
| lease | ClockFromReply, NoStepDown, ServerForgets, NoDriftMargin, AbsoluteExpiry, NoFencing | `optsFor(realistic)`; NoDriftMargin `optsFor(exaggerated)` (as TestPlantedBugs) |
| workerpool | AddInWorker, ReturnOnError, CloseEarly | `opts` |
| blobfs | SwallowUploadError | `crashes`, 3s phases (as TestMarksSteer) |

```sh
VERIFY_BUG=NoFsync go test -overlay=<overlay.json> -run '^TestVerifyPlant$' ./wal -dst.seeds=300 -dst.keepgoing -dst.json=f   # what dstbench runs
```

Regressions (pass/fail, `go test -json ./...` in examples/): every test of
the module, among them TestPlantedBugs per example, TestWALDiskErrors
(NoRepairAfterError caught), TestAmbiguityBugsNeedFaultPoints (objstore),
TestClockBugsNeedSkew (lease), TestFSContract (blobfs NoDelimiter fails the
contract), TestHonoursFaults (IgnoreFaults caught).

Guided: blobfs TestMarksSteer asserts guided exploration (markers) finds
SwallowUploadError from 4 first seeds in fewer runs than sweeps; its
pass/fail is a regression row and its runs per first seed a guided row.

## raft (`raft.sh`; ~/projects/raft, branch dst)

Plants (16), switched by `DSTBUG` (raft's `setSwitches`), in the dstbugs
build: accept-stale-leader, apply-entry-twice, commit-previous-term,
compact-past-snapshot, config-change-before-noop, follower-ignores-commit,
forget-term-on-restart, lease-counts-nonvoters, nonvoter-can-lead,
quorum-off-by-one, readindex-without-barrier, skip-prev-log-term,
transfer-flag-sticks, two-changes-in-flight, vote-ignores-log, vote-twice.

Real bugs whose fix can be switched off (14, `DSTFIX`; DST.md section 6):
6.1 candidate-check-unless-ahead, 6.2 bootstrap-log-first, 6.11
snapshot-boundary-fix, 6.12 snapshot-fallback-needs-log, 6.13
heartbeat-on-main-thread, 6.14 transfer-send-stoppable, 6.16
pipeline-close-on-abort, 6.17 snapshot-install-rule7, 6.18
config-only-if-stored, 6.19 snapshot-dir-synced, 6.20
truncate-sets-last-log, 6.21 removed-voter-campaigns, 6.22
snapshot-read-error-fails, 6.23 snapshot-index-only-advances. (6.3 has no
fix: a question for upstream.)

Rates: all 30 through phase 3's combined sweep, `TestDSTPhase3Sweep`
(every fault class, the cluster's shape drawn per seed), as phase 3's
cells: a plant with every fix on; `fix-off:F` with every fix but F and
`strict-checks`. `overlay/raft` maps `VERIFY_CELL` to raft's own
`phase3Switches`. The baseline cell is every fix on.

```sh
VERIFY_CELL=vote-twice go test -tags dstbugs -overlay=<overlay.json> -run '^TestDSTPhase3Sweep$' . -dst.seeds=300 -dst.keepgoing -dst.json=f
```

Regressions (pass/fail; each test checks both directions itself, the bug
with its fix off and none with it on): TestDSTChecksCatchBugs,
TestDSTStaleConfigStall (6.1), TestDSTQuorumOffByOneScripted,
TestBootstrapCrash (6.2), TestSnapshotBoundaryScripted (6.11),
TestSnapshotFallbackGap (6.12), TestRemovedServerCampaigns (#524),
TestDSTManualRecovery, TestDSTCatchesEntryAppliedTwice,
TestFailedConfigWrite, TestDSTPlants (dsttest.Plants, 7 plants),
TestRaft_FailedAppendAfterTruncationKeepsLastLogStored (6.20),
TestRaft_RemovedVoterWithNewestLogLetsClusterElect (6.21),
TestRaft_LocalSnapshotDoesNotRewindInstalledOne (6.23),
TestFileSS_UnreadableMetaIsNotMissing (6.22), TestDSTLogStoreContract,
TestDSTSnapshotStoreContract, TestDSTCatchesUnsyncedStore,
TestDSTCatchesNaiveReadIndex. Left out: TestPipelineStall (6.16 on real
TCP in real time, about a minute; no simulation).

Guided-only finds (DST.md 10c): 6.21 (`fix-off:removed-voter-campaigns`,
an abstract-state fork from first seed 9001) and 6.22
(`fix-off:snapshot-read-error-fails`, a chain of strike forks with strike
share 0.9, from 9001). Both measured with phase 4's runner, guided arm,
stopping at the first failure, from first seeds 1, 5001, 9001, 13001
(the cells plain finds under 2% at the baseline get the same):

```sh
DST_PHASE4=1 DST_PHASE4_CELLS=fix-off:removed-voter-campaigns DST_PHASE4_GUIDED_ONLY=1 DST_PHASE4_STOP=1 \
  DST_PHASE4_RUNS=1000 DST_PHASE4_SEED=9001 go test -tags dstbugs -run '^TestDSTPhase4$' -v .
```

The recorded paths no longer reproduce (6.21's passes from go-dst-kit
52ee6cb on, DST.md 6.21): runs-to-find is the measure.

At the baseline (ae764e5) neither is found: 0 in 4 roots x 1000 each, and
6.21 also 0 in 4000 runs from root 1, with and without 53ebebf's restart
rule. Historically 6.21 was found once (run 742, root 1, in about 4000 runs
over four roots), 6.22 once (run 147, root 9001, strike 0.9). The era's
pair (raft 6b449d5, go-dst-kit abface0; hist-621.sh) doesn't find 6.21 at
root 1 in 1000 runs either, by any signal set, so it doesn't reproduce the
original run exactly. Recorded as "1 find in ~4000 runs historically, 0 in
8000 now: not significant"; both rest on their regression tests
(TestRaft_RemovedVoterWithNewestLogLetsClusterElect,
TestFileSS_UnreadableMetaIsNotMissing), which pass.

## rosedb and wal (`rosedb.sh`; ~/projects/rosedb and ~/projects/wal, branches dst and guided)

wal has no DST tests of its own: its switches (`segment-dir-sync`,
`truncate-torn-tail` fixes; `no-sync-on-rotate`, `buffer-until-sync`
plants; guided: `rotate-sync-deferred`) are exercised through rosedb.

Plants on dst (12), `TestDSTChecksCatchBugs/<plant>` (DST.md 15), each on
its own sweep, every other fix on, 100 seeds: skip-commit-sync,
index-without-batch-end, no-sync-on-rotate, buffer-until-sync,
db-sync-noop, stale-index-update, get-truncates, scan-skips-first,
merge-copies-stale, reopen-skips-active-segment, no-dir-lock, and
upstream's recovery with `truncate-torn-tail` off (`without-truncate-torn-tail`).
Baselines: TestDSTContractFixed, TestDSTCrashesFixed, TestDSTKillsFixed.

```sh
go test -tags dstbugs -v -run '^TestDSTChecksCatchBugs$/^(skip-commit-sync)$/' . -dst.seeds=100   # "caught on K of N seeds"
```

Guided testbed (branch guided, GUIDED.md): five chained plants
(install-last-not-idempotent, rotate-sync-deferred,
merged-next-segment-skipped, torn-first-chunk-kept,
merge-hint-unsynced-multiseg) and finding 12 with its fix off
(`unfix:merge-syncs-newer-writes`). All are under 2% plain (0-6 per 1000),
so each gets both a plain rate over 1000 seeds (TestDSTGuidedRates) and
guided runs-to-find from first seeds 1, 4001, 8001, budget 2000:

```sh
GUIDED_RATES=1 GUIDED_SEEDS=1000 GUIDED_PLANT=<plant> go test -tags dstbugs -run '^TestDSTGuidedRates$' -v .
GUIDED_ARM=guided GUIDED_PLANT=<plant> GUIDED_FIRST=1 GUIDED_BUDGET=2000 go test -tags dstbugs -run '^TestDSTGuidedCompare$' -v .
```

Regressions: dst, one test per finding (each fails upstream and passes with
its fix, checked inside): TestNewSegmentDirSync (12.1),
TestMergeOutputDurable (12.2), TestTornTailOpens (12.3),
TestIteratorDuringMerge (12.4), TestCloseDuringMerge (12.5),
TestBytesPerSync (12.6), TestUnfinishedMergeHint (12.7), and
TestKeyBufferAliasing (13.1). guided: the scripted chains, each passing
without its plant and failing with it: TestScriptedInstallInterrupted,
TestScriptedRotateSyncDeferred, TestScriptedNextSegment,
TestScriptedTornFirstChunk, TestScriptedHintUnsynced, and findings 12-14
(TestScriptedMergeSupersededUnsynced, TestScriptedDataDirSynced,
TestScriptedMergeInstallOrdered). Findings 8-11 have no dedicated test
(they rest on seeds, DST.md 12).

## memberlist (`memberlist.sh`; ~/projects/memberlist, branch dst)

`~/projects/memberlist-harness` is a worktree of the same repository on
branch dst-harness, at 3aaa75e: nothing more to measure. Pinned at
243971a (TestDSTShrink ported to `experimental/shrink`, where main moved
`dsttest.Shrink`). Measured in the dstbugs build only, as DST.md runs it
(the untagged test build is broken since 71efdd9).

Cells (DST.md 19-20), memberlist's own runner `TestDSTCombined` with
`DST_COMBINED_NOSTOP=1` (the whole budget, not the 5th failure):

- 26 plants, every fix on: alive-equal-inc, suspect-self, refute-no-bump,
  pushpull-skips-new, dead-as-left, confirm-stops-timer,
  pushpull-revives-dead, late-silent-suspicion, merge-ignores-dead-self,
  meta-truncated, reclaim-ignores-state, suspicion-early, false-deaths,
  join-on-suspect, merge-bumps-inc, pushpull-no-userstate, leave-stale-inc,
  update-stale-inc, reliable-acks-undelivered, ack-any-seq,
  join-counts-failures, merge-ignores-refusal, pushpull-handler-leaks,
  fallback-never, alive-delegate-ignored, keyring-keeps-removed;
- 9 real bugs with the fix off (`fix-off:F`: every fix plus `upstream-F`,
  the check strict): fix-random-seq (S4), fix-node-state (S1),
  fix-merge-refusal (#132), fix-fallback-deadline (N5, #149),
  fix-join-after-leave (#217), fix-retry-self-inc (S2/S3),
  fix-user-msg-target (N4), fix-meta-fits-packet (N6), fix-join-in-flight (N7);
- the no-bug cell `none` (the hunt's mix: one seed in 20 a large cluster).

```sh
DST_COMBINED=1 DST_COMBINED_NOSTOP=1 DST_COMBINED_CELLS=alive-equal-inc DST_COMBINED_SEEDS=200 DST_COMBINED_OUT=f.tsv \
  go test -tags dstbugs -run '^TestDSTCombined$' -v .
```

Not run: TestDSTChecksCatchBugs (the dsttest.Plants table of 32 plants,
20 seeds each, about 35 minutes; the cells cover the same plants), S6
(TestMembersRace: a data race on the real World, under -race; not a
simulation).

Regressions (each checks both directions itself): TestNodeStateInEvents
(S1), TestRefutationRacesUpdateAndLeave (S2/S3), TestStaleAckAfterRestart
(S4), TestReliableLostAfterStall (S7), TestEventAfterShutdownWedgesNodeLock
(S10), TestUserMessageToReusedAddress (N4), TestFallbackDialWithoutTimeout
(N5), TestFallbackAfterLongProbeTimeout (#149), TestUpdateNodeMetaTooLargeForPacket,
TestCreateAgainAfterMetaRefused, TestN6CreatePath (N6),
TestJoinInFlightAfterShutdown (N7), the model checks
TestC19DetectionAtLostIncarnation, TestC8LinksOfMovedNode,
TestC19ChainedRevivalOneCycle (#312's mechanism), TestC19EndMutualSplit,
TestN2MetaMasks, and TestPushPullRefusedOnlyWhenFull, TestLogTemplate.

Guided-only finds (DST.md 21):

- #312's mechanism: a guided control with every fix on, the hunt's mix,
  reached it at run 392 from first seed 1 (now counted by C19 and marked,
  not failed: "#312's mechanism: a process not holding a detected loss
  learned it alive from a third party (one cycle, counted)"). Measured as
  the first guided run reaching that marker, from first seeds 1, 501,
  1001, budget 1000:

  ```sh
  go test -tags dstbugs -run '^TestDSTCombinedSweep$' . -dst.explore=1000 -dst.first=1 -dst.keepgoing -dst.json=f
  ```

- N6 on the creation path: the join flood's guided arm (markers and
  progress) found it once in 200 runs (run 88, first seed 1). Measured with
  fix-meta-fits-packet off (`upstream-meta-fits-packet`), from first seeds
  1, 1001, 2001, budget 200 (a join-flood run costs about 4s: one job per
  root):

  ```sh
  DST_JOINFLOOD_REPORT=1 DST_JOINFLOOD_GUIDED=1 DST_JOINFLOOD_EACH=1 DST_JOINFLOOD_SEEDS=200 DST_JOINFLOOD_FIRST=1 \
    DST_JOINFLOOD_EXTRA=upstream-meta-fits-packet go test -tags dstbugs -run '^TestDSTJoinFlood$' -v .
  ```

## pebble (`pebble.sh`; ~/projects/pebble, branch dst)

Plants (36, `dsttest.Plants` list `w1Plants`, `DSTBUG`), through W1's sweep
`TestDSTW1` with every known fix on (`overlay/pebble`: `VERIFY_FIXES=known`
sets `DSTFIX=knownFixes`, as TestDSTPlants does), 300 seeds;
wal-ignore-sync-offset through `TestDSTW1Corrupt`: wal-sync-noop,
wal-drop-record, replay-past-corruption, replay-partial-batch, strict-tail,
snapshot-off-by-one, iter-skips-memtable-tombstone, seekge-skips-equal,
checkpoint-no-dir-sync, ingest-ignores-memtable-overlap,
flush-stops-retrying, close-leaks-delete-pacer, blob-liveness-size,
fatalf-on-read-eio, checkpoint-wal-unflushed, checkpoint-leaks-options-file,
blob-metrics-double-count, excise-ignores-efos, recovery-skips-wal-secondary,
ratchet-skips-marker, crdb-schema-drops-logical, clone-drops-bounds,
bloom-false-negative, merge-older-wins, singledel-keeps-set,
rangekey-set-older-wins, rangekey-unset-ignored, rangekey-delete-elided-early,
masking-ignores-threshold, setoptions-keeps-key-types, batch-refresh-skipped,
batch-iter-drops-rangedels, external-drops-prefix, external-drops-suffix,
wal-ignore-sync-offset, background-no-backoff. Baselines: TestDSTW1,
TestDSTW1Corrupt (both have known base failures: nondeterministic seeds
53, 113, 150, 365, 430, 703, 956, C1 seed 2130, the corrupt test's ~1.7%;
DST.md summary and 31). Those seeds are left out of every pebble rate
cell, plant and baseline alike (`NOISY` in pebble.sh: 53, 113, 150, 365,
430, 703, 956, 2130, 1834, 724, 4152, 4508, 7291, 8589, 3025, 8874), so
pebble's cells run through `lib.sh`'s `sweep` (go test -dst.json, the
count without them) instead of dstbench, which can't skip seeds.

```sh
VERIFY_FIXES=known DSTBUG=wal-sync-noop go test -tags dstbugs -overlay=<overlay.json> -run '^TestDSTW1$' . -dst.seeds=300 -dst.keepgoing -dst.json=f
```

Regressions (`cells/pebble-regress.tsv`, 36 tests; the test binary run
twice, `DSTFIX=knownFixes` and knownFixes without the test's own fix (F33
needs the others on; F24's test builds with `-tags dstbugs,invariants`);
each finding's test fails off and passes on, the torn-tail controls pass
both, and F8's second test fails both: it has no fix): F4, F5, F6, F8 (2 tests),
F10, F11, F16, F12, F14, F15, F17 (2), F18 to F26, F27 and F29 (each with
its torn-tail control), F30 to F38, and #6229's
TestRecordQueuePushKeepsItsEntry (./wal). F1, F2, F3, F7, F9, F13 have
plants or W1 seeds but no test, and F28 has no fix (DST.md).

Guided-only finds (DST.md 31): F34 (C13 [db] after a failed catalog
load), F37 (C3: the catalog file a failed marker Move removed) and F38
(C13 [ckpt-N]: the catalog checkpoint's marker leaked). One guided
exploration of W1 with those three fixes off and every other on, from
first seeds 801, 4601, 5601, 7301 (section 31's windows; F37 at run 761
and F38 at run 398 from 4601), budget 1000, keep going; per finding, the
first run whose error matches it:

```sh
VERIFY_FIXES=known-minus:catalog-open-closes-on-error,catalog-keeps-file-on-marker-error,catalog-checkpoint-closes-marker \
  go test -tags dstbugs -overlay=<overlay.json> -run '^TestDSTW1$' . -dst.explore=1000 -dst.first=4601 -dst.keepgoing -dst.json=f
```

## go-diskqueue (`go-diskqueue.sh`; ~/projects/go-diskqueue, branch master)

Plants (5, dstbugs tag, `DSTBUG`; README "Benchmark"), each on the sweeps
its own benchmark found it on best: rename-without-dir-sync (TestDSTCrashes,
TestDSTConcurrentCrashes), close-without-fsync (TestDSTCrashes),
reuse-file-without-metadata (TestDSTCrashes, 0.3%), read-past-rolled-file
(TestDSTNoFaults, TestDSTConcurrentNoFaults), reuse-file-after-read-error
(held out; TestDSTConcurrentCrashes, very rare). 300 seeds. The fixes are
the code itself (no fix switches): the plants are the regressions.
Guided: the two rare ones, from first seeds 1, 100001, 200001, budget 1000.
Regressions: the default build's suite (upstream's tests, TestWriteRollReadEOF
for #38, the DST sweeps).

## LLM-Tor (`llm-tor.sh`; ~/projects/LLM-Tor, branch dst; never main or master)

Plants (9, dstbugs tag, `DSTBUG`; DST.md "Benchmark"), each on its own
sweep and on TestDSTEverything where that catches it: webhook-not-idempotent
(Redelivery), lost-update (CrashesMidRequest), issuance-retry-charged
(ServiceFaults), token-spent-after-answer (ServiceFaults, 1.7%),
prompt-not-hashed (NoFaults), hash-covers-abuse-tokens (held out;
ServiceFaults), rotation-blind-write (CrashesMidRequest),
provider-error-saved (ServiceFaults), moderation-chunks-cut (held out;
NoFaults, 4 in 2000). 300 seeds. Guided: token-spent-after-answer and
moderation-chunks-cut, from first seeds 1, 100001, 200001, budget 1000.
Regressions: src/svc's default-build suite.

## Held-out bugs

dstbench's `held_out` bugs (raft's commit-previous-term,
compact-past-snapshot, config-change-before-noop; go-diskqueue's
reuse-file-after-read-error; LLM-Tor's hash-covers-abuse-tokens,
moderation-chunks-cut) are kept out of exploration tuning. This
verification tunes nothing, and equivalence has to cover them, so they
are measured (`-held-out`).

## Left out, and why

| What | Why |
|---|---|
| memberlist TestDSTChecksCatchBugs (dsttest.Plants, 32 plants x 20 seeds) | about 35 minutes; the 35 combined-sweep cells measure the same plants, and "caught by the right check" is shown by raft's and pebble's TestDSTPlants and the scripted tests |
| memberlist TestMembersRace (S6) | a data race on the real World under -race: no simulation, nothing the redesign can move |
| raft TestPipelineStall (6.16 on real TCP) | real time and a real network, about a minute; 6.16's simulated cell (`fix-off:pipeline-close-on-abort`) is measured |
| raft's fixed sweeps (TestDSTMembershipFixed, ...GrayFixed, ...DiskErrorsFixed, TestDSTSnapshotBoundary) | every fix on, must pass: the combined sweep's no-bug cell is that check |
| rosedb findings 8-11 | no dedicated test: they rest on seeds (DST.md 12) |
| pebble F1, F2, F3, F7, F9, F13; F28 | no test of their own (plants or W1 seeds only); F28 has no fix |
| recorded failing paths (raft 6.21, 6.22; memberlist's; pebble's) | seeds shift with the redesign (6.21's already stopped replaying at 52ee6cb): guided runs-to-find from 3-4 first seeds is the measure |

## Statuses that fail at the baseline (recorded as they are)

Pre-existing against main's fault model (seen on e4b71c6 too, before the
last stage-0 changes); compare.py flags only a change of status:

- rosedb dst: TestDSTCrashesFixed and TestDSTKillsFixed (every fix on)
  fail a few seeds, all with unordered directory changes on, and
  TestTornTailOpens fails with its fix on. Pre-existing on main, passes on
  rosedb's kit 8c1fe23, suspected findings 13/14 (fixes on the guided
  branch). To be triaged after the baseline.
- raft: TestDSTSnapshotStoreContract, in the default build. Expected:
  6.19's fix is off in the default build.
- memberlist: TestC19DetectionAtLostIncarnation,
  TestC19ChainedRevivalOneCycle, TestN2MetaMasks, TestN6CreatePath replay
  recorded paths or seeds that no longer reach their situation (stale
  after kit changes). Measured by their situations instead, where those
  have markers: the "reach" rows (seeds of the no-bug cell reaching each
  N2 marker of C5 and each #312 marker) for TestN2MetaMasks and
  TestC19ChainedRevivalOneCycle, the guided #312 and N6 cells for the
  revival and the creation path. TestC19DetectionAtLostIncarnation's
  situation has no marker: it stays a recorded fail.
- pebble: TestExciseThenCompactKeepsReferencedValueSizeBelowValueSize
  fails with and without the fix (it has none, by design).

## The noise floor (`noise.sh`)

Two baselines of one commit differ by chance. `noise.sh` measures three
representative cells (raft vote-ignores-log, memberlist
confirm-stops-timer, pebble checkpoint-no-dir-sync) again from seed 100001,
a range disjoint from the baseline's, into `results/<label>-alt`;
`compare.py --common` against the baseline shows the spread.

## Perf (`perf.sh`)

- Production overhead per World call, against plain std
  (`overlay/perf`, added to `dst/` by -overlay, public APIs only):
  `w.Now`, `w.Sleep(0)`, `w.FS().OpenFile` (open+close), a buffered
  `Chan` send+recv, `Mutex` Lock+Unlock; plus the library's own
  `BenchmarkPingPong{Raw,Real}`. -count 6, medians.
- Simulated steps per second, one seed at a time: raft's combined sweep
  (40 seeds), pebble's W1 (20), rosedb's guided baseline (100).

## Stage 1 (go-dst-kit 9b7dbcd)

Refs (each one `dstmigrate -faults` commit on its pin): raft f22d392,
rosedb b3cc4fc, rosedb guided 4b36f22 (ported here, then pushed as the
guided branch), memberlist 0ac015a, pebble 73eb1174, LLM-Tor 1580508,
go-diskqueue fb71549. The baseline keeps the pins (rosedb guided af0210d).

First pass, paused after raft's plant chunks 1-3 and the examples:
apply-entry-twice 365 -> 262/1000 and transfer-flag-sticks 165 -> 117/1000
flagged, raft's suite down at p=0.0079. Diagnosis (results/stage1-diag,
raft phase 3, no plant, seeds 1-1000): P2 gave host.power-loss and
process.kill a full-rate schedule each where Crash+Kill split one by
KillShare, so machine-taking actions per seed doubled (mean 3.59 -> 6.94;
seeds with both kills and power-offs 168 -> 426, with none 372 -> 123),
and each gray fault went from on in ~53% of seeds to ~66%. Crash and Kill
are enabled together in memberlist, pebble and rosedb as well, so those
four re-run on the fix; the examples' results stand (no kill), as will
go-diskqueue's and LLM-Tor's. Noted, within chance: examples
wal.ChecksumDataOnly 101 -> 76/3000 (p=0.033; about 2.6 warns expected
by chance over 51 cells).

Fix, go-dst-kit c464a03 (label stage1b; refs raft b8b0453, rosedb
de06945, rosedb guided 7d63dbe, pebble 63b54ed3, LLM-Tor 1580508,
go-diskqueue fb71549, memberlist pending): the diagnostic is back on the
baseline's numbers (actions/seed mean 3.54, 351 seeds without; kill-only
232, power-only 230, both 187; each gray kind on in 529-554 seeds), though
not seed for seed (75 seeds draw the same counts).

Seed 369: new no-bug liveness failure, suspected harness envelope (quorum
permanently lost); triage pending. Raft phase 3, knownFixes, c464a03
(results/stage1-diag/seed369-c464a03.txt): "the cluster recovers" fails,
no leader. n0 lost for good; n1 Candidate (log 107) on latest config
[n0 n1 n2 n5] voters; n2 Follower alive (log 102) on [n0 n1 n2]; n5
Follower alive (log 111), its latest config making it a Nonvoter, its
committed one a Voter. So n2 is not fail-stopped: n1 needs n5's vote and
n5 (longer log) refuses, while n5 never campaigns. Pre-vote off, two
membership changes at once, host.crash x6 (power-offs), host.lose x1.

go-diskqueue (adopter finding, triage pending): its own default `go test`
(TestDSTCrashes, TestDSTConcurrentCrashes) now fails on its dst branch at
c464a03 / fb71549: seed 84 ("lost 665: acked and synced, never delivered")
and seed 71 ("never delivered 1 acked"). Not a kit regression: the seed
shift moved a rare, pre-existing no-bug failure (1 and 5 in 3000 at the
baseline, 2 and 9 now) into the default seed range. A real go-diskqueue
issue that was already there. In the compare the two regression rows read
"noise (excluded seed)" (results/stage1b/go-diskqueue/noise.tsv), and the
seeds failing either no-bug sweep on either side (verify/nobug-seeds.sh)
leave every go-diskqueue rate cell on both sides. Guided
reuse-file-after-read-error 143 -> 298 mean runs (roots 111, 142, 641
against 163, 99, 167): noise at 3 roots.

Excluded seeds: compare.py takes a seed that fails an adopter's no-bug cell
(either side) out of every rate cell on both sides, from the per-seed runs
in <label>-x<seed> (verify/exclude.sh; nobug-seeds.sh lists a cell's seeds
when it fails more than one). raft: 369.

raft TestDSTManualRecovery (adopter finding, triage pending): correct raft
now fails 1 of the test's 50 seeds ("workload goroutines stuck: workload1:
select"). Pre-existing: a 500-seed probe of its no-bug sweep fails 4/500 at
the baseline (seeds 211 272 325 424) and 6/500 at c464a03 (19 58 212 368
382 449, p not significant); the seed shift moved seed 19 into the default
50 (results/stage1-diag/manual-recovery-500.txt). Read as "noise (excluded
seed)" in the compare (results/stage1b/raft/noise.tsv).

raft guided 6.21/6.22 at c464a03: both "found" at root 1 run 721, which is
path 369, the excluded no-bug seed ("the cluster recovers"), not the
plants: still 0 found in 4 roots (root 1 stopped at run 721).

Guided censoring (raft, c464a03): the phase 4 runner stops at the first
failure, and from root 1 every cell meets fresh seed 369 (excluded) at run
721. compare.py counts that find as not found and censors root 1 at run 721
on both sides: a find after it counts as not found too (symmetric, as the
rate-cell exclusion). Root 1 is therefore measured over 721 runs, not 1000,
for raft's guided cells at stage 1.

## Lean scope (from 14:26, the coordinator's call)

Stage 1 finishes with plant rates only; cancelled: the remaining guided
reruns (raft-rare-3/4 at stage 1b; memberlist rare, #312/N6, pebble guided
and rare at the baseline), perf at stage 1b, and the rest of wave 2 with the
noise floor. go-diskqueue's exclusion stopped as-is: its no-bug seed lists
weren't complete and no excluded seed was measured on both sides, so its
compare has no exclusion (its plant cells flag nothing without it). Stages 2
and 3: verify/lean.sh (examples at 3000, raft's and memberlist's plant
chunks, the fault-count diagnostic in verify/diag; raft's excluded seeds
measured both sides; compare.txt). No guided runs unless a rate cell flags.

rosedb TestCloseDuringMerge (adopter finding, triage pending): with the fix
(close-waits-merge), 1 of its 40 seeds hits the 10M-step limit; no faults
injected. Pre-existing: 1/200 on both sides (seed 77 at the baseline, seed 1
at c464a03; results/stage1-diag/close-during-merge-*.tsv); the shift moved
it into the 40. Read as noise in the compare. Note: even with no faults,
no seed's step count matches across the two kits (0 of 200), so runs are
not seed-for-seed identical between ae764e5 and c464a03 for this test.

## Stage 1 result (go-dst-kit c464a03, label stage1b; results/stage1b/compare.txt)

| adopter | rate cells | flags | warns | all plants summed, baseline -> stage 1 | other rows |
|---|---|---|---|---|---|
| examples | 28 | 0 | 1 | 27501 -> 27476 / 84000, p=0.45 | guided ok; 2 new P4 tests |
| go-diskqueue | 7 | 0 | 0 | 5119 -> 5089 / 21000, p=0.37 | 2 regress rows noise (seeds 84, 71); guided slow at 1 root (noise) |
| llm-tor | 14 | 0 | 1 | 1466 -> 1436 / 4200, p=0.25 | guided, regress ok |
| raft | 30 | 0 | 0 | 3459 -> 3478 / 29470, p=0.60 | no-bug seed 369 (excluded); ManualRecovery noise; root 1 censored at 721 |
| memberlist | 37 | 0 | 1 | 2279 -> 2228 / 7400, p=0.19 | C19, C8 recorded paths stale; S10 forced wedge 9/10; N6CreatePath passes again |
| pebble | 36 | 0 | 1 | 3528 -> 3571 / 10692, p=0.74 | regress unchanged |
| rosedb | 18 | 0 | 0 | 740 -> 753 / 7200, p=0.65 | CloseDuringMerge noise; Crashes/KillsFixed 14 -> 16/100 (findings 13/14) |

170 rate cells: 0 flagged, 4 warned (about 8.5 flags or warns expected by
chance). Warns: examples wal.ChecksumDataOnly 101 -> 76/3000 (p=0.033),
llm-tor prompt-not-hashed@TestDSTEverything 107 -> 84/300 (p=0.027),
memberlist suspect-self 154 -> 137/200 (p=0.036), pebble
wal-ignore-sync-offset@TestDSTW1Corrupt 6 -> 0/297 (p=0.015).

memberlist (adopter triage pending): TestC19EndMutualSplit ("the seed no
longer reaches the split") and TestC8LinksOfMovedNode ("the path no longer
reaches the situation") replay recorded seeds/paths that the seed shift made
stale, as the baseline's four were; TestN6CreatePath, one of those four,
passes again. TestEventAfterShutdownWedgesNodeLock: with the event forced,
9 of 10 seeds wedge (want 10/10), with no fix and with fix-s10-check; the
fixes still wedge none. Probably one seed no longer reaching the forced
path; not checked.

Not measured at stage 1: perf; raft-rare-3/4 guided; the wave-2 guided
cells and the noise floor; go-diskqueue's exclusion (incomplete).

Recheck (item 6), pebble wal-ignore-sync-offset@TestDSTW1Corrupt at 1500
seeds (8 noisy excluded; results/recheck-pebble-{base,s1b}): 25/1492 at
ae764e5 -> 6/1492 at c464a03 (one-sided Fisher p=0.0004). A real drift in
the corrupt mode, not noise: seeds where the silent-corruption fault fired
1110 -> 651 of 1500 (bit flip 1110 -> 576, misdirected write 253 -> 89),
"a WAL corrupted" 449 -> 167, "a silent corruption" 1175 -> 619. Pebble's
port is a straight Faults.Corrupt -> Enable("disk.corrupt"), so the change
is in the kit's disk.corrupt draw (on in fewer seeds, or at a lower rate).

Fix 591ca81 (fix/corrupt-at-rest on 240dfa2: disk.corrupt picks devices at
rest, down hosts included, via fault.DevicesAtRest), pebble 63b54ed3 builds
unchanged: wal-ignore-sync-offset@TestDSTW1Corrupt 23/1492 (baseline 25/1492,
one-sided p=0.44); corruption markers back on the baseline's (fault fired
1182 vs 1110, bit flip 1086 vs 1110, misdirected 254 vs 253, a WAL corrupted
418 vs 449, a silent corruption 1151 vs 1175, of 1500).

## Stage 2 (go-dst-kit 6684db5; raft 718a4a4, memberlist b24ef0a, pebble edf2ffef; lean; results/stage2/compare.txt)

| adopter | rate cells | flags | warns | all plants summed, baseline -> stage 2 |
|---|---|---|---|---|
| examples | 28 | 0 | 1 | 27501 -> 27459 / 84000, p=0.42 |
| raft | 29 (compact incomplete) | 0 | 0 | 3394 -> 3421 / 28971, p=0.64 (369 excluded) |
| memberlist | 30 (6 incomplete) | 0 | 1 | 2046 -> 1991 / 5942, p=0.15 (5, 26 excluded) |
| pebble corrupt cell | 1 | 0 | 0 | 25 -> 23 / 1492, p=0.44 |

Flag: memberlist's no-bug cell 0/200 -> 2/200 (seed 5 C18 stale death at the
end, seed 26 C19 not converged at the end); excluded both sides by the rule.
Raft's diagnostic is identical to c464a03's; seed 369 passes at stage 2 (still
excluded). Incomplete: raft compact-past-snapshot (2h go test timeout under
contention), memberlist alive-delegate-ignored, keyring-keeps-removed and
fix-off:{fix-fallback-deadline, fix-merge-refusal, fix-meta-fits-packet,
fix-user-msg-target} (1h timeout; left incomplete: the 3h rerun was stopped for speed).
CPU check (alive-delegate-ignored, 20 seeds, prebuilt, /usr/bin/time):
48.5s at c464a03/6a00468, 50.0s at 6684db5/b24ef0a: 1.03x, no slowdown; the
long walls were contention.

Watch list for stage 3: memberlist suspect-self warned at both stages
(154 -> 137/200 at stage 1, p=0.036; 153 -> 134/198 at stage 2, p=0.021):
a possible small real drop; look at it in stage 3's check, not chased now.

## Stage 3 (go-dst-kit e823b61; same refs as stage 2; lean, one slot, no raft-compact; results/stage3/compare.txt)

| adopter | rate cells | flags | warns | all plants summed, baseline -> stage 3 |
|---|---|---|---|---|
| examples | 28 | 0 | 1 | 27501 -> 27459 / 84000, p=0.42 |
| raft | 29 | 0 | 0 | 3394 -> 3421 / 28971, p=0.64 (369 excluded) |
| memberlist | 36 (all) | 0 | 1 | 2255 -> 2200 / 7130, p=0.16 (5, 26 excluded) |
| pebble corrupt cell | 1 | 0 | 0 | 25 -> 23 / 1492, p=0.44 |

Examples, raft and the diagnostic are identical to stage 2's, seed for seed.
memberlist's no-bug cell fails seeds 5 and 26 as at stage 2 (excluded).
suspect-self (watch list): 153 -> 134/198, p=0.021, the same as stage 2;
stages 2 and 3 run the same seeds identically, so this is one observation,
not two: stage 1's 154 -> 137/200 is the other.

suspect-self settled (1000 seeds, one cell; results/ss-base, results/ss-s3):
722/1000 at ae764e5 (memberlist 243971a) -> 695/1000 at e823b61 (b24ef0a),
one-sided p=0.10: no significant drop; difference 2.7 points, 95% CI about
-1.3 to +6.7. Off the watch list.

## Pebble nondeterminism in parallel sweeps (cgo builds; 2026-12-01/02)

Found in step 3: pebble W1's F7 fix-off cell (5fa7b68, pebble edf2ffef)
died once with SIGSEGV and, in 1 of 9 repeats, ran seed 119 on another
trace ("inconsistent reference count: -1"). Arms, 300 seeds x 20 reps
(new side, F7 cell; raw counts; scripts and records in the scratchpad's
vt/f7/):

| arm | reps | seeds with more than one trace |
|---|---|---|
| -dst.parallel=1 | 20 | 0 |
| parallel 4 | 20 | 4 (5 seed-runs) |
| parallel 4, entry.go's finalizer removed | 20 | 2 (3) |
| parallel 4, kit fix/core ae59d96 | 20 | 2 (3) |
| parallel 4, dst.Current() traced (0 hits) | 7 | 2 |
| parallel 4, CGO_ENABLED=0 | 20 | 0 |
| parallel 1 under a 4-way load process | 20 | 0 |
| parallel 1, MallocScribble | 3 | 0 |

Every divergence is a pebble cache refcount assertion (refcount +-1/-2,
"Value has already been added to the cache: refs=0", "Release called on a
Buf"). Ruled out: dst.Pool hand-off (traced, 0 events), dst.Current()
resolution (traced, 0 hits), tasks blocked outside the World (-dst.strict
at StallWarn 20ms: only the kit's own wake receive, sched.go:913), the
entryAllocCache finalizer, invariants.SetFinalizer (off in the dstbugs
build and a no-op when simulated). Guard Malloc (libgmalloc) at
parallel 1, seeds 1-300, faults every time (3/3, about 80-93s in; also
seeds 151-300 and 101-300; no 30-seed chunk alone): a write to freed
C memory from a killed task's unwinding:

    cache.(*refcnt).release <- cache.(*Value).Release <- block.BufferHandle.Release
    <- blob.(*cachedReader).Close <- blob.(*ValueFetcher).Close <- pebble.(*Iterator).Close
    <- pebble.checkRanges.deferwrap1 <- runtime.Goexit <- sched.(*Task).end
    <- sched.(*Scheduler).Park <- dst.Select <- cache.(*readEntry).waitForReadPermissionOrHandle
    ... <- pebble.checkRanges <- pebble.w1Run.func7

A W1 task parked in the cache's read wait when its process was killed;
unwound later (Goexit runs its defers), its deferred iterator Close
releases a cache Value whose manual (C) memory was already freed. In one
seed the write lands on dead memory; with seeds in parallel, on another
seed's live Value. With cgo off, manual memory is Go-allocated and per
World: no divergence in 20 reps. Owner: the kit's unwinding of crashed
tasks (running a dead process's deferred code) together with pebble or
its harness freeing the Value first; reported to the coordinator.
From here on pebble cells run with CGO_ENABLED=0 (pebble.sh,
findings.sh); earlier pebble numbers from 4-way cgo sweeps carry about
5 spurious failures per 6000 seed-runs.

## Original findings: every bug the kit found in the adopters, and how it reproduces today

Sources: raft DST.md 6, rosedb DST.md 12-13 (+ GUIDED.md), memberlist DST.md
14, pebble DST.md table, go-diskqueue README "Bugs found", LLM-Tor DST.md
"Findings", yamux FINDING-1-DRAFT.md. (a) a fix-off cell or dstbugs switch
already in the compare (baseline -> last stage that ran it); (b) a
regression test that replays it (checks both directions itself); (c) a fix
switch not yet measured as a fix-off rate; (d) not reproducible.

raft (15; rates: phase 3 sweep, 1000 seeds, baseline -> stage 3):
6.1 a candidate-check-unless-ahead 0->2, b TestDSTStaleConfigStall | 6.2 a
bootstrap-log-first 2->3, b TestBootstrapCrash | 6.3 d (no fix; upstream
question, not a safety bug) | 6.11 a snapshot-boundary-fix 0->1, b
TestSnapshotBoundaryScripted | 6.12 a snapshot-fallback-needs-log 0->0
(guided 2/3 roots at baseline), b TestSnapshotFallbackGap | 6.13 a
heartbeat-on-main-thread 36->34 | 6.14 a transfer-send-stoppable 0->1 | 6.16
a pipeline-close-on-abort 37->32 | 6.17 a snapshot-install-rule7 0->0 | 6.18
a config-only-if-stored 5->8 | 6.19 a snapshot-dir-synced 44->39 | 6.20 a
truncate-sets-last-log 0->0, b TestRaft_FailedAppendAfterTruncationKeepsLastLogStored
| 6.21 a removed-voter-campaigns (guided only) 0->0, b
TestRaft_RemovedVoterWithNewestLogLetsClusterElect | 6.22 a
snapshot-read-error-fails (guided only) 0->0, b
TestFileSS_UnreadableMetaIsNotMissing | 6.23 a snapshot-index-only-advances
0->1, b TestRaft_LocalSnapshotDoesNotRewindInstalledOne. Eight are
plain-rare (0-2/1000): their evidence is the regression tests and guided
runs-to-find.

rosedb (11, DST.md 12; + 13.1): 12.1-12.7 b (TestNewSegmentDirSync,
TestMergeOutputDurable, TestTornTailOpens, TestIteratorDuringMerge,
TestCloseDuringMerge, TestBytesPerSync, TestUnfinishedMergeHint) and c (fix
switches segment-dir-sync, merge-sync, truncate-torn-tail [also a:
without-truncate-torn-tail], iterator-merge-safe, close-waits-merge,
bytes-per-sync, merge-unfinished-discarded); 12.8 c merge-dir-remove-safe,
no test; 12.11 c merge-install-idempotent, no test; 12.9, 12.10 unfixed
(disk errors out of scope): only a disk-error sweep failure signature; 13.1
b TestKeyBufferAliasing. Guided branch findings 12-14: b TestScripted*.

go-diskqueue (5): all a, plants, 3000 seeds, baseline -> stage 1b: 1
rename-without-dir-sync 1585->1557 / 1517->1524; 2 close-without-fsync
387->384; 3 reuse-file-without-metadata 25->23; 4 read-past-rolled-file
(#38) 101->97 / 1494->1494; 5 reuse-file-after-read-error 10->10.

LLM-Tor (10; 300 seeds, own sweep, baseline -> stage 1b): 1 a
webhook-not-idempotent 242->241; 2 a lost-update 237->237,
rotation-blind-write 43->51; 3 a issuance-retry-charged 143->147; 4 a
token-spent-after-answer 8->8; 5 a prompt-not-hashed 143->142; 6 a
hash-covers-abuse-tokens 34->42; 7 d (open protocol decision, no fix); 8 d
(found by reading, open); 9 a provider-error-saved 133->133; 10 a
moderation-chunks-cut 0->0 plain (4 in 2000 originally; guided).

memberlist (16 rows, DST.md 14; 200 seeds, baseline -> stage 3): S1 a
fix-node-state 174->177, b | S2/S3 a fix-retry-self-inc 0->1, b | S4 a
fix-random-seq 2->0, b | S6 d (data race, -race on the real World) | S7 b
TestReliableLostAfterStall, c fix-reliable-ack (no cell) | S10 b
TestEventAfterShutdownWedgesNodeLock (9/10 forced since stage 1, triage) |
N2 b TestN2MetaMasks (counted marker) | N3 d (doc gap) | N4 a
fix-user-msg-target 1->4, b | N5/#149 a fix-fallback-deadline 150->149, b |
N6 a fix-meta-fits-packet 0->0 (Create path guided only), b | N7 a
fix-join-in-flight 42->51, b | #132 a fix-merge-refusal 21->22 | #217 a
fix-join-after-leave 76->82 | #312 b TestC19ChainedRevivalOneCycle (stale
path) + guided marker.

pebble (38): every one but F28 has a DSTFIX fix. b, 30 with a test (F4, F5,
F6, F8, F10-F12, F14-F27, F29-F38; F34, F37, F38 guided-only finds), all in
pebble-regress, unchanged at stage 1b. c, 6 without a test: F1
blob-abort-after-finish, F2 checklevels-iter-error, F3 blob-rewrite-abort,
F7 background-backoff, F9 checkpoint-flush-wal-after-capture, F13
manifest-durable-before-marker (+ checkpoint backport). d: F28 (#6268, no
fix, masked).

yamux (1): finding 1 (Stream.Read returns io.EOF when the session dies): c,
fix switch reset-is-not-eof on the echo sweep (6/100 originally). Never
measured here.

Hidden blind benchmarks (~/.dst-benchmarks; counts only): memberlist 11
items, pebble 13 items; rosedb's is its DST.md 17 (all its issues and PRs
read; 4 of the 11 findings already reported, 7 new). The items the
adoptions found are findings above.
