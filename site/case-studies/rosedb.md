# Case study: rosedb and its WAL

rosedb is a Bitcask-style key-value store in Go. Every write is a batch
appended to a write-ahead log (the separate `wal` library, rosedblabs/wal); an in-memory index maps each key to its position in the log; a
merge rewrites old segments to reclaim space. It promises durability
with `Options.Sync` (a returned write survives any crash), a prefix of
the writes after a power loss without it, atomic batches, and "the only
items that may be lost are partially written records at the tail of the
last file". This page covers both libraries: several of the findings (1, 3, 10 and
15 among them) are in the WAL.

## 1. How it was put under simulation

**What moved onto the World.** `dstmigrate` did most of it, with a script
of hand edits kept next to it so the migration reruns from the base
commits.

- `wal` and rosedb each take `Options.World`. Nil means the real World.
  With none given, rosedb roots a real World so that absolute and
  relative `DirPath`s keep working.
- Locks, the watcher goroutine, the TTL goroutine, select, context and
  the clock go through the World, and so do `os` file calls.
- `Watch()` returns a `dst.Chan` (`.Raw()` in production).
- Batch IDs came from a snowflake generator that reads the wall clock and
  spins on it when 4,096 IDs fall in one millisecond, which would hang a
  simulation. A local generator with the same layout and the same
  per-batch state runs on the World's clock.
- AutoMerge's cron library runs its own goroutines and timers, so it is
  not migrated. The simulation leaves the cron expression empty, and a
  workload goroutine calls `Merge(true)` at random times, as the cron job
  does.

rosedb's and the WAL's own tests pass on the real World.

**The contract, as the checks name it.**

| Name | Promise |
|---|---|
| D1 | with `Sync` on, once a write returns, it survives any crash |
| D2 | with `Sync` off, a process crash loses nothing, and a power loss leaves a prefix of the writes |
| D3, D4 | `DB.Sync` makes everything before it durable, and `BytesPerSync` bounds what a power loss can take |
| A1 | a batch is all or nothing after any crash |
| R1 | `Open` succeeds after any crash |
| R2 | after recovery the store keeps working and keeps its new writes |
| C1 to C3 | reads are linearizable and byte-exact, iterators are in order and yield each key once, a deleted key reads as not found |
| M1, M2 | `Merge` never changes what reads return, and a crash during or after it loses nothing durable |
| E1 | a second `Open` of an open directory fails |
| E2 | after `Close`, calls return `ErrDBClosed` |

D/A is the name the recovery check gives itself: the recovered state must
be a prefix of the acknowledged writes, at least up to the last durable
one.

**Workloads.** One simulated host runs rosedb and its clients, because
rosedb is a library and its callers die with it. A model outside the host
survives crashes. Each seed draws `Sync` on or off, `BytesPerSync`, small
segments (64 KB to 1 MB, so they roll often), values from empty to about
100 KB (so they span the WAL's 32 KB blocks), and a small key space of 8
to 32 keys. Values encode key, writer and sequence, so every read is
checked byte for byte.

- *Exact mode*: one writer (puts, deletes, batches with commit or
  rollback, `DB.Sync`) and up to three readers. The model knows the exact
  state after every write.
- *Concurrent mode*: two to four writers and readers, checked for
  linearizability and per-key rules across crashes.
- Features that a seed may leave out: `Merge(false)`, `Merge(true)`, clean
  close and reopen, a `Close` racing `Merge(true)`, two merges at once,
  and iterators held open across writes and merges.
- A 5 second fault phase, then a recovery phase where the workload
  finishes, `Merge(true)` runs once, and the full state is checked.

**Faults.** Power loss with torn writes and power loss inside an I/O call
(`faults.PowerLossEffects()`), process kills, directory changes that
survive out of order (`disk.dirs-unordered`), slow fsync, and a separate sweep with disk errors (EIO).

**Planted bugs.** `TestDSTChecksCatchBugs` runs each check against a bug
planted for it, with every known fix on. Examples: `skip-commit-sync` (a
synced commit skips its fsync; the recovery check), `no-sync-on-rotate`,
`buffer-until-sync` (the WAL keeps writes in memory until `Sync`; a
process kill), `merge-copies-stale` (a merge resurrects old values),
`stale-index-update` (the read window check), `scan-skips-first`,
`no-dir-lock` (E1). There are 12 rows. A second set of 5 plants was
written for guided exploration, each a chain of events in one run
(`install-last-not-idempotent`, `rotate-sync-deferred`,
`merged-next-segment-skipped`, `torn-first-chunk-kept`,
`merge-hint-unsynced-multiseg`), with a scripted test that plays the
chain on purpose.

## 2. What it found

15 findings. Findings 1 to 11 came from plain sweeps: the contract, crash,
kill and disk-error sweeps. The fork keeps each fix behind a `DSTFIX`
switch in the `dstbugs` build. Findings 12 to 14 came from a combined
sweep (the workload and faults of the guided-exploration experiments,
with every known fix on), at seed 71 for finding 12 and seed 352 for
finding 14. Finding 15 came from the sweeps on v0.3.0.

| # | Bug | Check that caught it | Faults needed | How often | Upstream status |
|---|---|---|---|---|---|
| 1 | A new segment's directory entry is never fsynced (wal and rosedb). A power loss removes the segment and every synced write in it | D1, `TestNewSegmentDirSync` | power loss; `disk.fsync-strict` on v0.3.0 | 18 of 40 seeds (17 of 40 on v0.3.0) | reported in part: wal #51 (open) |
| 2 | Merge output, hint and marker are never fsynced, then installed over synced data. The next open removes the synced originals and renames the unsynced output in; a power loss keeps the renames and loses the data | M2, D1, `TestMergeOutputDurable` | power loss | 19 of 40 (26 of 40) | reported: rosedb #345 (open) |
| 3 | A torn write at the end of the log makes `Open` fail with `invalid crc`. With a torn header, `Open` panics | R1, `TestTornTailOpens` | power loss that tears a write; `disk.torn-bytes` on v0.3.0 | 19 of 100 (3 of 100) | reported: wal #51 (open) |
| 4 | Iterators race with `Merge(true)`: keys silently missing from a scan, or `segment file N.SEG not found` | C2, `TestIteratorDuringMerge` | none | 40 of 40 seeds | not reported |
| 5 | `Close` racing a merge installs an empty merge: every merged key is lost | D1 and R2, `TestCloseDuringMerge` | none | 9 of 40 (12 of 40) | not reported |
| 6 | `BytesPerSync` does nothing: nothing is synced until a segment rolls or the application calls `DB.Sync` | D4, `TestBytesPerSync` | power loss | 33 of 40 (37 of 40) | not reported (the neighbouring #344 was fixed before the base) |
| 7 | `Open` installs the hint file of a merge that did not finish, so keys are wrong or missing. A `MERGEFIN` created but not yet written makes `Open` fail with `EOF` | R1 and D1, `TestUnfinishedMergeHint` | process kill during a merge | 10 of 40 (11 of 40) | not reported |
| 8 | A finished merge left uninstalled is removed non-atomically: a power loss can keep `MERGEFIN` and lose the hint file, so keys whose latest record is in the new segment vanish | D1; the crash and kill sweeps | power loss | seed 159 of 200 | not reported |
| 9 | A `Merge(true)` that fails reloading (EIO reading the hint file) leaves the database serving an empty or partial index: later reads return `ErrKeyNotFound` | C1, `TestDSTDiskErrors` | disk errors | seed 3 of 50 | not reported. Not fixed |
| 10 | After a failed fsync the WAL appends on ("fsyncgate"). Later synced commits are acknowledged, and a power loss leaves a hole in the log | D/A, `TestDSTDiskErrors` | disk errors | seed 2 of 50 (still seed 2) | not reported. Not fixed |
| 11 | Re-running an interrupted merge install deletes the segments it already installed | D1 and R2, a scripted test | power loss during `Merge(true)`'s install | seed 4 of 50 | reported: rosedb #350, PR #348 (open) |
| 12 | A merge leaves out records that a write during the merge superseded, and the install removes the originals. If that write is unsynced, a power loss loses both versions | `TestScriptedMergeSupersededUnsynced` | power loss | 8 of 40 | not reported |
| 13 | `Open` creates the data directory and never syncs its parent. With unordered directory changes a power loss takes the whole database | `TestScriptedDataDirSynced` | `disk.fsync-strict` and `disk.dirs-unordered` | 3 of 200 | not reported |
| 14 | The merge install renames segments, hint and `MERGEFIN` and syncs only at the end. A power loss can keep `MERGEFIN`'s rename and drop the others | `TestScriptedMergeInstallOrdered` | `disk.dirs-unordered` | 5 of 200 | not reported |
| 15 | Orphaned WAL chunks (the "chimera"): a power loss cuts the log right after a complete first or middle chunk of a multi-chunk record. The reader sees a clean end. After reopen the next record is appended behind the orphans, and the next replay joins them into one record that passes its CRCs. Decoding it panics, or returns a key and value nobody wrote | the crash and kill sweeps; a plain test on the unmodified WAL | power loss that cuts at a page boundary | about 3% of seeds under the crash profiles | not reported. wal #51's last paragraph describes the gap |

"How often" is the earlier rate first, and the v0.3.0 rate in
parentheses where it changed. Findings 1 to 8 and 11 are rosedb or WAL
bugs against the numbered contract above. Of the first 11, 7 had not been
reported upstream; the others overlap open issues. Four have plain Go
tests on upstream's own code, each on its own branch of the fork with no
simulation: 3 (`fix/torn-tail`, with a paired branch in the WAL), 5
(`fix/close-during-merge`), 6 (`fix/bytes-per-sync`, which counts fsyncs
under `strace`), and 7 (`fix/unfinished-merge-hint`). Findings 1, 2 and 8
need a power cut, which a plain test cannot make, so they rest on the
simulation and the code locations. Findings 4, 9 and 10 have no upstream
test.

### Notable findings

**Every key lost by a `Close` racing a merge (5).** `Close` waits for a
running merge, but it reads the "merge running" flag without the lock the
merger sets it under. The merger sets the flag and rotates the log; then
`Close` takes the lock and closes the WAL, which empties its list of
older segments. The merger builds its reader and finds nothing to read.
It writes an empty merge output and a finished marker, and returns nil.
The next `Open` sees the marker, removes every merged segment and installs
the empty output. No error appears anywhere. A plain sweep with no faults
found it (seeds 58 and 190 of 200). A test with two hooks that start a
merge exactly between `Close`'s check and its lock loses all 1,000 keys,
10 of 10 times with `-race`.

**A merge output that was never synced (2).** The merge's data, hint and
marker are written and never fsynced. At the next open the merge
installs over the synced originals: it removes them and renames the merge
output in. A power loss keeps the renames and loses the output's data.
Opening can fail with `EOF`, reading the empty marker. Found by the
contract sweep with no faults but its final power loss, at seeds 1, 3
and 5.

**Real bugs that only the rare combination shows (12 to 14).** Each
needs a power loss after a specific step of a merge's install, with
directory changes that can survive out of order. They are the
bugs that need two faults at the right moment. A scripted case plays each
chain on purpose, fails without its fix on some seeds, and never with it.

**The chimera (15).** Each chunk of a record has its own CRC, and the
reader's end-of-file path returns `io.EOF` with no sign that a record was
in progress. After a cut that lands exactly on a chunk boundary, nothing
is wrong with the file, so the torn-tail fix (which turns half-written
chunks into CRC errors) never fires. The next records go in behind the
orphans. At the next replay the orphaned first chunk and the new record's
chunks are assembled into one buffer, each chunk passing its own CRC.
rosedb then decodes the stale length bytes from the old record. If the
old sizes are large, it panics with `slice bounds out of range`. If
they fit, it returns a key and value that nobody wrote, and the real
post-crash record never appears in the replay.

It is confirmed against upstream with no simulator. A plain test on the
unmodified WAL (rosedblabs/wal master at `9f1a618`) writes an
81,920-byte record, truncates the segment to 32,768 or 65,536 bytes
(a page-aligned prefix), reopens, writes a small record, and replays. It
gets one value of 32,788 bytes (the orphan's 32,761 plus the new
27-byte record) with no error, `Options.Sync` or not. A decode of the
chimera panicked with `slice bounds out of range [:155189257] with
capacity 32768`, the same shape as the simulator's panics at crash seed
20 and kill seed 2. With a different old payload the decode succeeded,
returning a 70-byte key and a 71-byte value nobody wrote. The window per
crash is narrow, but chunk boundaries come every 32 KB block. In the
simulator it is about 3% of seeds under the crash profiles. The
direction of a fix: recovery must treat a first or middle chunk with no
last chunk as a torn tail and truncate there, which is record-level
truncation on the end-of-file path, or the append path must truncate to
the last complete record before writing.

## 3. On v0.3.0

Every known bug is still caught by the check meant for it, and so is
every row of the planted-bug table. Findings 1, 3, 13 and 14 now need a
disk fault that restores a behaviour v0.3's defaults changed.

- **`disk.fsync-strict`** for findings 1 and 13. v0.3's default `Sync` of
  a file also makes its name and the directories above it durable, as
  real file systems do, so a missing directory fsync is hidden. The
  fault gives back the strict behaviour. `disk.data-writeback` is not
  needed: every put in these tests is fsynced.
- **`disk.torn-bytes`** for finding 3. v0.3's `disk.torn` never tears what
  a write appends, so without the fault 0 of 100 seeds tear a write.
- **`disk.dirs-unordered`**, kept at every call site, for findings 13
  and 14. v0.2's disk default included it. v0.3's does not.
  `faults.StrictPOSIX()` contains all three.
- **Finding 15 is new on v0.3.** v0.3's disk cuts an unsynced append at a
  page boundary, and a boundary often lands on a chunk boundary, where
  the older any-byte tear usually left a garbage tail that trips a CRC.
  So a rare case became about 3% of seeds. The two "fixed" sweeps
  (`TestDSTCrashesFixed` seed 20 and `TestDSTKillsFixed` seed 2) are red
  because of it, and it recurs in other sweeps with and without plants.
  It is left unfixed, with the sweeps red.
- Findings 9 and 10 stay unfixed by scope, and `TestDSTDiskErrors` fails
  on them at seed 2. The mechanism of 10 was confirmed again by replay.

The plants' rates stay comparable: the recovery check caught
`skip-commit-sync` on 60 of 100 seeds (54 before), and the read window
check caught `stale-index-update` on 47 (51 before). With a fix on, or a
plant off, the sweep passes, apart from the chimera below.

**Checks that changed.** No check was weakened. The edits restored the
earlier behaviour or fixed test code:

- the dedicated tests of findings 1, 3 and 13 enable the faults above,
  and detect the bugs at the rates in the table;
- `TestCloseDuringMerge` raised its step budget from 10M to 40M, because
  v0.3's histories need more steps (seed 1 with the fix finishes in 15.3M
  steps with no data loss);
- a crash-interception wrapper fails `OpenFile` after the crash, as its
  other post-crash methods do, because a directory sync after the host is
  down fails the run as misuse;
- a check loop reads keys in ascending order, not in map order, because
  map order let the step sequence vary between runs of one seed.

**Guided exploration partly reproduces.** Of four cells that guided
exploration won on the earlier kit version, one reproduces (guided finds
the `merge-hint-unsynced-multiseg` plant at run 242, plain not within
2,700), one flipped to plain, and two were not found by either arm at the
old budget. The comparison is no longer the same benchmark: the disk
defaults moved every seed's history, and the chimera adds panics that
older records never had. The earlier result (guided found the rarest
plants 1.8 to 17 times sooner) is a result of the earlier kit version
until it is rerun at full budget.

## 4. How to replay

From the fork's checkouts (rosedb on branch `v03` for findings 12 to 15
and the v0.3.0 sweeps, with the WAL fork beside it and a
`go.work` that lists both and a go-dst-kit checkout):

```sh
go test -run 'TestDST' .                   # default build: upstream's behaviour; sweeps that avoid the known bugs
go test -tags dstbugs -run 'TestDST' .     # every fix on: full sweeps, one test per finding, the planted bugs
go test -tags dstbugs -run '^TestDSTCrashesFixed$' -dst.seed=20 -dst.v .   # the chimera (finding 15)
go test -tags dstbugs -run '^TestDSTKillsFixed$' -dst.seed=2 -dst.v .      # the chimera again, under kills
go test -tags dstbugs -run '^TestNewSegmentDirSync$' -v .                  # finding 1
go test -tags dstbugs -run 'TestDSTChecksCatchBugs' -timeout 0 .           # every check against its planted bug
DSTFIX=merge-sync DSTBUG=no-sync-on-rotate go test -tags dstbugs ...        # choose fixes and plants by hand
```

Use `GOMAXPROCS=4` or so on a shared machine: the sweeps are CPU-bound.
The flags are `-dst.seeds=N`, `-dst.seed=N` (one seed), `-dst.keepgoing`
(report every failing seed) and `-dst.v` (the event log).

The upstream reproductions are plain `go test -run <test> .` on their
branches (`fix/torn-tail`, `fix/close-during-merge`,
`fix/bytes-per-sync`, `fix/unfinished-merge-hint`). The chimera's plain
tests (`TestChimeraAfterFirstChunk` and the others in a `chimera_test.go`
added to a checkout of rosedblabs/wal master) fail on the unmodified WAL
by design: their assertions state the correct behaviour. That file was
written for the verification and is not committed on a fork branch.
