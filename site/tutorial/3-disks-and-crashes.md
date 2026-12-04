# 3. Disks and crashes

This chapter logs writes to disk, replays the log on restart, and turns
on power loss, which keeps only what was synced and can tear the write
in flight. The request ids go in the log too, and you'll see why. The code is in
[`examples/tutorial/ch3`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch3).

## Writing the log

Each write appends and syncs a record, `id key value version`, before
applying it or answering:

<<< @/../examples/tutorial/ch3/kv.go#put

`s.log` is a `dst.File` from `w.FS()`, an `*os.File` in production. An
acknowledged write is synced, so a crash can't lose it.

## Replaying it

On restart the main process runs again, and `Open` rebuilds the store
from the log:

<<< @/../examples/tutorial/ch3/kv.go#open

As in the [Quickstart](/start/quickstart), the directory is synced and
the log's end may be torn. Replay cuts the log at the first
record that doesn't parse or whose version isn't the key's next. Nothing
after it was synced, so no client was told of it.

Replay also stops at a record with a zero byte in it. On a file system
that lets a file's size reach the disk before its data (ext4 mounted
`data=writeback`; the `disk.data-writeback` fault, which a test enables
by name), a page that never landed reads as zeros inside the file. A
sweep with that shape found a gap in the checks above: a record spanning
two pages kept only its second page, so it read back as
`\0\0\0\036 x c0-w263 420`: four fields and the right next version,
with a garbage id. Replay applied it, the client retried under its real
id, and the write was applied twice. A real log uses a checksum per
record instead, because a real disk can return garbage, not only zeros.

## The test

It's chapter 2's test plus `host.power-loss` and `faults.PowerLossEffects()` (torn
writes, holes, power loss inside I/O, directory changes out of order).
Power loss never hits the test's own host, so the workload's record
survives.

<!-- recorded: examples/tutorial/ch3 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 462ms (4328x), 1762620 steps
    coverage (seeds that reached it, and times summed over seeds):
          ...
          a crash lost an unsynced write                      37 seeds ( 37.0%)       57 times
          ...
          disk tore a write                                    8 seeds (  8.0%)       10 times
          disk wrote a file back out of order (holes)         25 seeds ( 25.0%)       42 times
          ...
          fault: host.power-loss                              63 seeds ( 63.0%)      229 times
          ...
          host powered off                                    63 seeds ( 63.0%)      229 times
--- PASS: TestStore (1.28s)
```

229 power losses, 68 losing an unsynced write, and every acknowledged
write applied once. Lines like "a crash lost an unsynced write" are the
runner's markers: they show which situations the sweep reached.

## Breaking it

Log each value but not its request id (`IDsNotLogged`). Writes survive,
but a restart forgets which requests it has seen.

<!-- recorded: examples/tutorial/ch3 -->
```text
$ KV_PLANT=IDsNotLogged go test -run TestPlanted -v
seed 2 failed: final check "every write applied once" failed: 393 writes acknowledged, the store applied 394
```

The replay shows the crashes:

<!-- recorded: examples/tutorial/ch3 -->
```text
$ KV_PLANT=IDsNotLogged go test -run '^TestPlanted$' -dst.seed=2 -dst.v
546.754333ms inject: power off kv
546.754333ms disk kv/root crashed: 0 unsynced operations lost, torn=false, files with holes=0, directory changes out of order=false
598.494122ms restart kv (incarnation 1)
...
3.856127712s disk kv/root crashed: 1 unsynced operations lost, torn=false, files with holes=1, directory changes out of order=false
...
8.558753481s disk kv/root crashed: 1 unsynced operations lost, torn=false, files with holes=1, directory changes out of order=false
```

One power loss left a synced record whose reply never went out. Its
client retried once `kv` was back, and with no id in the log the store
applied the retry as a new write. What makes a retry safe must survive
the crash too.

## What's missing

Clients also read, and want the latest acknowledged write, which gets
hard with a second copy. [Chapter 4](/tutorial/4-checks) adds a replica
and checks the clients' history for linearizability.
