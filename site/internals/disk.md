# The simulated disk

Storage bugs are bugs about the gap between what a program wrote and what
a disk kept. The simulated disk is built to make that gap as wide as real
filesystems allow, and no wider. The exact rules are in [the fault
model](/reference/fault-model#disk-internal-simfs); this page explains
the model behind them.

## Live, it's just `os`

While a host is running, its disk behaves exactly like the `os`
package: the same contract suite runs against both. Reads see every
completed write, renames are atomic, errors are `*fs.PathError`s wrapping
the same `syscall` errors. All the interesting behaviour is in what
happens at a crash.

## Two layers: the page cache and the platter

Every file has two states: what's been **written** (in the page cache,
visible to reads) and what's **durable** (on the platter, kept by a
crash). A write updates the first. A `Sync` copies the file's written
state to its durable state. A crash throws away everything that wasn't
durable, mostly.

Directories have the same split. Creating, linking, renaming and removing
are changes to a directory, and they're durable only once that directory
is synced (`dst.SyncDir`). That's why the quickstart's file vanished
with its synced data: the data was durable, but the name that pointed to
it wasn't.

## What a crash keeps

Real filesystems differ in what survives, and POSIX allows a lot. Each
seed picks a behaviour:

- **Ordered mode** (like ext4's default `data=ordered`): writes reach the
  disk in issue order, and any `Sync` commits everything before it.
- **Harsh mode** (like ext4 `data=writeback`, or XFS): each file's
  unsynced writes survive independently, and a file's `Sync` covers only
  its own data.

On top of either mode:

- **Torn writes:** the first lost write of a file may survive in part.
- **Holes:** in some seeds a crash writes a file's unsynced data back out
  of order, page by page, so a file can end in zeros past what reached the
  disk, or show its *older* content in a page that didn't make it. That's
  how a recycled log file shows old records.
- **Directory ordering:** directory changes normally form one ordered
  journal, and a crash keeps a prefix of the unsynced ones. In half the
  seeds with disk faults they don't. Each change survives on its own
  (still a prefix per name), and a directory `Sync` covers only that
  directory. XFS's delayed logging behaves this way under load.
- **Power loss inside an I/O call:** power can fail in the middle of a
  `Write`, a `Sync` or a rename.

A **kill** is different from a power loss. The host stays up, so the page
cache survives: every completed write is still there, still unsynced. A
later power loss may still lose it. This combination, a kill followed by a
power loss, found real bugs in pebble: the next process trusted data the
dead one never synced.

## How disks fail while running

With `disk.errors` and `disk.full` enabled, the disk returns errors the
way Linux does:

- **A full disk stays full** until the faults stop: writes that don't fit
  write what does and fail with `ENOSPC`, and freeing space makes room.
- **A failed fsync loses the data for good.** The writes stay readable
  until a crash, which loses them, and the *next* fsync succeeds. Linux
  marks the pages clean after a writeback error and reports it once
  (PostgreSQL's "fsyncgate", 2018). Retrying the fsync is the bug this
  catches.
- **Reads, writes and directory operations can fail with `EIO`**, doing
  nothing. Failing takes time (1ms to 1s, drawn per seed), so a retry loop
  without backoff is slow rather than free.

With gray failure on, some disks **stall**: every operation blocks for up
to the fault phase, then carries on. That's the failure that disk-stall
detectors and WAL failover exist for.

## Several disks, silent corruption

A host can have several disks (`dsttest.Mount("wal")`), each with its
own random streams, so a WAL disk and a data disk lose, tear and fill
independently. A rename between them fails with `EXDEV`, as on Linux.

`disk.corrupt` (not in `DefaultFaults()`) flips a byte now and then, or makes
one page take another page's content, with no error. Turn it on only for
systems that checksum their data. `h.OnCorrupt` tells the test what was
corrupted, so it can tell a loss the system reported from one it let
pass as good data.

## Why this shape

Each rule is something a real filesystem does. A test that fails under
the model fails because of something your code can meet in production.
The model also stops at what's real: a synced file's data never vanishes
unless its name does, and a rename is never half-done. A bug the
simulation reports is a real bug, not a simulator artifact.
