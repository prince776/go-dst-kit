# The simulated disk

Storage bugs live in the gap between what a program wrote and what the
disk kept after a crash. The simulated disk makes that gap as wide as
real file systems make it, and no wider. [The fault
model](/reference/fault-model#disk-device-simdisk) has the exact rules.

## While it runs, it is just `os`

While its host is running, the simulated disk passes the same contract
suite as the `os` package. Reads see every completed write, renames are
atomic, and errors are `*fs.PathError` values wrapping the same
`syscall` errors. Only crashes differ.

## Names are relative to the disk's root

A host's processes name files the way `os.Root` does: relative to the
disk's root, never absolute, and never climbing out with `..`. Every
host has a file tree of its own, so an absolute path on the test's
machine can't mean anything on a simulated host. Such a name fails with
`path escapes from parent`, which names the remedy.

The root is the process's working directory, until it moves: each
simulated process has one of its own, as a real OS process does —
`dst.Getwd(w.FS())` returns it (`"."` at first, or the start directory
`dsttest.Dir` gave it), `dst.Chdir(w.FS(), dir)` moves it, and every
relative name the process's FS calls take resolves against it.
`dst.Abs(w.FS(), name)` returns the name joined against it, cleaned
(`"data/../wal"` becomes `"wal"`, or `"data/wal"` after a Chdir to
`"data"`). A program that makes its paths absolute before joining and
opening them therefore reaches the same files. In production these are
`os.Getwd`, `os.Chdir` and `filepath.Abs`, unchanged — the working
directory is the process's, as os's is. Code that branches on
`filepath.IsAbs` of the result sees `false` in a simulation. dstlint
substitutes `os.Chdir` with `dst.Chdir(w.FS(), dir)`.

## Two layers: the page cache and the platter

Each file has two states:

- the **written** state, which stands for the page cache and is what
  reads see;
- the **durable** state, which stands for the platter and is what a
  crash keeps.

`Sync` copies the written state to the durable one. A crash throws away
what wasn't durable, with the exceptions below.

Directories have the same two layers. Creates, links, renames and
removes become durable only after `dst.SyncDir`. That is how the
quickstart's synced file lost its name.

## What a crash keeps

A crash never changes data that a completed `Sync` covered. What it does
to data that was not yet durable depends on the crash mode, which each
seed picks:

- **Ordered** (like ext4's default, `data=ordered`): writes reach the
  disk in the order they were made, and any `Sync` commits everything
  before it.
- **Harsh** (like ext4 with `data=writeback`, or XFS): each file's
  unsynced writes survive independently, and a `Sync` covers only its
  own file.

On top of either mode, these effects apply:

- **Torn writes.** A file's first lost write may survive in part, the
  way a file system tears one. Of the bytes it overwrites, it keeps a
  prefix up to a page boundary, and of what it appends, nothing. A tear
  at any byte, as a device that tears a block would leave, is the
  separate `disk.torn-bytes` fault.
- **An fsync keeps the path.** When a `Sync` makes a file durable, the
  disk also makes durable the directory changes that gave the file its
  place: its own name, and the creation of each directory above it that
  isn't durable yet, along with every earlier change to those same
  names. So a later change can be durable while an earlier change in
  another directory is still pending, which is what Btrfs does.
  `disk.fsync-strict` turns this off and leaves only what POSIX
  promises.
- **A removed directory keeps its moves.** When a `Sync` makes the
  removal of a directory durable, the disk makes durable with it the
  moves and removals that emptied the directory. A file moved out is
  never lost with the directory it left.
- **Holes.** In some seeds, a crash writes a file's unsynced pages back
  out of order, as ext4 with `data=ordered` and XFS do. Each page of
  what was durable holds its old or its new content, independently. A
  later overwrite can survive without an earlier one, and a recycled log
  file can show a page of old records. What the writes appended
  survives up to a page boundary. Those file systems put data on the
  disk before the size that covers it, so an appended page is never
  missing before one that is there, and never reads as zeros.
- **A writeback-mode file system** (`disk.data-writeback`, off unless a
  test enables it by name). This is the crash of a file system that can
  write a file's size before its data, such as ext4 with
  `data=writeback`, or ext2. The file has its old or its new size, and
  every page is old or new on its own, so appended pages can read as
  zeros inside the file.
- **Directory ordering.** A crash keeps a prefix of the unsynced
  directory changes, as a journal does. With `disk.dirs-unordered` (off
  unless a test enables it), changes survive independently, though still
  in order for each name, and a directory `Sync` covers only its own
  directory. That is how a file system without a journal behaves.
- **Power loss inside an I/O call:** in the middle of a `Write`, a
  `Sync` or a rename.

Ordered mode without holes is stricter than real ext4 with
`data=ordered`. It keeps a prefix of everything in the order it was
made, while ext4 can commit later directory changes (after an `fsync`
of another file) with earlier in-place overwrites still unwritten. Only
newly allocated data is written before the commit that names it. The
holes effect makes that state reachable, and the default mix draws it
in two thirds of the seeds that have disk faults.

Each of these effects is checked against crashes of real file systems.
The [fault specification](/reference/fault-spec#disk-faults) gives the
evidence for each.

A **kill** keeps the page cache, but a later power loss may still lose
it. This pair catches a process that trusts data its killed predecessor
never synced: the data reads back fine until the power goes.

## How disks fail while running

With `disk.errors` and `disk.full`, a disk fails the way it does on
Linux:

- **A full disk stays full** until the faults stop or space is freed. A
  write that doesn't fit writes what fits and then fails with `ENOSPC`.
- **A failed fsync loses the data for good.** The writes that were
  pending when that `Sync` started stay readable until a crash, and are
  gone after it. The *next* fsync succeeds, as on Linux, so retrying the
  fsync is a bug (this behaviour became known through PostgreSQL's
  "fsyncgate" in 2018). Writes made while the fsync was failing, and
  other files' writes, are unaffected ([fsync-error-forgets]).
- **Reads, writes and directory operations can fail with `EIO`** and do
  nothing. They fail after 1ms to 1s, drawn per seed, so retrying
  without backoff is slow, not free.

With gray failure, some disks **stall**: operations block for up to the
length of the fault phase, then carry on.

## Concurrent use

Without a crash, the disk behaves like the `os` package's file system,
with operations taking effect one at a time:

- **It behaves like `os`** ([behaves-like-os]). The file-system contract
  suite passes against both, including the cases where `os` differs
  from POSIX. For example, `Rename` onto an existing directory fails
  with `EEXIST`, as `os.Rename` does on every platform, where
  `rename(2)` would replace an empty directory.
- **A write is atomic** ([append-is-atomic]). Writes through `O_APPEND`
  handles, or through one shared handle, never land at the same offset,
  however many goroutines write at once and whether or not the disk
  stalls them. Each write takes the file's end, or the handle's offset,
  at the moment it writes, as Linux's inode lock makes it.
- **Every operation is atomic** ([linearizable]). Whatever goroutines
  use the disk at once see the results the same operations would give
  if run one at a time, in an order that keeps each operation before
  those that started after it ended. This also holds on a disk that
  stalls, is slow or fails operations, where a failed operation has done
  nothing.

[How the models are checked](/internals/models) says how these
properties are tested.

## Several disks, silent corruption

A host can mount several disks (`dsttest.Mount("wal")`). Each one
loses, tears and fills independently of the others. Renames between them
fail with `EXDEV`, as on Linux.

`disk.corrupt`, which is not in `DefaultFaults()`, silently flips a
byte now and then, or gives a page another page's content. Use it only
for systems that checksum their data. `h.OnCorrupt` reports each
corruption, so the test can tell a loss the system reported from bad
data it passed on as good.

## Why this shape

Every rule is behaviour that real file systems show, and the model goes
no further. A synced file's data never vanishes unless its name does,
and no rename is ever half done. A bug the disk reports is therefore one
a real system can hit, not an artifact of the simulator.
