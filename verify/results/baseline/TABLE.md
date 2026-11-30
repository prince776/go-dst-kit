# baseline

## examples

| cell | failed / seeds | rate (95%) |
|---|---|---|
| blobfs.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| dedupe.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| gcounter.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| heartbeat.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| lease.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| objstore.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| twophase.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| wal.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| workerpool.TestVerifyPlant (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| blobfs.SwallowUploadError@TestVerifyPlant | 1/300 | 0.3% [0.1, 1.9]  **<2%** |
| dedupe.InMemorySeen@TestVerifyPlant | 18/300 | 6.0% [3.8, 9.3] |
| dedupe.SeparateSeenFile@TestVerifyPlant | 105/300 | 35.0% [29.8, 40.6] |
| gcounter.MergeSum@TestVerifyPlant | 300/300 | 100.0% [98.7, 100.0] |
| gcounter.NoFsyncBeforeRename@TestVerifyPlant | 42/300 | 14.0% [10.5, 18.4] |
| heartbeat.LearnsMembers@TestVerifyPlant | 18/300 | 6.0% [3.8, 9.3] |
| heartbeat.NoIncarnation@TestVerifyPlant | 61/300 | 20.3% [16.2, 25.2] |
| heartbeat.NoSeq@TestVerifyPlant | 6/300 | 2.0% [0.9, 4.3] |
| lease.AbsoluteExpiry@TestVerifyPlant | 6/300 | 2.0% [0.9, 4.3] |
| lease.ClockFromReply@TestVerifyPlant | 2/300 | 0.7% [0.2, 2.4]  **<2%** |
| lease.NoDriftMargin@TestVerifyPlant | 2/300 | 0.7% [0.2, 2.4]  **<2%** |
| lease.NoFencing@TestVerifyPlant | 17/300 | 5.7% [3.6, 8.9] |
| lease.NoStepDown@TestVerifyPlant | 123/300 | 41.0% [35.6, 46.6] |
| lease.ServerForgets@TestVerifyPlant | 11/300 | 3.7% [2.1, 6.4] |
| objstore.BlindRetry@TestVerifyPlant | 148/300 | 49.3% [43.7, 55.0] |
| objstore.NoConditional@TestVerifyPlant | 300/300 | 100.0% [98.7, 100.0] |
| objstore.TimeoutAsFailure@TestVerifyPlant | 145/300 | 48.3% [42.7, 54.0] |
| twophase.DecideAlone@TestVerifyPlant | 20/300 | 6.7% [4.4, 10.1] |
| twophase.NoPrepareLog@TestVerifyPlant | 31/300 | 10.3% [7.4, 14.3] |
| twophase.SendBeforeLog@TestVerifyPlant | 3/300 | 1.0% [0.3, 2.9]  **<2%** |
| wal.ChecksumDataOnly@TestVerifyPlant | 12/300 | 4.0% [2.3, 6.9] |
| wal.NoDirSync@TestVerifyPlant | 73/300 | 24.3% [19.8, 29.5] |
| wal.NoFsync@TestVerifyPlant | 287/300 | 95.7% [92.7, 97.5] |
| wal.NoRepairAfterError@TestVerifyPlant | 158/300 | 52.7% [47.0, 58.2] |
| wal.NoTruncateTornTail@TestVerifyPlant | 24/300 | 8.0% [5.4, 11.6] |
| workerpool.AddInWorker@TestVerifyPlant | 197/300 | 65.7% [60.1, 70.8] |
| workerpool.CloseEarly@TestVerifyPlant | 300/300 | 100.0% [98.7, 100.0] |
| workerpool.ReturnOnError@TestVerifyPlant | 290/300 | 96.7% [94.0, 98.2] |

Regressions: 18 (18 as expected).

| guided find | budget | runs to find, by first seed |
|---|---|---|
| examples.blobfs.SwallowUploadError(TestMarksSteer) | 400 | 1:44 1001:100 2001:76 3001:57 |

## go-diskqueue

| cell | failed / seeds | rate (95%) |
|---|---|---|
| diskqueue.TestDSTConcurrentCrashes (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| diskqueue.TestDSTConcurrentNoFaults (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| diskqueue.TestDSTCrashes (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| diskqueue.TestDSTNoFaults (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| diskqueue.close-without-fsync@TestDSTCrashes | 43/300 | 14.3% [10.8, 18.8] |
| diskqueue.read-past-rolled-file@TestDSTConcurrentNoFaults | 152/300 | 50.7% [45.0, 56.3] |
| diskqueue.read-past-rolled-file@TestDSTNoFaults | 12/300 | 4.0% [2.3, 6.9] |
| diskqueue.rename-without-dir-sync@TestDSTConcurrentCrashes | 162/300 | 54.0% [48.3, 59.6] |
| diskqueue.rename-without-dir-sync@TestDSTCrashes | 143/300 | 47.7% [42.1, 53.3] |
| diskqueue.reuse-file-after-read-error@TestDSTConcurrentCrashes | 1/300 | 0.3% [0.1, 1.9]  **<2%** |
| diskqueue.reuse-file-without-metadata@TestDSTCrashes | 4/300 | 1.3% [0.5, 3.4]  **<2%** |

Regressions: 17 (17 as expected).

| guided find | budget | runs to find, by first seed |
|---|---|---|
| diskqueue.reuse-file-after-read-error | 1000 | 1:163 100001:99 200001:167 |
| diskqueue.reuse-file-without-metadata | 1000 | 1:28 100001:113 200001:215 |

## llm-tor

| cell | failed / seeds | rate (95%) |
|---|---|---|
| llmtor.TestDSTCrashesMidRequest (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| llmtor.TestDSTEverything (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| llmtor.TestDSTNoFaults (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| llmtor.TestDSTRedelivery (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| llmtor.TestDSTServiceFaults (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| llmtor.hash-covers-abuse-tokens@TestDSTServiceFaults | 34/300 | 11.3% [8.2, 15.4] |
| llmtor.issuance-retry-charged@TestDSTEverything | 91/300 | 30.3% [25.4, 35.8] |
| llmtor.issuance-retry-charged@TestDSTServiceFaults | 143/300 | 47.7% [42.1, 53.3] |
| llmtor.lost-update@TestDSTCrashesMidRequest | 237/300 | 79.0% [74.0, 83.2] |
| llmtor.lost-update@TestDSTEverything | 19/300 | 6.3% [4.1, 9.7] |
| llmtor.moderation-chunks-cut@TestDSTNoFaults | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| llmtor.prompt-not-hashed@TestDSTEverything | 107/300 | 35.7% [30.5, 41.2] |
| llmtor.prompt-not-hashed@TestDSTNoFaults | 143/300 | 47.7% [42.1, 53.3] |
| llmtor.provider-error-saved@TestDSTEverything | 69/300 | 23.0% [18.6, 28.1] |
| llmtor.provider-error-saved@TestDSTServiceFaults | 133/300 | 44.3% [38.8, 50.0] |
| llmtor.rotation-blind-write@TestDSTCrashesMidRequest | 43/300 | 14.3% [10.8, 18.8] |
| llmtor.token-spent-after-answer@TestDSTServiceFaults | 8/300 | 2.7% [1.4, 5.2] |
| llmtor.webhook-not-idempotent@TestDSTEverything | 197/300 | 65.7% [60.1, 70.8] |
| llmtor.webhook-not-idempotent@TestDSTRedelivery | 242/300 | 80.7% [75.8, 84.7] |

Regressions: 13 (13 as expected).

| guided find | budget | runs to find, by first seed |
|---|---|---|
| llmtor.moderation-chunks-cut | 1000 | 1:- 100001:85 200001:422 |
| llmtor.token-spent-after-answer | 1000 | 1:79 100001:19 200001:97 |

## memberlist

| cell | failed / seeds | rate (95%) |
|---|---|---|
| memberlist.none (no bug) | 0/200 | 0.0% [0.0, 1.9] |
| memberlist.ack-any-seq | 74/200 | 37.0% [30.6, 43.9] |
| memberlist.alive-delegate-ignored | 31/200 | 15.5% [11.1, 21.2] |
| memberlist.alive-equal-inc | 164/200 | 82.0% [76.1, 86.7] |
| memberlist.confirm-stops-timer | 23/200 | 11.5% [7.8, 16.7] |
| memberlist.dead-as-left | 25/200 | 12.5% [8.6, 17.8] |
| memberlist.fallback-never | 148/200 | 74.0% [67.5, 79.6] |
| memberlist.false-deaths | 46/200 | 23.0% [17.7, 29.3] |
| memberlist.fix-off:fix-fallback-deadline | 150/200 | 75.0% [68.6, 80.5] |
| memberlist.fix-off:fix-join-after-leave | 76/200 | 38.0% [31.6, 44.9] |
| memberlist.fix-off:fix-join-in-flight | 42/200 | 21.0% [15.9, 27.2] |
| memberlist.fix-off:fix-merge-refusal | 21/200 | 10.5% [7.0, 15.5] |
| memberlist.fix-off:fix-meta-fits-packet | 0/200 | 0.0% [0.0, 1.9]  **<2%** |
| memberlist.fix-off:fix-node-state | 174/200 | 87.0% [81.6, 91.0] |
| memberlist.fix-off:fix-random-seq | 2/200 | 1.0% [0.3, 3.6]  **<2%** |
| memberlist.fix-off:fix-retry-self-inc | 0/200 | 0.0% [0.0, 1.9]  **<2%** |
| memberlist.fix-off:fix-user-msg-target | 1/200 | 0.5% [0.1, 2.8]  **<2%** |
| memberlist.join-counts-failures | 22/200 | 11.0% [7.4, 16.1] |
| memberlist.join-on-suspect | 142/200 | 71.0% [64.4, 76.8] |
| memberlist.keyring-keeps-removed | 9/200 | 4.5% [2.4, 8.3] |
| memberlist.late-silent-suspicion | 79/200 | 39.5% [33.0, 46.4] |
| memberlist.leave-stale-inc | 86/200 | 43.0% [36.3, 49.9] |
| memberlist.merge-bumps-inc | 67/200 | 33.5% [27.3, 40.3] |
| memberlist.merge-ignores-dead-self | 3/200 | 1.5% [0.5, 4.3]  **<2%** |
| memberlist.merge-ignores-refusal | 5/200 | 2.5% [1.1, 5.7] |
| memberlist.meta-truncated | 20/200 | 10.0% [6.6, 14.9] |
| memberlist.pushpull-handler-leaks | 27/200 | 13.5% [9.4, 18.9] |
| memberlist.pushpull-no-userstate | 52/200 | 26.0% [20.4, 32.5] |
| memberlist.pushpull-revives-dead | 21/200 | 10.5% [7.0, 15.5] |
| memberlist.pushpull-skips-new | 86/200 | 43.0% [36.3, 49.9] |
| memberlist.reach:#312: a lost node held alive again by a process that had held it dead or forgotten it | 6/200 | 3.0% [1.4, 6.4] |
| memberlist.reach:C5 weakened: push-pull on, an earlier process's alive held at the current one's incarnation, the pair not yet exchanged (N2) | 5/200 | 2.5% [1.1, 5.7] |
| memberlist.reclaim-ignores-state | 5/200 | 2.5% [1.1, 5.7] |
| memberlist.refute-no-bump | 173/200 | 86.5% [81.1, 90.6] |
| memberlist.reliable-acks-undelivered | 97/200 | 48.5% [41.7, 55.4] |
| memberlist.suspect-self | 154/200 | 77.0% [70.7, 82.3] |
| memberlist.suspicion-early | 140/200 | 70.0% [63.3, 75.9] |
| memberlist.update-stale-inc | 103/200 | 51.5% [44.6, 58.3] |

Regressions: 19 (15 as expected):
- memberlist.TestC19ChainedRevivalOneCycle: fail
- memberlist.TestC19DetectionAtLostIncarnation: fail
- memberlist.TestN2MetaMasks: fail
- memberlist.TestN6CreatePath: fail

## pebble

| cell | failed / seeds | rate (95%) |
|---|---|---|
| pebble.TestDSTW1 (no bug) | 0/297 | 0.0% [0.0, 1.3] |
| pebble.TestDSTW1Corrupt (no bug) | 4/297 | 1.3% [0.5, 3.4] |
| pebble.background-no-backoff@TestDSTW1 | 8/297 | 2.7% [1.4, 5.2] |
| pebble.batch-iter-drops-rangedels@TestDSTW1 | 157/297 | 52.9% [47.2, 58.5] |
| pebble.batch-refresh-skipped@TestDSTW1 | 163/297 | 54.9% [49.2, 60.4] |
| pebble.blob-liveness-size@TestDSTW1 | 135/297 | 45.5% [39.9, 51.1] |
| pebble.blob-metrics-double-count@TestDSTW1 | 135/297 | 45.5% [39.9, 51.1] |
| pebble.bloom-false-negative@TestDSTW1 | 62/297 | 20.9% [16.6, 25.9] |
| pebble.checkpoint-leaks-options-file@TestDSTW1 | 13/297 | 4.4% [2.6, 7.3] |
| pebble.checkpoint-no-dir-sync@TestDSTW1 | 26/297 | 8.8% [6.0, 12.5] |
| pebble.checkpoint-wal-unflushed@TestDSTW1 | 3/297 | 1.0% [0.3, 2.9]  **<2%** |
| pebble.clone-drops-bounds@TestDSTW1 | 180/297 | 60.6% [54.9, 66.0] |
| pebble.close-leaks-delete-pacer@TestDSTW1 | 297/297 | 100.0% [98.7, 100.0] |
| pebble.crdb-schema-drops-logical@TestDSTW1 | 60/297 | 20.2% [16.0, 25.1] |
| pebble.excise-ignores-efos@TestDSTW1 | 4/297 | 1.3% [0.5, 3.4]  **<2%** |
| pebble.external-drops-prefix@TestDSTW1 | 29/297 | 9.8% [6.9, 13.7] |
| pebble.external-drops-suffix@TestDSTW1 | 6/297 | 2.0% [0.9, 4.3] |
| pebble.fatalf-on-read-eio@TestDSTW1 | 11/297 | 3.7% [2.1, 6.5] |
| pebble.flush-stops-retrying@TestDSTW1 | 17/297 | 5.7% [3.6, 9.0] |
| pebble.ingest-ignores-memtable-overlap@TestDSTW1 | 100/297 | 33.7% [28.5, 39.2] |
| pebble.iter-skips-memtable-tombstone@TestDSTW1 | 186/297 | 62.6% [57.0, 67.9] |
| pebble.masking-ignores-threshold@TestDSTW1 | 19/297 | 6.4% [4.1, 9.8] |
| pebble.merge-older-wins@TestDSTW1 | 100/297 | 33.7% [28.5, 39.2] |
| pebble.rangekey-delete-elided-early@TestDSTW1 | 111/297 | 37.4% [32.1, 43.0] |
| pebble.rangekey-set-older-wins@TestDSTW1 | 124/297 | 41.8% [36.3, 47.4] |
| pebble.rangekey-unset-ignored@TestDSTW1 | 119/297 | 40.1% [34.7, 45.7] |
| pebble.ratchet-skips-marker@TestDSTW1 | 111/297 | 37.4% [32.1, 43.0] |
| pebble.recovery-skips-wal-secondary@TestDSTW1 | 25/297 | 8.4% [5.8, 12.1] |
| pebble.replay-partial-batch@TestDSTW1 | 162/297 | 54.5% [48.9, 60.1] |
| pebble.replay-past-corruption@TestDSTW1 | 13/297 | 4.4% [2.6, 7.3] |
| pebble.seekge-skips-equal@TestDSTW1 | 180/297 | 60.6% [54.9, 66.0] |
| pebble.setoptions-keeps-key-types@TestDSTW1 | 174/297 | 58.6% [52.9, 64.0] |
| pebble.singledel-keeps-set@TestDSTW1 | 120/297 | 40.4% [35.0, 46.1] |
| pebble.snapshot-off-by-one@TestDSTW1 | 38/297 | 12.8% [9.5, 17.1] |
| pebble.strict-tail@TestDSTW1 | 173/297 | 58.2% [52.6, 63.7] |
| pebble.wal-drop-record@TestDSTW1 | 239/297 | 80.5% [75.6, 84.6] |
| pebble.wal-ignore-sync-offset@TestDSTW1Corrupt | 6/297 | 2.0% [0.9, 4.3] |
| pebble.wal-sync-noop@TestDSTW1 | 222/297 | 74.7% [69.5, 79.4] |

Regressions: 36 (32 as expected):
- pebble.TestCheckpointAfterFailedOpen: on=pass off=pass
- pebble.TestExciseThenCompactKeepsReferencedValueSizeBelowValueSize: on=fail off=fail
- pebble.TestManifestTornTailStillOpens: on=pass off=pass
- pebble.TestWALTornTailStillOpens: on=pass off=pass

## perf


| perf | value | unit |
|---|---|---|
| micro.PingPong.overhead | 29.80 | ns/op over std (268.35) |
| micro.PingPong.real | 298.15 | ns/op |
| micro.VerifyChan.overhead | 0.59 | ns/op over std (31.02) |
| micro.VerifyChan.real | 31.61 | ns/op |
| micro.VerifyMutex.overhead | 0.01 | ns/op over std (16.11) |
| micro.VerifyMutex.real | 14.71 | ns/op |
| micro.VerifyNow.overhead | 0.01 | ns/op over std (42.69) |
| micro.VerifyNow.real | 35.95 | ns/op |
| micro.VerifyOpenFile.overhead | 0.01 | ns/op over std (15856.50) |
| micro.VerifyOpenFile.real | 15740.00 | ns/op |
| micro.VerifySleep.overhead | 0.57 | ns/op over std (2.09) |
| micro.VerifySleep.real | 2.66 | ns/op |
| sim.pebble.ms_per_seed | 71.4 | ms of wall per seed |
| sim.pebble.steps_per_s | 225395 | simulated steps per second of wall, one seed at a time |
| sim.raft.ms_per_seed | 106.3 | ms of wall per seed |
| sim.raft.steps_per_s | 354943 | simulated steps per second of wall, one seed at a time |
| sim.rosedb-guided.ms_per_seed | 93.3 | ms of wall per seed |
| sim.rosedb-guided.steps_per_s | 458204 | simulated steps per second of wall, one seed at a time |

## raft

| cell | failed / seeds | rate (95%) |
|---|---|---|
| raft.TestDSTPhase3Sweep (no bug) | 0/300 | 0.0% [0.0, 1.3] |
| raft.accept-stale-leader@TestDSTPhase3Sweep | 27/300 | 9.0% [6.3, 12.8] |
| raft.apply-entry-twice@TestDSTPhase3Sweep | 104/300 | 34.7% [29.5, 40.2] |
| raft.commit-previous-term@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.compact-past-snapshot@TestDSTPhase3Sweep | 33/300 | 11.0% [7.9, 15.0] |
| raft.config-change-before-noop@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:bootstrap-log-first@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:candidate-check-unless-ahead@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:config-only-if-stored@TestDSTPhase3Sweep | 1/300 | 0.3% [0.1, 1.9]  **<2%** |
| raft.fix-off:heartbeat-on-main-thread@TestDSTPhase3Sweep | 10/300 | 3.3% [1.8, 6.0] |
| raft.fix-off:pipeline-close-on-abort@TestDSTPhase3Sweep | 12/300 | 4.0% [2.3, 6.9] |
| raft.fix-off:removed-voter-campaigns@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:snapshot-boundary-fix@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:snapshot-dir-synced@TestDSTPhase3Sweep | 16/300 | 5.3% [3.3, 8.5] |
| raft.fix-off:snapshot-fallback-needs-log@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:snapshot-index-only-advances@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:snapshot-install-rule7@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:snapshot-read-error-fails@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:transfer-send-stoppable@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.fix-off:truncate-sets-last-log@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.follower-ignores-commit@TestDSTPhase3Sweep | 270/300 | 90.0% [86.1, 92.9] |
| raft.forget-term-on-restart@TestDSTPhase3Sweep | 232/300 | 77.3% [72.3, 81.7] |
| raft.lease-counts-nonvoters@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.nonvoter-can-lead@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.quorum-off-by-one@TestDSTPhase3Sweep | 111/300 | 37.0% [31.7, 42.6] |
| raft.readindex-without-barrier@TestDSTPhase3Sweep | 17/300 | 5.7% [3.6, 8.9] |
| raft.skip-prev-log-term@TestDSTPhase3Sweep | 2/300 | 0.7% [0.2, 2.4]  **<2%** |
| raft.transfer-flag-sticks@TestDSTPhase3Sweep | 51/300 | 17.0% [13.2, 21.7] |
| raft.two-changes-in-flight@TestDSTPhase3Sweep | 0/300 | 0.0% [0.0, 1.3]  **<2%** |
| raft.vote-ignores-log@TestDSTPhase3Sweep | 29/300 | 9.7% [6.8, 13.5] |
| raft.vote-twice@TestDSTPhase3Sweep | 105/300 | 35.0% [29.8, 40.6] |

Regressions: 19 (18 as expected):
- raft.TestDSTSnapshotStoreContract: fail

| guided find | budget | runs to find, by first seed |
|---|---|---|
| raft.fix-off:removed-voter-campaigns | 1000 | 1:- 13001:- 5001:- 9001:- |
| raft.fix-off:snapshot-read-error-fails | 1000 | 1:- 13001:- 5001:- 9001:- |

## rosedb

| cell | failed / seeds | rate (95%) |
|---|---|---|
| rosedb-guided.TestDSTGuidedBaseline (no bug) | 0/1000 | 0.0% [0.0, 0.4] |
| rosedb.TestDSTContractFixed (no bug) | 0/100 | 0.0% [0.0, 3.7] |
| rosedb.TestDSTCrashesFixed (no bug) | 14/100 | 14.0% [8.5, 22.1] |
| rosedb.TestDSTKillsFixed (no bug) | 14/100 | 14.0% [8.5, 22.1] |
| rosedb-guided.install-last-not-idempotent | 0/1000 | 0.0% [0.0, 0.4]  **<2%** |
| rosedb-guided.merge-hint-unsynced-multiseg | 0/1000 | 0.0% [0.0, 0.4]  **<2%** |
| rosedb-guided.merged-next-segment-skipped | 3/1000 | 0.3% [0.1, 0.9]  **<2%** |
| rosedb-guided.rotate-sync-deferred | 6/1000 | 0.6% [0.3, 1.3]  **<2%** |
| rosedb-guided.torn-first-chunk-kept | 0/1000 | 0.0% [0.0, 0.4]  **<2%** |
| rosedb-guided.unfix:merge-syncs-newer-writes | 5/1000 | 0.5% [0.2, 1.2]  **<2%** |
| rosedb.buffer-until-sync | 28/100 | 28.0% [20.1, 37.5] |
| rosedb.db-sync-noop | 48/100 | 48.0% [38.5, 57.7] |
| rosedb.get-truncates | 100/100 | 100.0% [96.3, 100.0] |
| rosedb.index-without-batch-end | 18/100 | 18.0% [11.7, 26.7] |
| rosedb.merge-copies-stale | 97/100 | 97.0% [91.5, 99.0] |
| rosedb.no-dir-lock | 80/100 | 80.0% [71.1, 86.7] |
| rosedb.no-sync-on-rotate | 23/100 | 23.0% [15.8, 32.2] |
| rosedb.reopen-skips-active-segment | 88/100 | 88.0% [80.2, 93.0] |
| rosedb.scan-skips-first | 36/100 | 36.0% [27.3, 45.8] |
| rosedb.skip-commit-sync | 62/100 | 62.0% [52.2, 70.9] |
| rosedb.stale-index-update | 97/100 | 97.0% [91.5, 99.0] |
| rosedb.without-truncate-torn-tail | 49/100 | 49.0% [39.4, 58.7] |

Regressions: 16 (15 as expected):
- rosedb.TestTornTailOpens: fail
