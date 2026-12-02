| # | adopter | finding | how | old (ae764e5) | new (e275934) | verdict |
|---|---|---|---|---|---|---|
| 1 | raft | 6.1 candidate-check-unless-ahead | ab | a 0/999; b pass | a 0/999; b pass | caught |
| 2 | raft | 6.2 bootstrap-log-first | ab | a 2/999; b pass | a 3/999; b pass | caught |
| 3 | raft | 6.3 (upstream question, no fix) | d | no fix switch; not a safety bug | - | not reproducible |
| 4 | raft | 6.11 snapshot-boundary-fix | ab | a 0/999; b pass | a 0/999; b pass | caught |
| 5 | raft | 6.12 snapshot-fallback-needs-log | ab | a 0/999; b pass | a 1/999; b pass | caught |
| 6 | raft | 6.13 heartbeat-on-main-thread | a | a 36/999 | a 35/999 | caught |
| 7 | raft | 6.14 transfer-send-stoppable | a | a 0/999 | a 1/999 | caught |
| 8 | raft | 6.16 pipeline-close-on-abort | a | a 37/999 | a 34/999 | caught |
| 9 | raft | 6.17 snapshot-install-rule7 | ag | a 0/999; g 0/4 roots | a 0/999; g 0/4 roots | not caught on either kit (no regression) |
| 10 | raft | 6.18 config-only-if-stored | a | a 5/999 | a 6/999 | caught |
| 11 | raft | 6.19 snapshot-dir-synced | a | a 44/999 | a 37/999 | caught |
| 12 | raft | 6.20 truncate-sets-last-log | ab | a 0/999; b pass | a 0/999; b pass | caught |
| 13 | raft | 6.21 removed-voter-campaigns | ab | a 0/999; b pass | a 0/999; b pass | caught |
| 14 | raft | 6.22 snapshot-read-error-fails | ab | a 0/999; b pass | a 0/999; b pass | caught |
| 15 | raft | 6.23 snapshot-index-only-advances | ab | a 0/999; b pass | a 0/999; b pass | caught |
| 16 | rosedb | 12.1 TestNewSegmentDirSync | b | b pass | b pass | caught |
| 17 | rosedb | 12.2 TestMergeOutputDurable | b | b pass | b pass | caught |
| 18 | rosedb | 12.3 TestTornTailOpens | ab | a 49/100; b fail | a 47/100; b fail | caught |
| 19 | rosedb | 12.4 TestIteratorDuringMerge | b | b pass | b pass | caught |
| 20 | rosedb | 12.5 TestCloseDuringMerge | b | b pass | b fail | caught (bug side 11/40 seeds; the test fails on its fixed side, 1/40 at the step limit, pre-existing noise) |
| 21 | rosedb | 12.6 TestBytesPerSync | b | b pass | b pass | caught |
| 22 | rosedb | 12.7 TestUnfinishedMergeHint | b | b pass | b pass | caught |
| 23 | rosedb | 12.8 merge-dir-remove-safe | c | sig[crashes] 0/1000; sig[kills] 0/1000 | sig[crashes] 0/1000; sig[kills] 0/1000 | not reproducible here (signature 0 in 2000 seeds on either kit) |
| 24 | rosedb | 12.11 merge-install-idempotent | c | sig[crashes] 80/1000; sig[kills] 86/1000 | sig[crashes] 64/1000; sig[kills] 72/1000 | caught, point estimate lower in every split (seeds 1-1000 on e275934: 166→136/2000, p=0.041; fresh seeds 1001-3000 on af149be: 351→328/4000, p=0.19; pooled 517→464/6000, p=0.042) |
| 25 | rosedb | 12.9 Merge(true) reload failure serves a broken index | e | e 13/300 | e 9/300 | caught |
| 26 | rosedb | 12.10 WAL appends on after a failed fsync | e | e 12/300 | e 16/300 | caught |
| 27 | rosedb | 13.1 key buffer aliasing | b | b pass | b pass | caught |
| 28 | rosedb | G12 merge-syncs-newer-writes | ab | a 5/1000; b pass | a 2/1000; b pass | caught |
| 29 | rosedb | G13 data-dir-synced | b | b pass | b pass | caught |
| 30 | rosedb | G14 merge-install-ordered | b | b pass | b pass | caught |
| 31 | go-diskqueue | 1 rename-without-dir-sync | a | a 1582/2997; a 1515/2997 | a 1562/2997; a 1514/2997 | caught |
| 32 | go-diskqueue | 2 close-without-fsync | a | a 387/2997 | a 383/2997 | caught |
| 33 | go-diskqueue | 3 reuse-file-without-metadata | a | a 25/2997 | a 21/2997 | caught |
| 34 | go-diskqueue | 4 (#38) read-past-rolled-file | a | a 101/2997; a 1492/2997 | a 97/2997; a 1492/2997 | caught |
| 35 | go-diskqueue | 5 reuse-file-after-read-error | a | a 10/2997 | a 8/2997 | caught |
| 36 | LLM-Tor | 1 webhook-not-idempotent | a | a 242/300; a 197/300 | a 241/300; a 203/300 | caught |
| 37 | LLM-Tor | 2 lost-update | a | a 237/300; a 19/300; a 43/300 | a 243/300; a 22/300; a 48/300 | caught |
| 38 | LLM-Tor | 3 issuance-retry-charged | a | a 143/300; a 91/300 | a 146/300; a 95/300 | caught |
| 39 | LLM-Tor | 4 token-spent-after-answer | a | a 8/300 | a 6/300 | caught |
| 40 | LLM-Tor | 5 prompt-not-hashed | a | a 143/300; a 107/300 | a 142/300; a 92/300 | caught |
| 41 | LLM-Tor | 6 hash-covers-abuse-tokens | a | a 34/300 | a 43/300 | caught |
| 42 | LLM-Tor | 7 (open protocol decision) | d | no fix; open protocol decision | - | not reproducible |
| 43 | LLM-Tor | 8 (found by reading) | d | found by reading; open | - | not reproducible |
| 44 | LLM-Tor | 9 provider-error-saved | a | a 133/300; a 69/300 | a 135/300; a 57/300 | caught |
| 45 | LLM-Tor | 10 moderation-chunks-cut | ag | a 0/300; g 2/3 roots (85, 422) | a 0/300; g 1/3 roots (85) | caught (guided 2/3 vs 1/3, p=0.5) |
| 46 | memberlist | S1 fix-node-state | ab | a 173/198; b pass | a 176/198; b pass | caught |
| 47 | memberlist | S2/S3 fix-retry-self-inc | ab | a 0/198; b pass | a 0/198; b pass | caught |
| 48 | memberlist | S4 fix-random-seq | ab | a 2/198; b pass | a 0/198; b pass | caught (fresh seeds 201-1200: 3/1000 vs 3/1000, p=0.66) |
| 49 | memberlist | S6 data race (#306) | d | a data race: -race on the real World, not DST | - | not reproducible |
| 50 | memberlist | S7 fix-reliable-ack | bc | c 17/300; b pass | c 17/300; b pass | caught |
| 51 | memberlist | S10 fix-s10-lock | b | b pass | b fail | caught (unforced 10/10 wedged without the fix, 0/10 with; the forced arm 9/10, as since stage 1) |
| 52 | memberlist | N2 incarnations not persisted (counted) | b | b fail | b fail | caught (same as old) |
| 53 | memberlist | N3 GossipToTheDeadTime doc gap | d | doc gap, no check | - | not reproducible |
| 54 | memberlist | N4 fix-user-msg-target | ab | a 1/198; b pass | a 1/198; b pass | caught |
| 55 | memberlist | N5 fix-fallback-deadline | b | b pass | b pass | caught |
| 56 | memberlist | N6 fix-meta-fits-packet | ab | a 0/198; b pass; b pass; b fail | a 0/198; b pass; b pass; b fail | caught |
| 57 | memberlist | N7 fix-join-in-flight | ab | a 42/198; b pass | a 48/198; b pass | caught |
| 58 | memberlist | #132 fix-merge-refusal | a | a 21/198 | a 20/198 | caught |
| 59 | memberlist | #149 fix-fallback-deadline (C17) | ab | a 148/198; b pass | a 148/198; b pass | caught |
| 60 | memberlist | #217 fix-join-after-leave | a | a 75/198 | a 75/198 | caught |
| 61 | memberlist | #312 push-pull revives a gone node | ab | b fail; a 6/200 | b fail; a 4/200 | caught |
| 62 | pebble | F1 blob-abort-after-finish | c | c 20/297 | c 28/297 | caught |
| 63 | pebble | F2 checklevels-iter-error | c | c 6/297 | c 3/297 | caught |
| 64 | pebble | F3 blob-rewrite-abort | c | c 1/297 | c 1/297 | caught |
| 65 | pebble | F4 TestOpenAfterFailedManifestSyncLosesNothing | b | b on=pass off=fail | b on=pass off=fail | caught |
| 66 | pebble | F5 TestIngestAndExciseIsAtomicToReaders | b | b on=pass off=fail | b on=pass off=fail | caught |
| 67 | pebble | F6 TestCheckpointAfterFailedOpen(off=empty) | b | b on=pass off=fail | b on=pass off=fail | caught |
| 68 | pebble | F7 background-backoff | c | c 7/297 | c 5/297 | caught |
| 69 | pebble | F8 TestExciseKeepsReferencedValueSizeBelowValueSize | b | b on=pass off=fail; b on=fail off=fail | b on=pass off=fail; b on=fail off=fail | caught |
| 70 | pebble | F9 checkpoint-flush-wal-after-capture | c | c 0/297 | c 1/297 | caught |
| 71 | pebble | F10 TestFailedFlushLeaksNoFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 72 | pebble | F11 TestFailedCheckpointLeaksNoFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 73 | pebble | F12 TestZombieMemtablesNeverNegative | b | b on=pass off=fail | b on=pass off=fail | caught |
| 74 | pebble | F13 manifest-durable-before-marker (+checkpoint) | c | c 2/297 | c 3/297 | caught |
| 75 | pebble | F14 TestOpenErrorWaitsForCompactions | b | b on=pass off=fail | b on=pass off=fail | caught |
| 76 | pebble | F15 TestExciseKeepsDataOnReadError | b | b on=pass off=fail | b on=pass off=fail | caught |
| 77 | pebble | F16 TestFailedCheckpointMarkerLeaksNoFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 78 | pebble | F17 TestMarkerMoveKeepsAMarker | b | b on=pass off=fail; b on=pass off=fail | b on=pass off=fail; b on=pass off=fail | caught |
| 79 | pebble | F18 TestEFOSWaitHonorsContext | b | b on=pass off=fail | b on=pass off=fail | caught |
| 80 | pebble | F19 TestCheckpointOfWALDirOpens | b | b on=pass off=fail | b on=pass off=fail | caught |
| 81 | pebble | F20 TestFailedFailoverOpenLeaksNoFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 82 | pebble | F21 TestFailoverRecoversAfterBothDirsFail | b | b on=pass off=fail | b on=pass off=fail | caught |
| 83 | pebble | F22 TestEFOSGetReportsValueError | b | b on=pass off=fail | b on=pass off=fail | caught |
| 84 | pebble | F23 TestCompactionKeepsDataOnReadError | b | b on=pass off=fail | b on=pass off=fail | caught |
| 85 | pebble | F24 TestCatalogWriteErrorWritesNoDuplicate | b | b on=pass off=fail | b on=pass off=fail | caught |
| 86 | pebble | F25 TestOpenDoesNotBuildOnAnUnsyncedManifest | b | b on=pass off=fail | b on=pass off=fail | caught |
| 87 | pebble | F26 TestCheckpointCatalogSurvivesReopens | b | b on=pass off=fail | b on=pass off=fail | caught |
| 88 | pebble | F27 TestWALCorruptionInLastBlockIsReported | b | b on=pass off=fail; b on=pass off=pass | b on=pass off=fail; b on=pass off=pass | caught |
| 89 | pebble | F28 #6268 (no fix, masked) | d | no fix; masked | - | not reproducible |
| 90 | pebble | F29 TestManifestCorruptionIsReported | b | b on=pass off=fail; b on=pass off=pass | b on=pass off=fail; b on=pass off=pass | caught |
| 91 | pebble | F30 TestCompactionElidingSingleDeleteReturnsReadError | b | b on=pass off=fail | b on=pass off=fail | caught |
| 92 | pebble | F31 TestFailedOpenClosesFailoverWAL | b | b on=pass off=fail | b on=pass off=fail | caught |
| 93 | pebble | F32 TestTableStatsFinishWithCorruptBlobFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 94 | pebble | F33 TestBlobRewriteOfCorruptFileIsReported | b | b on=pass off=fail | b on=pass off=fail | caught |
| 95 | pebble | F34 TestFailedCatalogLoadLeaksNoFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 96 | pebble | F35 TestCheckpointUnderWALFailoverHoldsAPrefix | b | b on=pass off=fail | b on=pass off=fail | caught |
| 97 | pebble | F36 TestCloseWithFailedManifestCloseLeaksNoFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 98 | pebble | F37 TestCatalogMarkerErrorKeepsTheDBOpenable | b | b on=pass off=fail | b on=pass off=fail | caught |
| 99 | pebble | F38 TestCatalogCheckpointMarkerErrorLeaksNoFile | b | b on=pass off=fail | b on=pass off=fail | caught |
| 100 | yamux | 1 reset-is-not-eof | bc | c 6/100; b pass | c 5/100; b pass | caught |

## Step 4: guided runs-to-find (first failing run per root, cap 1000; N6-create cap 200)

| cell | old (ae764e5) | new (e275934) |
|---|---|---|
| raft 6.1 candidate-check-unless-ahead | -, -, -, 145 | 721, -, -, - |
| raft 6.2 bootstrap-log-first | 632, 95, -, 106 | 510, -, 421, 681 |
| raft 6.11 snapshot-boundary-fix | -, -, 151, 196 | -, 688, 749, 361 |
| raft 6.12 snapshot-fallback-needs-log | 768, 601, -, 609 | -, 78, -, 101 |
| raft 6.14 transfer-send-stoppable | -, -, 401, 245 | -, 122, 924, 393 |
| raft 6.17 snapshot-install-rule7 | -, -, -, - | -, -, -, - |
| raft 6.18 config-only-if-stored | 272, 147, 161, 307 | 28, 34, 160, 270 |
| raft 6.20 truncate-sets-last-log | -, -, 803, - | -, -, 963, - |
| raft 6.21 removed-voter-campaigns | -, -, -, - | -, -, -, - |
| raft 6.22 snapshot-read-error-fails | -, -, -, - | -, -, -, - |
| raft 6.23 snapshot-index-only-advances | -, -, -, - | -, -, -, 920 |
| memberlist S2/S3 fix-retry-self-inc | 341, 65, 431, 106 | 26, 258, 665 (rerun after pkill), 106 |
| memberlist S4 fix-random-seq | 140, 169, 884, 23 | 909, 328, 91, 45 |
| memberlist N4 fix-user-msg-target | 93, 17, 144, 83 | 26, 111, 193, 19 |
| memberlist N6 fix-meta-fits-packet | 920, 119, 676, 106 | -, 100, 193, 106 |
| memberlist N6-create (join flood, cap 200) | -, 119, 7, - | -, 54, 28, 123 |
| LLM-Tor 10 moderation-chunks-cut | -, 85, 422 | -, 85, - |
| LLM-Tor token-spent-after-answer | 79, 19, 97 | 5, 44, 62 |
| memberlist #312 mechanism | 1: -, 501: 202, 1001: go test 30m timeout, 1501: stopped by disk guard | not run (disk guard) |

Roots: raft 1/5001/9001/13001; memberlist 1/1001/2001/3001; LLM-Tor 1/100001/200001.
Found roots over the 18 cells run on both kits (70 roots each, excluding #312): old 39, new 40.
