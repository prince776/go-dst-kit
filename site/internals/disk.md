# The simulated disk

Storage bugs live between what a program wrote and what the disk kept.
The simulated disk widens that gap as far as real filesystems allow.
[The fault model](/reference/fault-model#disk-device-simdisk) has the
exact rules.

## Live, it's just `os`

A running host's disk passes `os`'s contract suite: reads see every
completed write, renames are atomic, and errors are `*fs.PathError`s
wrapping the same `syscall` errors. Only crashes differ.

## Names are relative to the disk's root

A host's processes name files as `os.Root` does: relative to the disk's
root, never absolute, never climbing out with `..`. Every host has a
tree of its own, so no absolute path of the test's machine can mean
anything on it; such a name fails with `path escapes from parent`,
which names the remedy. The root is the process's working directory:
`dst.Getwd(w.FS())` is `"."`, and `dst.Abs(w.FS(), name)` is the name
cleaned (`"data/../wal"` is `"wal"`), so a program that makes its paths
absolute before joining and opening them reaches the same files. In
production both are `os.Getwd` and `filepath.Abs`, unchanged. Code that
branches on `filepath.IsAbs` of the result sees `false` in a simulation;
`os.Chdir` has no World form (dstlint reports it).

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

- **Torn writes:** a file's first lost write may survive in part, the
  way a file system tears one: of the bytes it overwrites, up to a page
  boundary, and nothing of what it appends. On the crash oracle a 4 MiB
  overwrite was left new up to a page boundary on ext4 and XFS, never
  inside a page, and an append was never left in part. A tear at any
  byte is `disk.torn-bytes`, a device that tears a block.
- **An fsync keeps the path:** when a `Sync` makes something durable,
  the disk also makes durable the directory changes that gave it its
  place: a file's own name, and the creation of each directory above
  that isn't durable yet, with every earlier change to those same names
  (`pathOf`). So a later change can be durable while an earlier one in
  another directory is still pending, which is what Btrfs does and is
  the one way the directory journal stops being a prefix. No file
  system the oracle ran on, ext2 and ext4 without a journal included,
  ever lost a fresh directory above something fsynced. `disk.fsync-strict`
  turns it off: POSIX's minimum.
- **Holes:** in some seeds a crash writes a file's unsynced pages back
  out of order, as ext4's `data=ordered` and XFS do. A page of what was
  durable holds its old or its new content, each on its own, so a later
  overwrite can survive without an earlier one and a recycled log file
  can show a page of old records. What the writes appended survives up
  to a page boundary: those file systems put data on the disk before the
  size that covers it, so an appended page is never missing before one
  that is there and never reads as zeros.
- **A writeback-mode file system** (`disk.data-writeback`, off unless a
  test enables it by name): the same crash where the size can reach the
  disk before the data (ext4 `data=writeback`, ext2). The file is its old
  or its new size and every page is old or new on its own, so appended
  pages can read as zeros inside the size. This was `disk.holes` before
  it was narrowed to what the default file systems do; both are checked
  against real file systems by the [crash oracle](/reference/fault-spec#the-crash-oracle).

Ordered mode without `disk.holes` is stricter than real ext4
`data=ordered`: it keeps a prefix of everything in issue order, while
the oracle saw ext4 commit later directory changes (after an `fsync` of
another file) with earlier in-place overwrites still unwritten. Only
newly allocated data is written before the commit that names it. With
`disk.holes`, which the default mix draws in two thirds of the seeds
with disk faults, that state is reachable.
- **Directory ordering:** a crash keeps a prefix of the unsynced
  directory changes, as a journal does (ext4 and XFS on the oracle).
  With `disk.dirs-unordered`, off unless a test enables it, changes
  survive independently (still a prefix per name) and a directory `Sync`
  covers only its directory: a file system without a journal. The
  oracle saw ext4 without one keep a later create and lose earlier
  ones, and also lose a whole fsynced file to `e2fsck`, which nothing
  here models.
- **Power loss inside an I/O call:** mid-`Write`, mid-`Sync`, mid-rename.

A **kill** keeps the page cache, but a later power loss may still lose
it. That pair catches a process that trusts data a killed predecessor
never synced: the data reads back fine until the power goes.

## How disks fail while running

`disk.errors` and `disk.full` fail the way Linux does:

- **A full disk stays full** until the faults stop or space is freed. A
  write that doesn't fit writes what fits and fails with `ENOSPC`.
- **A failed fsync loses the data for good.** The writes pending when
  that `Sync` started stay readable until a crash, then are gone, and the
  *next* fsync succeeds, as on Linux (PostgreSQL's "fsyncgate", 2018), so
  retrying the fsync is a bug. Writes made while it was failing, and
  other files' writes, are unaffected ([fsync-error-forgets]).
- **Reads, writes and directory operations can fail with `EIO`**, doing
  nothing, after 1ms to 1s (drawn per seed), so retrying without backoff
  is slow, not free.

With gray failure, some disks **stall**: operations block for up to the
fault phase, then carry on.

## Concurrent use

Without a crash the disk is the `os` package's file system, one
operation at a time:

- **It behaves like `os`** ([behaves-like-os]): the file-system contract
  suite passes against both, including the cases where `os` isn't POSIX.
  `Rename` onto an existing directory fails with `EEXIST`, as
  `os.Rename` does on every platform (`rename(2)` would replace an empty
  one).
- **A write is one step** ([append-is-atomic]): Writes through
  `O_APPEND` handles, or through one shared handle, never land at one
  offset, however many goroutines write at once and whether or not the
  disk stalls them; each takes the file's end, or the handle's offset,
  when it writes, as Linux's inode lock does.
- **Every operation is one step** ([linearizable]): whatever goroutines
  use the disk at once, what they see is what the same operations give
  run one at a time, in an order that keeps each before those that
  started after it ended. This holds on a disk that stalls, is slow or
  fails operations too, where a failed operation did nothing.

[How the models are checked](/internals/models) says how these are
tested, and what the checks found.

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
