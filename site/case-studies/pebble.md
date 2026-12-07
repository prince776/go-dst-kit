# Case study: cockroachdb/pebble

Pebble is the LSM storage engine under CockroachDB. Writes go to a
write-ahead log and a memtable, flush to sorted tables, and compact
across levels. A MANIFEST file records which tables make up the current
version, and an atomic marker file names the current MANIFEST. Newer
formats add blob files for large values, remote object catalogs,
checkpoints, file-only snapshots, ingest with excise, range keys, and
WAL failover to a second disk. It is the largest system of the
adoptions, and the one with the most findings. It promises that an
acknowledged synced write survives a crash, that reads see a consistent
state, and that errors from the disk are reported, not swallowed.

## 1. How it was put under simulation

**What moved onto the World.** `dstmigrate` did one pass, with a script
of hand edits kept beside it so the migration reruns from the base commit
(upstream `4b082f41`). Every goroutine, lock, timer, clock read, random
draw and file operation Pebble makes goes through a World, and the
simulated disk replaces the file system. Pebble's own test suite passes
on the migrated tree, test by test against the base. The migration also
covered randomness and finalizers, and `dstlint` reports nothing in
the library's code (two lines are excused with `//dst:ok`).

**One workload, W1.** Per seed it draws a configuration (key count,
writers, readers, batch sizes, memtable and level sizes, cache,
compaction concurrency, `BytesPerSync`, format major version, how often
writes use `Sync`, `NoSync` and `ApplyNoSyncWait`) and features (clean
reopen, flush and compact, ingest with and without excise, checkpoints,
snapshots, file-only snapshots, WAL on a second disk with failover,
format ratchets, SingleDelete and Merge, range keys, indexed batches with
iterator refresh, CockroachDB-shaped keys). Writers commit batches. Readers
do `Get`s, snapshots and iterators. An administrator flushes, compacts,
closes, reopens, ingests and checkpoints. A model outside the host keeps
every write at its sequence number.

**Faults.** Crashes, process kills, torn writes, holes, power loss inside
an I/O call, directory changes that survive out of order, ENOSPC and EIO
(including timed failures), errors on directory operations, and silent
corruption (a bit flip or a misdirected 4 KB page) in a separate sweep,
`TestDSTW1Corrupt`.

**Checks.** The harness has numbered checks (C1 and up). Some of them:

| Check | What it requires |
|---|---|
| C1, C2 | recovery: a recovered state is the WAL's batches below some boundary, at least up to the durable floor, with every acknowledged ingest; the same on a clean close and reopen |
| C4, C5 | live reads: a `Get`, snapshot or iterator matches a state that was visible between just before and just after it was created; iterator moves are replayed on a model |
| C6 | a checkpoint opens at the next boot and holds a prefix of the writes, at least to its floor |
| C7 | right after an ingest returns, a `Get` of each ingested key sees it |
| C8 | the quiet run after the fault phase finishes within 60 seconds of simulated time |
| C9 | after a `Close`, every goroutine Pebble started returns within 1 second |
| C10 | `CheckLevels` passes at every boot |
| C12 | a failing background job backs off: no more than 50 `BackgroundError` events from one database within 100 ms |
| C13 | no file of the database's directory stays open after a clean `Close` |
| C15 | corruption is never silent: with the corruption fault, an acknowledged synced write is not missing without Pebble having reported the corruption |

**Planted bugs.** There are 36 plants, each behind a `dstbugs.Bug`
switch, and `TestDSTPlants` runs them with every known fix on. A plant's
sweep must fail, and every failing seed must name one of the plant's
checks. The sweep with no plant (`none`) is the negative case. Examples, with the
seeds that failed in the first plant run (later runs moved them
somewhat as the kit changed): `wal-sync-noop` (C1, 36 of 50 seeds), `replay-partial-batch` (C2, 32 of
50), `snapshot-off-by-one` (C4, 14 of 50), `close-leaks-delete-pacer` (C9,
50 of 50), `fatalf-on-read-eio`, and `replay-past-corruption` (C1, C2 and
C6, 2 of 300 seeds).

## 2. What it found

38 findings, F1 to F38, and a test for one more upstream issue (#6229).
Each fix is a `dstbugs.Fix` switch whose off path is the original code, so
a test fails without its switch and passes with it. "Same on master"
means the code is unchanged on a later upstream commit (f546ea14). Fixes
are not proposed upstream, and nothing has been posted.

"Upstream" below says what the fork found when it later read Pebble's
issues, which it did only after the sweeps were frozen. "None found"
means no matching upstream issue or fix was found. "Already open" means
someone else has reported it.

| # | Bug (kind) | Check or test | Found by | Upstream |
|---|---|---|---|---|
| F1 | blob writer aborts after a failed `Finish`: nil-pointer panic (crash) | W1 seeds | early sweeps | none found; same on master |
| F2 | `CheckLevels` ignores `iter.Error`: EIO reported as corruption | C10 | early sweeps | none found |
| F3 | a failed blob rewrite leaks its rewriter; `Evict` panics (leak, crash) | W1 seeds | early sweeps | none found |
| F4 | `Open` trusts an unsynced MANIFEST after a failed fsync (durability) | `TestOpenAfterFailedManifestSyncLosesNothing` | early sweeps, seed 93 | none found |
| F5 | `IngestAndExcise` is not atomic to readers (consistency) | `TestIngestAndExciseIsAtomicToReaders` | baseline sweeps | none open (#6085, closed, is related) |
| F6 | a checkpoint before the first version edit has an empty MANIFEST | `TestCheckpointAfterFailedOpen` | baseline sweeps | already open: #6254 |
| F7 | a failed flush is retried with no backoff (hot loop) | C12, plant `background-no-backoff` | baseline sweeps | already open: #6139 |
| F8 | excise can make a negative unreferenced value size (accounting) | `TestExciseKeeps…BelowValueSize` (two mechanisms) | baseline sweeps | already open: #5064 |
| F9 | a checkpoint drops a NoSync batch and keeps a later ingest (consistency) | C6 strict | baseline sweeps | already open: #6255 |
| F10 | `syncingFile.Close` leaks the descriptor when its sync fails (leak) | `TestFailedFlushLeaksNoFile` | C13 | none found |
| F11 | `copyCheckpointOptions` leaks the OPTIONS descriptor on error | `TestFailedCheckpointLeaksNoFile` | C13 | already open: #6197 |
| F12 | `ZombieCount` can go negative (metrics) | `TestZombieMemtablesNeverNegative` | baseline sweeps | none found |
| F13 | the marker becomes durable before its MANIFEST (durability; database and checkpoint) | W1 seeds | unordered directory changes | fixed upstream after the base (#5825: `79b311b8`, `15b500fb`) |
| F14 | `Open`'s error path closes the file cache under a running compaction (crash) | `TestOpenErrorWaitsForCompactions` | directory-operation errors | none found |
| F15 | the excise bounds check drops data on a read EIO (data loss) | `TestExciseKeepsDataOnReadError` | timed failures | none found |
| F16 | a checkpoint leaks marker handles on a failed `Move` | `TestFailedCheckpointMarkerLeaksNoFile` | C13 | fixed upstream after the base (`4e40d1dc`) |
| F17 | `Marker.Move` can leave no marker after a crash (durability) | `TestMarkerMoveKeepsAMarker` | unordered directory changes | none found |
| F18 | `WaitForFileOnlySnapshot` ignores its context (hang) | `TestEFOSWaitHonorsContext` | the file-only snapshot workload | none found |
| F19 | a checkpoint of a database with a separate `WALDir` will not open (availability) | `TestCheckpointOfWALDirOpens` | the second-disk workload | none found |
| F20 | failover WAL initialization leaks on three error paths | `TestFailedFailoverOpenLeaksNoFile` | WAL failover | none found |
| F21 | a stuck failover WAL blocks commits forever (hang) | `TestFailoverRecoversAfterBothDirsFail` | WAL failover | none found |
| F22 | a file-only snapshot's `Get` drops a blob value's read error (silent wrong value) | `TestEFOSGetReportsValueError` | the read workload | none found |
| F23 | a compaction succeeds and deletes its inputs after a range-key block read error (data loss) | `TestCompactionKeepsDataOnReadError` | the range-key workload | none found |
| F24 | a catalog write error duplicates a record (reopen fails in invariants builds) | `TestCatalogWriteErrorWritesNoDuplicate` | external ingest | none; #2894 is similar |
| F25 | `Open` builds on an unsynced MANIFEST tail ("fsyncgate"; durability) | `TestOpenDoesNotBuildOnAnUnsyncedManifest` | F4's root, reached a second way | closed as stale: #984 |
| F26 | a checkpoint's catalog is deleted by its first rotation (availability) | `TestCheckpointCatalogSurvivesReopens` | external ingest | none found |
| F27 | a WAL corruption in its last block is read as a torn tail (silent loss) | `TestWALCorruptionInLastBlockIsReported` | the corruption sweep | new |
| F28 | a WAL created before a format ratchet lacks sync chunks | masked | the corruption sweep | already open: #6268 (known, no fix) |
| F29 | MANIFEST corruption is undetected (silent loss) | `TestManifestCorruptionIsReported` | the corruption sweep | closed as stale: #4560 |
| F30 | SingleDelete elision panics on a read error (crash) | `TestCompactionElidingSingleDeleteReturnsReadError` | the 3,000-seed rescore | new; same on master |
| F31 | a failed `Open` leaks the failover log writer | `TestFailedOpenClosesFailoverWAL` | the rescore | new; same on master |
| F32 | table stats spin forever on a corrupt blob file (livelock) | `TestTableStatsFinishWithCorruptBlobFile` | the rescore, corruption half | new; same on master |
| F33 | a failed blob rewrite is never reported and is retried at once (livelock) | `TestBlobRewriteOfCorruptFileIsReported` | the rescore, corruption half | new; same on master |
| F34 | a failed catalog load leaks the data directory handle | `TestFailedCatalogLoadLeaksNoFile` | **guided exploration** | new; same on master |
| F35 | a checkpoint under WAL failover misses records moved to a later segment (F9's second path) | `TestCheckpointUnderWALFailoverHoldsAPrefix` | plain sweeps (C6 strict) | a comment for #6255 |
| F36 | a failed MANIFEST close leaks the marker's directory handle | `TestCloseWithFailedManifestCloseLeaksNoFile` | a plain sweep | new; same on master |
| F37 | a failed catalog marker `Move` removes the catalog file the marker may name: the database never opens again (availability) | `TestCatalogMarkerErrorKeepsTheDBOpenable` | **guided exploration** | new; same on master |
| F38 | the catalog's `Checkpoint` leaks its marker's handle on a failed `Move` or `SyncDir` | `TestCatalogCheckpointMarkerErrorLeaksNoFile` | **guided exploration** | the `Move` half was fixed upstream after the base; the `SyncDir` half is new |

Each finding has a draft for upstream in the fork: F23, F25 (as a comment
on #984), F26, F27, F29 (on #4560), F34, F35 (on #6255), F36, F37, F38,
and a test and candidate fix for #6229, an open issue about WAL failover.
None is posted. Backports of upstream's own later fixes were applied so
sweeps could go past them (for example f546ea14 for #6253, and
`47a8eb6e`).

The first baseline sweeps were scored blind against 13 items chosen from
Pebble's history after the base, and its open issues. They found none.
After the later rounds, which added unordered directory changes, file-only
snapshots, WAL failover, external ingest, silent corruption and a
3,000-seed rescore, they found 7 (one in part). Three more were reachable
but not hit, and three were not applicable or not a bug.

### Notable findings

**Durable writes built on an unsynced record (F25).** Process A writes
`a=1`. The WAL's sync fails, so Pebble stops: `a=1` is readable in the
WAL but never durable. Process B opens and replays `a=1`. Its flush
fails once; meanwhile a move compaction writes a new MANIFEST, and the
retried flush's edit, which makes A's WAL obsolete, is appended to it and
its sync fails. Pebble stops again, still inside `Open`, before it made a
WAL of its own. Process C opens. It reads the MANIFEST with that edit, so
A's WAL is obsolete and there is nothing to replay. `Open` makes no
version edit, so it writes no new MANIFEST. C serves `a=1`, and
acknowledges `b=2` with `Sync`. Power fails. The edit is lost and so is
the WAL's tail. After recovery `b=2` is there and `a=1`, which C had
served, is gone. `logAndApply` relies on recovery to generate a new,
synced MANIFEST after such a failure, and `Open` does that only with its
first version edit. Upstream described this in 2022 (#984) and closed it
as stale. The fix opens with a new MANIFEST. A test scripts the sequence
on in-memory pieces with no simulator.

**A compaction that deletes its inputs (F23).** If the first read of a
range-key block fails, `compact.Iter.First` does not check the iterator's
error. It sees an empty input and returns no error. The interleaving
iterator over the range-key and point iterators keeps its error and its
`Close` returns only the point iterator's, so the compaction's `Finish`
does not see it either. The version edit removes the inputs and adds no
outputs: the event log read `L0 [000061 000066] (12KB) + L6 [000058]
(3.9KB) -> L6 [] (0B)` right after an EIO on a range-key block. The
reproduction on a real disk uses two L0 tables with the same 200 keys and
a range key, a cold cache, and one failing `ReadAt`. `Compact` returns
nil, and a scan finds 0 of the 200 keys. Without range keys, the same
test passes. It was found by the range-key workload with disk errors.

**Directory durability, again (F13, F17).** The marker file that names
the current MANIFEST could become durable before the MANIFEST it names,
and a `Marker.Move` could leave no marker at all after a crash. Both
need directory changes that survive out of order. Upstream fixed the
first after the fork's base, and the simulation found it again once it
could draw unordered directory changes. A synced file in an unsynced
directory can lose its name, and with it its data.

**What only guided exploration reached (F34, F37, F38).** All three are
failures on rare error paths of the remote object catalog: a failed
catalog load, a failed marker `Move`, a failed `Move` or `SyncDir`
in the catalog's checkpoint. They are real bugs, and no plain sweep over
the same windows of seeds hit them. On the five common planted bugs,
guided exploration tied plain sweeps (1,083 runs to the first find
against 1,188, over four first seeds; 7 of 20 finds were forks, three of
them clearly sooner). The rare end is where it paid. A one-push window
(#6229) is outside what guidance can steer to, because it is a window,
not a capped state: lifting the caps made the steering quantity climb
from 77 to 6,465 and it still could not steer the last push.

## 3. On v0.3.0

Every known bug with a deterministic unit test (33 findings and #6229)
is still caught with its fix off. With the fix on they pass, except two
cases that were known before: the second mechanism of F8 fails on Pebble
with every fix (a known base bug with no candidate fix), and with F33's
fix on the retry hits the parked "Release called on a BufferPool with
in-use buffers" case. F1, F2, F3, F7, F9 and F13 have no
plain unit test and still fire in the unfixed sweep (F1 at seeds 4, 19,
32, 36, 39, 42 and 96; F2 at 34 and 71; F13 at 17 and 22). The
baseline passes: 300 seeds of `TestDSTW1` with every fix, 50 seeds of the
corruption sweep, and the sweep with no plant.

Of the 36 plants, 33 pass unchanged. The other three:

- **`checkpoint-no-dir-sync` is caught by 0 of 200 seeds, not 9 to 18 of
  200, by default faults.** v0.3's disk makes a completed fsync of a
  file make its name durable too, including directories above it (as
  ext4 and XFS do). The checkpoint's files are fsynced, so skipping the
  checkpoint directory's own sync loses nothing any more. With
  `disk.fsync-strict` and `disk.torn-bytes` the plant fails C6 again
  (seed 150). It is a result, not a regression, and the plant tests
  nothing under default faults any more. It needs rework or retirement.
- **`singledel-keeps-set`** is caught (38 of 100, by C4, C2 and C17), but
  one seed also fires C1 on a WAL torn tail.
- **`wal-ignore-sync-offset`** is caught by C15 (2 of 200), but its
  switch is never reached: F27's fix, which is in the set of known fixes,
  makes the reader scan its own block instead.

Other changes:

- `disk.dirs-unordered` is enabled in the W1 faults by name, because
  v0.2's `faults.Disk()` included it and v0.3's `PowerLossEffects()` does
  not. This keeps the fork's earlier behaviour exactly.
- Seeds run in worker processes on v0.3. A test that reads simulation
  state back through a shared variable sees zeros. One wiring test did
  that, and now asserts inside the run with `h.Failf`. The assertions are
  the same.
- Two seeds of the corruption sweep (140 and 168 of 300) fail C15 on
  v0.3. Both are torn-tail losses that C15's allowance is designed to
  cover, but the allowance only applies when no sstable (data) was
  corrupted, and both seeds corrupted one as well. The check logic is the
  fork's own and did not change. Seed 168's loss reached the durable
  floor and may be a real catch. Seed 140's may be over-strict. They are
  reported and not changed.

## 4. How to replay

From the fork's checkout. The tests run with `-tags 'dstbugs invariants'`:
one of F24's checks is an assertion in the invariants build.

```sh
go test -tags 'dstbugs invariants' -run '^TestDSTW1$' -dst.seeds=300 -dst.keepgoing .   # the W1 sweep
go test -tags 'dstbugs invariants' -run '^TestDSTW1Corrupt$' .                          # silent corruption
go test -tags 'dstbugs invariants' -run '^TestDSTPlants$' -dst.parallel=2 .             # the 36 plants
go test -tags 'dstbugs invariants' -run '^TestCatalogMarkerErrorKeepsTheDBOpenable$' .  # one finding's test
DSTFIX=open-writes-new-manifest go test -tags 'dstbugs invariants' -run TestOpenDoesNotBuildOnAnUnsyncedManifest .
```

Each finding's test is deterministic error injection, so it needs no seed.
Fix switches are named in the table above and listed as `knownFixes` in
`dst_plants_test.go`, and `DSTFIX` takes a comma-separated list.

## 5. What it left open

The fork's record lists these as open:


- Seed 2130 (C1: an acknowledged synced excise-ingest lost, with the WAL
  on its own disk, after a failed `Open`) is unexplained.
- Seven seeds (53, 113, 150, 365, 430, 703 and 956) replay to different
  histories on different runs, though their draws and yields are
  identical. The cause is in Pebble-side data, not the garbage collector,
  per-processor pools or the harness's maps.
- Seed 1834 ("Release called on a BufferPool with in-use buffers") is
  parked, and may be the blob-rewrite path of F33.
