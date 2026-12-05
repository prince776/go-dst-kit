# Quickstart

In ten minutes you'll test a tiny store and watch the simulation find
three bugs in twenty lines that look correct. The finished code is in
[`examples/tutorial/quickstart`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/quickstart).

```sh
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

## The program to test: a store

A store appends notes to a file, one per line. When `Add` returns nil,
the note must survive a crash.

<<< @/snippets/quickstart/nosync/notes.go#store

Where you'd write `os.OpenFile`, the store calls `w.FS()` on its
`*dst.World`: the `os` package in production, a simulated disk in a
test.

## The test

The test adds notes until the host loses power, and after every restart
checks that every acknowledged note is there.

<<< @/snippets/quickstart/nosync/notes_test.go#test

- **`h.Host`** declares a host. Its function runs at boot and after
  every restart, on a disk that kept only what was durable.
- **`acked`** lives outside the host, so it survives crashes: the test's
  memory of what the store promised.
- **`Faults`**: hosts lose power (`host.power-loss`), I/O takes time so
  power can fail mid-call (`points.latency`), and the disk keeps only
  what was synced, maybe keeping a later page without an earlier one
  (`faults.PowerLossEffects()`: what a power loss does under ext4, XFS
  or Btrfs). `faults.StrictPOSIX()` adds what POSIX also allows and
  those file systems don't do: an fsync that keeps a file's data but
  not its name, a write torn at any byte. Two of the three bugs below
  need it.
- **`Seeds: 100`** runs a hundred histories, each seed deciding when
  power fails, which unsynced writes survive, and every other choice.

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
                host.power-loss (every ~1.57s, for ~416ms, any host); 2 off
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

Nothing was synced: `Write` returns once data is in the page cache, not
on disk. **Bug one: `Add` never calls `Sync`.**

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

On ext4, XFS and Btrfs the file's own `fsync` happens to keep its name
too, so there this never shows. POSIX doesn't promise it, and code that
relies on it breaks on the file system that doesn't. That is what
`faults.StrictPOSIX()` is for: without it the simulated disk behaves
like those file systems and this test passes.

## And again

<!-- recorded: site/snippets/quickstart/syncdir | go test -run TestStore -->
```text
seed 11 failed: after a restart: note 917 should be "note 917", the file has "notnote 917"
```

Now a note is wrong. Power failed mid-write: only the first bytes of
the line reached the disk (a *torn write*; inside a page it takes a
device that tears a block, which is `faults.StrictPOSIX()` again). The
next boot appended right after the fragment. **Bug three: before appending, cut the file back to its last
complete line.**

<<< @/snippets/quickstart/notes/notes.go#truncate

## Green

<!-- recorded: site/snippets/quickstart/notes -->
```text
$ go test -v -run TestStore
    100 seeds from 1: 33m20s simulated in 845ms (2368x), 3501526 steps
--- PASS: TestStore (0.92s)
```

Over half an hour of simulated power failures in under a second. A
pass means these hundred sampled histories kept every acknowledged
note, not that none could lose one.

## What just happened

Three classic storage bugs, invisible to a test that never cuts power
at the wrong moment. The test stated the promise; the simulation
supplied the histories.

## Where next

- [The mental model](/start/concepts): hosts, processes, devices,
  services and faults.
- [The tutorial](/tutorial/1-a-store-on-a-host): a replicated store in
  seven steps, from hosts to CI.
- [Migrating your code](/guides/migrating): bring an existing project
  onto a World.
