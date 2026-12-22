# 3. Disks and crashes

This chapter makes the KV store durable. It logs each write to disk,
replays the log on restart, and turns on power loss. A power loss keeps
only what was synced, and can tear a write that was in progress. The
request ids go in the log too, and you'll see why. The code is in
[`examples/tutorial/ch3`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch3).

## Writing the log (WAL)

The store keeps a write-ahead log (WAL): before it applies a write or
answers the client, it appends a record of the write to a file and syncs
it. Each record is one line, `id key value version`:

<<< @/../examples/tutorial/ch3/kv.go#put

`s.log` is a `dst.File` that the store opened with `w.FS()`. In
production it is an `*os.File`. An acknowledged write has been synced,
so a crash can't lose it.

## Replaying it

After a restart, the host's main function runs again, and `Open`
rebuilds the store from the log:

<<< @/../examples/tutorial/ch3/kv.go#open

As in the [Quickstart](/start/quickstart), the store syncs the log's
directory, and the end of the log may be torn. Replay cuts the log at
the first record that doesn't parse, or whose version isn't the key's
next one. Nothing after that point was synced, so no client was told
about it.

Replay also stops at a record that contains a zero byte. Some file
systems can let a file's size reach the disk before its data, for
example ext4 mounted with `data=writeback` (the `disk.data-writeback`
fault, which a test enables by name). A page whose data never reached
the disk then reads as zeros inside the file. A record that spans two
pages can keep only its second half and read back as
`\0\0\0\036 x c0-w263 420`. That has four fields and the right next
version, but a garbage id, and replaying it would apply the write twice
once the client retried under its real id. A production log should use
a checksum per record instead, because a real disk can return garbage,
not only zeros.

## The test

The test is chapter 2's test with two more kinds of fault:

- `host.power-loss` cuts the power of the `kv` host.
- `faults.PowerLossEffects()` decides what a power loss does to data
  that was not yet synced. It can lose it, tear an overwrite at a page
  boundary, or write a file's pages back out of order. It never touches
  synced data. The [quickstart](/start/quickstart#what-a-power-loss-does-to-the-disk)
  describes these effects.

Power loss never hits the test's own host, so the workload's record of
what the clients were told survives.

<!-- recorded: examples/tutorial/ch3 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20.001s simulated in 2.495s (801x), 1582892 steps
    coverage (seeds that reached it, and times summed over seeds):
          ...
          a crash lost an unsynced write                      37 seeds ( 37.0%)       52 times
          ...
          disk wrote a file back out of order (holes)         23 seeds ( 23.0%)       35 times
          ...
          fault: host.power-loss                              63 seeds ( 63.0%)      227 times
          ...
          host powered off                                    63 seeds ( 63.0%)      227 times
--- PASS: TestStore (1.28s)
```

The sweep had 227 power losses, and 50 crashes that lost an unsynced
write, and every acknowledged write was applied exactly once. Lines such
as "a crash lost an unsynced write" are the runner's coverage markers.
They show which situations the sweep reached.

## Breaking it

Plant the bug `IDsNotLogged`, which logs each value but not its request
id. Writes still survive a crash, but after a restart the store forgets
which requests it has already seen.

<!-- recorded: examples/tutorial/ch3 -->
```text
$ KV_PLANT=IDsNotLogged go test -run TestPlanted -v
seed 7 failed: final check "every write applied once" failed: 121 writes acknowledged, the store applied 122
```

Replaying the seed with `-dst.v` shows the crashes:

<!-- recorded: examples/tutorial/ch3 -->
```text
$ KV_PLANT=IDsNotLogged go test -run '^TestPlanted$' -dst.seed=7 -dst.v
204.715605ms inject: power off kv
204.715605ms disk kv/root crashed: 0 unsynced operations lost, torn=false, files with holes=0
418.078713ms restart kv (incarnation 1)
...
5.062601191s inject: power off kv
5.062601191s disk kv/root crashed: 0 unsynced operations lost, torn=false, files with holes=0
```

No crash lost a write. One power loss came after a record was synced but
before its reply went out. The client retried once `kv` was back, and
since the log had no id for the write, the store applied the retry as a
new write. Whatever makes a retry safe must survive a crash too.

## What's missing

Clients also read, and expect the latest acknowledged write. That gets
harder once there is a second copy of the data. [Chapter
4](/tutorial/4-checks) adds a replica and checks the clients' history for
linearizability.
