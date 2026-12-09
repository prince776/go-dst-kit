# Quickstart

In ten minutes you'll test a tiny note store and watch the simulation
find three bugs in twenty lines of code that look correct. The finished code is in
[`examples/tutorial/quickstart`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/quickstart).

Add the module to your project:

```sh
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

## The program to test: a note store

The store appends notes to a file, one per line. Its promise is simple:
when `Add` returns nil, the note survives a crash. This is the store's
production code:

<<< @/snippets/quickstart/nosync/notes.go#store

Where you would write `os.OpenFile`, the store calls `w.FS().OpenFile` on
its `*dst.World`. In production, `w.FS()` is the `os` package itself. In
a test, it is a simulated disk.

## The test

The test runs the store on a simulated host. It adds notes until the
host loses power, and after every restart it checks that every
acknowledged note is still in the file. It lives in an ordinary
`_test.go` file next to the store:

<<< @/snippets/quickstart/nosync/notes_test.go#test

- **`h.Host`** declares a host, a simulated machine with its own disk.
  Its function is the host's main function. It runs at boot and again
  after every restart, on a disk that kept only what was durable.
- **`acked`** lives in the test, outside the host, so it survives the
  host's crashes. It is the test's record of what the store promised.
- **`Seeds: 100`** runs a hundred different histories. Each seed decides
  when power fails, which unsynced writes survive, and every other
  choice.
- **`Faults`** lists what may go wrong. `host.power-loss` cuts the host's
  power. `faults.PowerLossEffects()` decides what a power loss does to
  the disk, including power lost in the middle of an I/O call, and
  `faults.StrictPOSIX()` adds a few more effects. Both are described
  below.

### What a power loss does to the disk

These faults only ever change data that was not yet synced. Once `Sync`
(`fsync`) returns, the data it covered is never lost or changed. A
power loss can do the following to unsynced data:

- Lose any write, truncation or new file name that was not synced. A
  later write can survive while an earlier one is lost.
- Tear an overwrite: when power fails while a write of several pages is
  being written back, the file keeps the new data up to a page boundary
  and the old data after it.
- Lose part of what was appended to a file after its last sync.

These are what `faults.PowerLossEffects()` enables, and each was
observed on real file systems (ext4 and XFS) by crash tests that cut
power at every point of a real workload. `faults.StrictPOSIX()` adds
three effects that POSIX allows but those file systems didn't show: a
file's `fsync` that keeps its data but not its name, directory changes
that survive out of order, and a write torn in the middle of a page. Code that relies on what one
file system happens to do breaks on another, and these find that. The
[fault specification](/reference/fault-spec) lists each fault, what it
may and may never do, and the evidence for it.

## Run it

<!-- recorded: site/snippets/quickstart/nosync -->
```text
$ go test -run TestStore
--- FAIL: TestStore (0.20s)
    8 seeds from 1: 19.193s simulated in 242ms (79x), 22518 steps
    seed 1 failed: after a restart: 637 notes acknowledged, only 0 on disk
        faults: disk.dirs-unordered (100% of targets); disk.holes (rate 98%);
                disk.power-loss-in-io (rate 0.149%); disk.torn (rate 72.5%);
                disk.torn-bytes (rate 85.7%);
                host.power-loss (every ~1.57s, for ~416ms, any host); 1 off
        replay: go test -run '^TestStore$' -v github.com/prince776/go-dst-kit/site/snippets/quickstart/nosync -dst.seed=1 -dst.v
```

Every note is gone. Replay seed 1 with its log:

<!-- recorded: site/snippets/quickstart/nosync -->
```text
$ go test -run '^TestStore$' -dst.seed=1 -dst.v
636.967686ms power loss at disk db/root inside an I/O call
636.967686ms disk db/root crashed: 639 unsynced operations lost, torn=false, ...
636.967686ms disk db/root lost: notes.log (638 writes); directory: create notes.log
893.266818ms restart db (incarnation 1)
```

Nothing was synced. `Write` returns once the data is in the operating
system's page cache, before it is on disk. **Bug one: `Add` never calls `Sync`.**

<<< @/snippets/quickstart/sync/notes.go#add

## Run it again

<!-- recorded: site/snippets/quickstart/sync | go test -run TestStore -->
```text
seed 2 failed: after a restart: 29 notes acknowledged, only 0 on disk
```

Still every note lost. The replay says:

<!-- recorded: site/snippets/quickstart/sync | go test -run '^TestStore$' -dst.seed=2 -dst.v -->
```text
42.539452ms disk db/root lost: directory: create notes.log
```

The data was synced, but the file's name lives in its directory, and
that change never became durable. **Bug two: sync a new file's
directory too.**

<<< @/snippets/quickstart/syncdir/notes.go#open

On ext4, XFS and Btrfs, a file's own `fsync` happens to keep its name
too, so this bug never shows there. POSIX doesn't promise it, so code
that relies on it breaks on a file system that doesn't do it. Finding
this kind of bug is what `faults.StrictPOSIX()` is for. Without it, the
simulated disk behaves like those file systems and this run passes.

## And again

<!-- recorded: site/snippets/quickstart/syncdir | go test -run TestStore -->
```text
seed 11 failed: after a restart: note 917 should be "note 917", the file has "notnote 917"
```

Now a note is wrong. Power failed in the middle of a write, and only the
first bytes of the line reached the disk. This is a *torn write*. A tear
inside a page takes a storage device that tears a block, which is one of
the `faults.StrictPOSIX()` effects. The next boot appended its notes
right after the fragment. **Bug three: before appending, cut the file
back to its last complete line.**

<<< @/snippets/quickstart/notes/notes.go#truncate

## Green

<!-- recorded: site/snippets/quickstart/notes -->
```text
$ go test -v -run TestStore
    100 seeds from 1: 33m20s simulated in 845ms (2368x), 3501526 steps
--- PASS: TestStore (0.92s)
```

That is over half an hour of simulated power failures in under a second.
A pass means that these hundred sampled histories kept every
acknowledged note. It doesn't prove that no history could lose one.

## What just happened

You found three classic storage bugs that a test which never cuts power
at the wrong moment can't see. The test stated the store's promise, and
the simulation supplied the histories that broke it.

## Where next

- [The mental model](/start/concepts): hosts, processes, devices,
  services and faults.
- [The tutorial](/tutorial/1-a-store-on-a-host): a replicated KV
  store in seven steps.
- [Migrating your code](/guides/migrating): bring an existing project
  onto a World.
- [Finding rare bugs](/guides/guided-exploration): `-dst.explore=N` forks
  runs at rare states and works from day one, with no setup.
