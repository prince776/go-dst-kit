# Quickstart

In ten minutes you'll write a tiny store, write a simulation test for it,
and watch the simulation find three bugs in twenty lines of code that
look correct. The finished code is in
[`examples/quickstart`](https://github.com/prince776/go-dst-kit/tree/main/examples/quickstart).

```sh
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

## The store

A notes store appends notes to a file, one per line. Its one promise:
when `Add` returns nil, the note survives a crash.

<<< @/snippets/quickstart/nosync/notes.go#store

The only unusual thing is `w.FS()` where you'd write `os.OpenFile`. The
store takes a `*dst.World`, and everything that touches the outside world
goes through it. In production you pass the real World and `w.FS()` is
the `os` package. In a test it's a simulated disk.

## The test

The test runs the store on a simulated host, adds notes until the
host loses power, and checks after every restart that every acknowledged
note is still there.

<<< @/snippets/quickstart/nosync/notes_test.go#test

A few things to notice:

- **`h.Host`** declares a host. Its function is the host's main process:
  it runs at boot and again after every restart, with a World whose disk
  keeps only what was durable.
- **`acked`** is declared outside the host, so it survives the host's
  crashes. It's the test's memory of what the store promised.
- **`Faults`** chooses what can go wrong. Here: hosts lose power
  (`host.power-loss`), I/O takes time so a power loss can land in the
  middle of it (`points.latency`), and the disk behaves like a real disk
  under power loss (`faults.Disk()`): it keeps only what was synced, and
  can tear the last write or leave a hole where data never landed.
- **`Seeds: 100`** runs a hundred different histories. Each seed decides
  when power is lost, which unsynced writes survive, and every other
  choice the simulation makes.

## Run it

```text
$ go test -run TestStore
--- FAIL: TestStore (0.20s)
    8 seeds from 1: 17.468s simulated in 193ms (91x), 22517 steps
    seed 1 failed: after a restart: 637 notes acknowledged, only 0 on disk
        faults: disk.dirs-unordered (100% of targets); disk.holes (rate 98%);
                disk.power-loss-in-io (rate 0.149%); disk.torn (rate 72.5%);
                host.power-loss (every ~1.57s, for ~416ms, any host); 1 off
        replay: go test -run '^TestStore$' -v ./ -dst.seed=1 -dst.v
```

Every note gone. Replay seed 1 with its event log to see why:

```text
$ go test -run '^TestStore$' -dst.seed=1 -dst.v
636.967686ms power loss at disk db/root inside an I/O call
636.967686ms disk db/root crashed: 639 unsynced operations lost, torn=true, ...
636.967686ms disk db/root lost: notes.log (638 writes, one torn); directory: create notes.log
1.414474181s restart db (incarnation 1)
```

The disk lost 638 writes, because nothing was ever synced. `Write`
returns once the data is in the operating system's page cache, not on the
disk. **Bug one: `Add` never calls `Sync`.**

<<< @/snippets/quickstart/sync/notes.go#add

## Run it again

```text
seed 1 failed: after a restart: 318 notes acknowledged, only 0 on disk
```

Fewer notes this time, but still all of them lost. Replay it, and the
disk's report is short:

```text
319.139215ms disk db/root lost: notes.log (1 write); directory: create notes.log
```

One unsynced write lost, as expected, and `directory: create notes.log`.
The file's data was synced, but the file's *name* lives in its
directory, and that change was never made durable. The crash kept the data and lost the name that points
to it. **Bug two: a new file's directory has to be synced too.**

<<< @/snippets/quickstart/syncdir/notes.go#open

This one is easy to miss. A real filesystem commits the directory change
on its own within seconds, so only a crash inside that window shows the
bug, and a laptop test never crashes there. The simulated disk crashes
inside it whenever the seed says so.

## And again

```text
seed 1 failed: after a restart: note 318 should be "note 318", the file has "\x00\x00\x00\x00\x00\x00\x00\x00\x00note 318"
```

Now nothing is missing, but a note is wrong. Power was lost in the middle
of writing `note 318\n`: the file's new length reached the disk, the
bytes didn't, so the last line reads back as nine zero bytes with no
newline (a *hole*; a torn write leaves a fragment of the line instead).
The next boot opened the file and appended `note 318\n` right after it. **Bug three: before appending, cut the
file back to its last complete line.**

<<< @/snippets/quickstart/notes/notes.go#truncate

## Green

```text
$ go test -v -run TestStore
    100 seeds from 1: 33m20s simulated in 872ms (2293x), 3498393 steps
--- PASS: TestStore (0.92s)
```

A hundred histories, over half an hour of simulated time with power
losses mid-write, in under a second. A pass means these hundred histories
kept every acknowledged note, not that no history could lose one: each
seed is one sample of what the disk and the timing can do.

## What just happened

Three bugs, each a classic of storage code, each one invisible to an
ordinary test, because an ordinary test never cuts the power at the
wrong moment. None needed a clever test. The test stated the promise
("acknowledged notes survive") and the simulation supplied the
histories.

## Where next

- [The mental model](/start/concepts) explains the pieces you just used:
  hosts, processes, devices, services and faults.
- [The tutorial](/tutorial/1-a-store-on-a-host) tests a replicated
  store in seven steps: hosts, the network, crashes, checks, a faked
  service, a failing seed and CI.
- [Migrating your code](/guides/migrating) brings an existing project
  onto a World: a tool does the substitutions, and the guide says what
  it can't.
