# Case study: wal-g

wal-g is a backup and restore tool for PostgreSQL (and other databases),
written in Go. For PostgreSQL it does three jobs. It archives write-ahead
log (WAL) segments as Postgres finishes them (`wal-push`), and hands them
back during recovery (`wal-fetch`, with a prefetcher). It takes base
backups, full or delta, and publishes each one by writing a sentinel object
last (`backup-push`), and it restores them (`backup-fetch`). And it applies
retention (`delete retain`, `delete before`, `delete garbage`) and marks
backups permanent (`backup mark`). Its promise is the one every backup tool
makes: what it reported as archived or complete can be restored, and
retention never removes something still needed.

## 1. How it was put under simulation

The fork is on branch `dst`, based on upstream commit `aad674e3`. The kit is
vendored at `.dstkit` and wired in with a `replace` directive. The fork pins
the kit by commit (`4b7d536`) and has not been rerun against the tagged
v0.3.0.

**The real code runs.** The harness calls wal-g's production functions:
`HandleWALPush`, `HandleWALFetch` and the prefetcher, the backup pipeline
(name reservation, bundle, composers, `pg_control`, label tar, metadata,
sentinel last), `FetchBackupOld` and its extraction retries, and the delete,
mark and delta-selection handlers. The functions it calls sit just below the
cobra shells that call `tracelog.Fatal`. Fakes stand only at the storage
boundary and at Postgres:

- **Storage.** An in-memory object store whose every method is a fault point
  (`put`, `get`, `head`, `list`, `delete`, `copy`, and a cut in the middle
  of a body). The second backend is wal-g's real `fs` storage on the
  archive host's own simulated disk, reached from the restoring host through
  a service, so power loss exercises its tmp file, fsync, rename and
  directory fsync path for real.
- **Postgres.** A fake server writes 1 MiB self-identifying segments with
  Postgres' durability choreography (fsync the segment, mark it `.ready`,
  recycle after a checkpoint), and writes relation files whose content says
  which version it is, so a restore can be compared byte for byte. An
  archiver runs `HandleWALPush` per ready segment, like `pgarch`.
- wal-g's production defaults are installed first, and each
  simulation-scale knob is commented with its production value.

**Faults.** The kit's defaults: host power loss, link cuts, pauses and
resets, and disk errors (fsync, write, read, no space, directory fsync,
close), torn writes, holes, stalls and a data-writeback mode. Strict-POSIX
directory fsync is turned on where a finding needs it.

**Workloads.** WAL archiving and fetch with prefetch, on both backends. A
timeline fork, where a re-initialized primary writes the same segment names
with different content. Base backups, with composer variants, a relation
changing under the walk, and a crash at each of nine stages followed by a
same-name push. Restore, including a crash after a successful restore and a
persistent read failure on one payload tarball. Delta backups, with a
chain. Retention running concurrently with pushes, and `backup mark`
running concurrently with retention. Four configurations of "who waits for
the WAL to be archived" (a standby with and without
`archive_mode=always`, a primary, and `--wait-for-archive`).

**Checks.** Some of the central ones:

| Check | What it catches |
|---|---|
| every acknowledged segment is archived byte-identically (after a last power-off) | lost or corrupt acknowledged WAL |
| wal-fetch returns the segment Postgres wrote | a corrupt or short fetch, including from the prefetch cache |
| an acknowledged object is never replaced by different content | split-brain overwrites |
| every committed backup restores to the snapshot its commit recorded | a hollow or wrong backup |
| a backup listed complete restores to consistency from the archive | a backup whose WAL never arrived |
| no kept backup loses a base it depends on | a broken delta chain |
| the `LATEST` pick restores the latest committed backup | the wrong backup chosen by the user's nameless fetch |
| a restore that reports success is byte-exact; a failure is loud and bounded | a half-extracted tree reported as done |
| every started push finishes; no leaked file handles after a failed push | hangs and handle leaks |

Each check has a planted bug (behind the `dstbugs` build tag) that it
catches, and a check with no plant is not trusted. The plant battery shows
which check fires for which plant. For example, the archive-identity check
catches a compressor that skips its flush, and the restore check catches an
extraction that swallows its error in 8 of 8 seeds.

## 2. What it found

14 numbered findings (F1 to F14), where F2 has two parts, plus a related
handle leak (H2) and one note about the simulation itself (F9). Each is in
the fork with its trace and a red reproducer. A fix for each is behind a
`DSTFIX` switch where one has been built; with the switch off the code is
byte for byte upstream's. Nothing has been reported upstream.

### Data loss

| # | Bug | Faults needed | Why it is legal | Conditions |
|---|---|---|---|---|
| F1 | An acknowledged WAL segment is lost. With the overwrite guard on, a retry finds an object whose rename was never made durable, sees equal content and acknowledges it. A power loss then drops the rename, and Postgres never archives the segment again. | a directory fsync that fails with EIO, then a power loss | a failed directory fsync leaves the rename non-durable on real file systems, as a failed file fsync does | `WALG_PREVENT_WAL_OVERWRITE=true` and the `fs` backend |
| F2b | The background uploader sends `.history` files without the overwrite guard, so a split-brain primary replaces a timeline history | a re-initialized primary on the old timeline | none beyond a split-brain, which the guard exists for | default settings (upload concurrency above 1) |
| F2a | The overwrite guard is check-then-put: two concurrent same-name pushes both pass the check and both put, so an acknowledged segment is replaced | two writers of one name | none | guard on; with the guard off, last writer wins by design |
| F11 | A retention run during a backup push deletes the uploading backup's payload by name order. The push then publishes its sentinel and reports success, and the archive lists a hollow backup. Restore fails loudly, but a nameless `backup-fetch` lands on it. | none beyond the overlap | retention and a push are separate processes with no coordination | an in-flight backup named older than a committed newer one |
| F12 | A retention run during a delta push deletes the delta's base. The delta publishes, and the archive lists a delta whose chain names a deleted base. | none beyond the overlap | the same | an in-flight delta with a newer full backup committed |
| F13 | `backup mark` concurrent with `delete retain 2`: the delete judges permanence from a snapshot taken at command startup, and deletes the backup the operator just marked permanent. Or a mark that straddles the delete leaves a permanent delta whose base is gone. | none beyond the overlap | the same | `retain 2` or wider |

F11, F12 and F13 have one root: deletion has no notion of in-flight
operations. Sequential mark-then-delete is green, so the checks do not fire
on the documented flow.

### Loss at restore and recovery

| # | Bug | Faults needed | Why it is legal |
|---|---|---|---|
| F4 | On a standby without `archive_mode=always`, `backup-push` without `--wait-for-archive` lists a backup complete while its WAL is not archived. If the WAL source is lost for good, the listed backup can never reach consistency. | loss of the WAL source after the first commit | upstream documents the no-wait window. This is a candidate for documentation or defaults, not a defect claim. With the flag, 20 of 20 seeds are green; without it, 20 of 20 are red. |
| F8 | The prefetch cache is published without an fsync and validated only by size and four magic bytes. After a crash a full-size file with a zeroed or stale tail can reach Postgres as a WAL segment. | power loss on a file system where size commits before data (`data=writeback`, delayed allocation, lying caches) | a real property of those file systems |
| F10 | Restore fsyncs every file it writes but never a directory it creates, so on a POSIX-strict file system a power loss after "successful" `backup-fetch` can lose the restored tree. | power loss after success, strict fsync | POSIX allows it, and ext4 and XFS behave that way |

### Crashes and low-severity findings

| # | Bug | Severity |
|---|---|---|
| F6 | The rating tarball composer panics on a pack error where the regular composer fails the push. A read error while packing crashes wal-g instead of failing `backup-push`. | crash, not data loss |
| F5 | `wal-fetch` delivers a zero-byte archive object as a successful fetch of a short segment, where prefetch checks the size. Postgres rejects it. | low: who reports the error |
| F7 | The BULK WAL-metadata folder resolves from the working directory, not `WALG_PG_DATA`. Postgres runs `archive_command` in the data directory, so it bites only in daemon mode or manual runs. | low |
| F3 | The `.partial` and segment ASM-marker keys collide. Verified by reading, not reproduced: the workload makes no `.partial` files. | candidate |
| F9 | The WAL-delta flush ranges Go maps, so a seed does not replay. Not a user-visible bug. A fix keeps seeds replayable. | simulation note |
| F14 | `UploadPgControl` returns without closing `pg_control` when its copy fails, so every failed push leaks a handle. | **low** |
| H2 | The `fs` storage's `CopyObject` leaks its source handle on its error path. | **low** |

F14 and H2 are the same kind of defect: an error path skips its `Close`.
They are low severity because the leak only builds up in a long-lived
process, and no wal-g mode is one. `backup-push` and `catchup-push` are
one-shot commands, so the operating system reclaims the handle at exit. The
daemon serves WAL push and fetch only. It would matter to a library
embedder or an in-process retry loop.

### Notable findings

**An acknowledged WAL segment that was never durable (F1).** The `fs`
backend writes a tmp file, fsyncs it, renames it and fsyncs the directory.
In the failing seeds the directory fsync fails with EIO, so the push
fails, and Postgres asks again. The retry's overwrite guard downloads the
object under its final name, finds it equal, logs "already archived with
equal content, skipping" and returns success. `archive_command` exits 0,
and Postgres marks the segment archived. A power loss drops the rename. The
segment is gone and will never be sent again. The guard cannot tell a
durable equal object from one that is about to vanish. The candidate fix
makes the guard re-put instead of skip, which restores durability before it
acknowledges. With the guard off there is no loss, so the guard is load
bearing, and the fix keeps it.

**A retention run that empties a backup while it uploads (F11).** A backup
uploads its payload, then its sentinel last. A `delete retain` that runs
meanwhile lists the objects, compares names, and deletes the uploading
backup's payload, which is older by name than its target. The sentinel
lands afterwards, the push reports success, and the archive holds a listed
backup with nothing in it. Restore fails loudly with "Expect pg_control
archive, but not found". The nameless `backup-fetch` picks the newest
backup by modification time, which is the hollow one (3 of 3 seeds). The
trigger needs an in-flight backup named older than a newer committed one,
so a stalled push or concurrent backup sources, not a single sequential
source.

**A permanent backup deleted by a retention run (F13).** `backup mark
--permanent` rewrites the backup's `metadata.json`. `delete retain` builds
its view of which backups are permanent once, at startup, and never
re-reads it. A mark that finishes after the delete command starts but
before its own listing sees the backup is lost: the run deletes the backup
whose metadata says it is permanent, and both commands report success. A
sequential mark followed by a delete is green (4 of 4 seeds), and the
scenario fails 12 of 12 seeds, so the checks fire only on the overlap.

**A backup listed complete with no WAL (F4).** This is the one finding that
is documented behaviour. A standby with no archiver does not wait, so the
sentinel lands before the WAL does. Measured per committed backup over 10
clean seeds: 68 of 70 commits unarchived at commit with no flag, and 10 of
10, 54 of 54 and 54 of 54 archived on the other three configurations (the
flag, a primary, and `archive_mode=always`). The failure needs the standby
to be the only archiving path.

## 3. Limits

An independent scoring ran the suite against a list of 36 known upstream
correctness bugs, fixed and open. The method was to re-insert each bug (revert
its fix, or put the mechanism back by hand) and run the tests that reach it,
without editing any check, workload or harness.

- **11 of 36 were caught.** Of the 36, 15 are not reached (the code is not
  on a path the suite drives) and 2 are not applicable (the mechanism is
  absent from the tree, or no longer possible). That leaves **19 reachable
  entries, and 11 of those 19 were caught.**
- **8 were reached and run but not caught.** The mechanism fired, but a
  later layer masked it, no check consumed the result, or the only harm is a
  hang or a leak that the run's end hides.

The scoring was done before the harness round that followed it. That round
added a selection check (`LATEST` against intent), drives the real name
reservation, adds liveness and open-file accounting on every pushing
workload, and puts a fault window around restore. The last two found F14,
and the first confirmed H2. The suite has not been rescored since, so the
11 and 19 above do not include them.

The gaps that remain, as categories:

- **Storage backends other than the in-memory store and `fs`.** S3, GCS and
  the multistorage layer are not driven, so retry classifiers, per-key
  delete errors, chunking and stalled connections are untested. A fake
  HTTP-level S3 is designed and not built.
- **Stream backends.** The PostgreSQL suite drives no stream fetch.
- **Data races.** The kit runs one goroutine at a time, so a race on a map
  or a counter cannot show. That class needs a real-World `-race` lane.
- **Production entry points that are still mirrored.** The real name
  reservation and the restore path are driven. The push itself goes through
  a harness copy of the handler and not `HandleBackupPush`, and some
  production wiring (the liveness watcher on the server connection, the
  newer unwrap path) is not reached. Driving the real handlers is designed
  and not built.
- **Workload shapes never drawn.** Delta backups combined with the rating
  composer, and promotion combined with WAL-delta.
- **Paths excused on purpose.** `tracelog.Fatal` and `os.Exit` paths are
  not driven. The one exception is the delta configurator, whose base
  sentinel read is served without faults. Encryption is not used. The
  object store is correct and in memory, so real S3 consistency quirks are
  not modeled.
- **Seed counts.** Most results are 8 to 40 seeds. "Not reproduced at 150
  seeds" for restore and retention means exactly that, not "safe".

## 4. How to replay

From the fork's checkout, on branch `dst`:

```sh
go test ./dst/walgsim/                                          # the whole sweep; red reproducers fail by design
go test ./dst/walgsim/ -run '^TestWalArchiveFSFaultsF1$' -dst.v # F1
go test ./dst/walgsim/ -run '^TestRetainHollowRace$'            # F11
go test ./dst/walgsim/ -run '^TestMarkDeleteScenario$'          # F13
go test -tags dstbugs ./dst/walgsim/ -run 'ChecksCatchTheirBugs' -v   # every check against its planted bug
DSTFIX=wal-overwrite-guard-repairs-durability go test -tags dstbugs \
  ./dst/walgsim/ -run '^TestWalArchiveFSFaultsF1$' -v           # F1 with its fix
```

The flags are `-dst.seeds=N`, `-dst.seed=N` (one seed), `-dst.keepgoing`
and `-dst.v`. The records are in the fork's `dst/DST.md` (checks, harness,
findings), `dst/UPSTREAM-DRAFTS.md` (each finding's trace) and
`dst/PROGRESS.md`.
