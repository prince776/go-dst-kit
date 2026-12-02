# The simulated disk

Storage bugs live between what a program wrote and what the disk kept.
The simulated disk widens that gap as far as real filesystems allow.
[The fault model](/reference/fault-model#disk-device-simdisk) has the
exact rules.

## Live, it's just `os`

A running host's disk passes `os`'s contract suite: reads see every
completed write, renames are atomic, and errors are `*fs.PathError`s
wrapping the same `syscall` errors. Only crashes differ.

## Two layers: the page cache and the platter

Each file has a **written** state (the page cache, which reads see) and
a **durable** one (the platter, which a crash keeps). `Sync` copies the
first to the second. A crash discards what wasn't durable, mostly.

Directories split the same way: creates, links, renames and removes are
durable only after `dst.SyncDir`, which is how the quickstart's synced
file vanished.

## What a crash keeps

Each seed picks a mode:

- **Ordered** (like ext4's default `data=ordered`): writes reach the disk
  in issue order, and any `Sync` commits everything before it.
- **Harsh** (like ext4 `data=writeback`, or XFS): each file's unsynced
  writes survive independently, and a `Sync` covers only its own file.

On top of either:

- **Torn writes:** a file's first lost write may survive in part.
- **Holes:** in some seeds a crash writes unsynced pages back out of
  order, so a file can end in zeros past what reached the disk, or show a
  page's *older* content (a recycled log file's old records).
- **Directory ordering:** a crash normally keeps a prefix of the unsynced
  directory changes. In half the seeds with disk faults, changes survive
  independently (still a prefix per name) and a directory `Sync` covers
  only its directory, like XFS's delayed logging under load.
- **Power loss inside an I/O call:** mid-`Write`, mid-`Sync`, mid-rename.

A **kill** keeps the page cache, but a later power loss may still lose
it. That pair found pebble bugs where the next process trusted data the
dead one never synced.

## How disks fail while running

`disk.errors` and `disk.full` fail the way Linux does:

- **A full disk stays full** until the faults stop or space is freed. A
  write that doesn't fit writes what fits and fails with `ENOSPC`.
- **A failed fsync loses the data for good.** It stays readable until a
  crash, and the *next* fsync succeeds, as on Linux (PostgreSQL's
  "fsyncgate", 2018), so retrying the fsync is a bug.
- **Reads, writes and directory operations can fail with `EIO`**, doing
  nothing, after 1ms to 1s (drawn per seed), so retrying without backoff
  is slow, not free.

With gray failure, some disks **stall**: operations block for up to the
fault phase, then carry on.

## Several disks, silent corruption

A host can mount several disks (`dsttest.Mount("wal")`), which lose,
tear and fill independently. Renames between them fail with `EXDEV`, as
on Linux.

`disk.corrupt` (not in `DefaultFaults()`) silently flips a byte now and
then, or gives a page another page's content; use it only for systems
that checksum. `h.OnCorrupt` reports each corruption, so the test can
tell a reported loss from bad data passed as good.

## Why this shape

Every rule is real filesystem behaviour, and the model stops there: a
synced file's data never vanishes unless its name does, and no rename is
half-done. So a reported bug is never a simulator artifact.
