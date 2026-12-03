# 2. The network

The clients now reach the store over TCP, on a network the seed can cut
and reset. A cut can lose the reply to an applied write, which the
client can't tell from a lost request. This chapter makes retries
safe. The code is
in [`examples/tutorial/ch2`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch2).

## A server and a client

The server answers each `PUT id key value` line with `OK version`:

<<< @/../examples/tutorial/ch2/kv.go#serve

It's plain `net`, `bufio` and `fmt`. The listener comes from `w.Net()`
and each connection gets a `w.Go` goroutine.

The client gives every attempt 100ms and retries until the store
answers:

<<< @/../examples/tutorial/ch2/kv.go#client

Over a cut link nothing arrives and nothing fails, so without the
deadline the client would wait for the partition to heal. `c.w.Now()`
is the simulated clock.

## Retries that apply once

A retry is safe only if the store can tell it from a new write. Each
write carries a request id, the same on every attempt, and the store
remembers each id's version:

<<< @/../examples/tutorial/ch2/kv.go#put

## The test

The clients are the **workload**: `h.Go` starts them on the test's own
host, which never crashes, and they reach `kv` over the network. The
check compares what they were told with what the store did:

<<< @/../examples/tutorial/ch2/kv_test.go#test

Every workload goroutine must return by the end of the fault-free
recovery phase, before the `Final` checks run, or the seed fails
([chapter 6](/tutorial/6-a-failing-seed) uses this).

`link.cut` partitions the network and `link.reset` resets connections,
each off in some seeds and at a drawn rate in others. The run reports
how often each fired:

<!-- recorded: examples/tutorial/ch2 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 3.018s (663x), 2790833 steps
    coverage (seeds that reached it, and times summed over seeds):
          fault: link.cut                                     67 seeds ( 67.0%)      255 times
          fault: link.reset                                   50 seeds ( 50.0%)      178 times
--- PASS: TestStore (3.02s)
```

## Breaking it

Give each attempt its own request id (`NewIDPerAttempt`) and seed 2
fails:

<!-- recorded: examples/tutorial/ch2 -->
```text
$ KV_PLANT=NewIDPerAttempt go test -run TestPlanted -v
seed 2 failed: final check "every write applied once" failed: 975 writes acknowledged, the store applied 979
    faults: link.cut (every ~1.36s, for ~1.1s, a split of the hosts); link.reset (rate 0.0921%)
```

Four times a cut or reset lost the reply to an applied write, and the
retry under a new id applied it again. The `faults:` line is the seed's
draw: a cut about every 1.4 seconds, lasting about a second.

## What's missing

A crash of `kv` would lose every write and request id. [Chapter
3](/tutorial/3-disks-and-crashes) puts them on disk and turns on power
loss.
