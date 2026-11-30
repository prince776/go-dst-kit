# stage1-p2

## examples

| cell | failed / seeds | rate (95%) |
|---|---|---|
| blobfs.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| dedupe.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| gcounter.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| heartbeat.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| lease.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| objstore.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| twophase.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| wal.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| workerpool.TestVerifyPlant (no bug) | 0/3000 | 0.0% [0.0, 0.1] |
| blobfs.SwallowUploadError@TestVerifyPlant | 6/3000 | 0.2% [0.1, 0.4]  **<2%** |
| dedupe.InMemorySeen@TestVerifyPlant | 233/3000 | 7.8% [6.9, 8.8] |
| dedupe.SeparateSeenFile@TestVerifyPlant | 952/3000 | 31.7% [30.1, 33.4] |
| gcounter.MergeSum@TestVerifyPlant | 3000/3000 | 100.0% [99.9, 100.0] |
| gcounter.NoFsyncBeforeRename@TestVerifyPlant | 442/3000 | 14.7% [13.5, 16.0] |
| heartbeat.LearnsMembers@TestVerifyPlant | 269/3000 | 9.0% [8.0, 10.0] |
| heartbeat.NoIncarnation@TestVerifyPlant | 701/3000 | 23.4% [21.9, 24.9] |
| heartbeat.NoSeq@TestVerifyPlant | 67/3000 | 2.2% [1.8, 2.8] |
| lease.AbsoluteExpiry@TestVerifyPlant | 59/3000 | 2.0% [1.5, 2.5]  **<2%** |
| lease.ClockFromReply@TestVerifyPlant | 32/3000 | 1.1% [0.8, 1.5]  **<2%** |
| lease.NoDriftMargin@TestVerifyPlant | 31/3000 | 1.0% [0.7, 1.5]  **<2%** |
| lease.NoFencing@TestVerifyPlant | 145/3000 | 4.8% [4.1, 5.7] |
| lease.NoStepDown@TestVerifyPlant | 1379/3000 | 46.0% [44.2, 47.8] |
| lease.ServerForgets@TestVerifyPlant | 95/3000 | 3.2% [2.6, 3.9] |
| objstore.BlindRetry@TestVerifyPlant | 1541/3000 | 51.4% [49.6, 53.2] |
| objstore.NoConditional@TestVerifyPlant | 3000/3000 | 100.0% [99.9, 100.0] |
| objstore.TimeoutAsFailure@TestVerifyPlant | 1552/3000 | 51.7% [49.9, 53.5] |
| twophase.DecideAlone@TestVerifyPlant | 245/3000 | 8.2% [7.2, 9.2] |
| twophase.NoPrepareLog@TestVerifyPlant | 331/3000 | 11.0% [10.0, 12.2] |
| twophase.SendBeforeLog@TestVerifyPlant | 56/3000 | 1.9% [1.4, 2.4]  **<2%** |
| wal.ChecksumDataOnly@TestVerifyPlant | 87/3000 | 2.9% [2.4, 3.6] |
| wal.NoDirSync@TestVerifyPlant | 758/3000 | 25.3% [23.7, 26.9] |
| wal.NoFsync@TestVerifyPlant | 2998/3000 | 99.9% [99.8, 100.0] |
| wal.NoRepairAfterError@TestVerifyPlant | 1502/3000 | 50.1% [48.3, 51.9] |
| wal.NoTruncateTornTail@TestVerifyPlant | 203/3000 | 6.8% [5.9, 7.7] |
| workerpool.AddInWorker@TestVerifyPlant | 1938/3000 | 64.6% [62.9, 66.3] |
| workerpool.CloseEarly@TestVerifyPlant | 3000/3000 | 100.0% [99.9, 100.0] |
| workerpool.ReturnOnError@TestVerifyPlant | 2919/3000 | 97.3% [96.7, 97.8] |

Regressions: 18 (18 as expected).

| guided find | budget | runs to find, by first seed |
|---|---|---|
| examples.blobfs.SwallowUploadError(TestMarksSteer) | 400 | 1:21 1001:19 2001:44 3001:107 |
| examples.lease.ClockFromReply | 1000 | 1:66 1001:1 2001:46 |
| examples.lease.NoDriftMargin | 1000 | 1:125 1001:182 2001:5 |
| examples.twophase.SendBeforeLog | 1000 | 1:59 1001:101 2001:147 |
