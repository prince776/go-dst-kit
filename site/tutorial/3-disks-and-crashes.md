# 3. Disks and crashes

So far a crash of host `kv` would take every write with it. This chapter
puts the store's writes in a log on the host's disk, replays the log when
the host restarts, and turns on power loss, which keeps only what was
synced and can tear the write in flight. The request ids from chapter 2
go in the log too, and the chapter shows why they must. The code is in
[`examples/tutorial/ch3`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch3).

## Writing the log

Each write appends one record, `id key value version`, and syncs it
before the store applies the write in memory or answers:

<<< @/../examples/tutorial/ch3/kv.go#put

`s.log` is a `dst.File` from `w.FS()`: in production an `*os.File`, in
a simulation a file on the host's simulated disk. A write the store
acknowledged has been synced, so a crash can't lose it.

## Replaying it

When the host restarts, its main process runs again from the top, and
`Open` rebuilds the store from the log:

<<< @/../examples/tutorial/ch3/kv.go#open

Two details come straight from the [Quickstart](/start/quickstart): a
new file's name is durable only once its directory is synced, and a
crash can leave the end of the log torn or full of zeros. Replay stops
at the first record that doesn't parse, or whose version isn't the
key's next, and cuts the log there. Everything after it was written but
never synced, so no client was told it happened.

## The test

The test is chapter 2's, with the store opened from its log at every
boot, and two more faults: `host.power-loss`, and `faults.Disk()`, what
a real disk does when its power goes (torn writes, holes, a power loss
inside an I/O call, directory changes out of order). Power loss strikes
the system's hosts, never the test's own, so the workload's record of
what the clients were told survives every crash.

```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 1.82s (1099x), 1901022 steps
          fault: disk.holes                                   22 seeds ( 22.0%)       39 times
          fault: disk.power-loss-in-io                        42 seeds ( 42.0%)       81 times
          fault: disk.torn                                    12 seeds ( 12.0%)       15 times
          fault: host.power-loss                              63 seeds ( 63.0%)      227 times
          fault: link.cut                                     67 seeds ( 67.0%)      327 times
          fault: link.reset                                   37 seeds ( 37.0%)      109 times
--- PASS: TestStore (1.82s)
```

Two hundred and twenty-seven power losses, and every acknowledged write
applied exactly once.

## Breaking it

Log each write's value but not its request id (`IDsNotLogged`): the
store still keeps every acknowledged write, but a restart forgets which
requests it has seen.

```text
seed 5 failed: final check "every write applied once" failed: 1062 writes acknowledged, the store applied 1063
```

The seed's replay shows how:

```text
$ go test -run '^TestStore$' -dst.seed=5 -dst.v
7.061531631s power loss at disk kv/root inside an I/O call
7.061531631s inject: kv lost power inside an I/O call; restart in 447.156131ms
7.061531631s disk kv/root crashed: 0 unsynced operations lost, torn=false, files with holes=0, directory changes out of order=false
7.508687762s restart kv (incarnation 1)
```

Power went out inside the record's `Sync`, after the record reached the
disk ("0 unsynced operations lost") and before the store answered. The
client timed out and retried once `kv` was back. The replayed log held
the write but not its id, so the store applied the retry as a new write.
A retry is safe only if what makes it safe survives the crash too.

## What's missing

The test's only promise so far is about one key's versions. A real
store's clients read as well as write, and the question they care
about is whether each read sees the latest acknowledged write, which
gets hard as soon as there's a second copy of the data.
[Chapter 4](/tutorial/4-checks) adds a replica that serves reads, and
checks every client's history for linearizability.
