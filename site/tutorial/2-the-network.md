# 2. The network

In this chapter, the clients will reach the KV store over TCP, on a
simulated network that the seed can cut and reset. A cut can lose the
reply to a write the store already applied, and the client can't tell
that apart from a lost request. This chapter makes the client's retries
safe. The code is in [`examples/tutorial/ch2`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch2).

## A server and a client

The KV store now runs a server. It reads one request per line, and
answers each `PUT id key value` line with `OK version`:

<<< @/../examples/tutorial/ch2/kv.go#serve

This is plain `net`, `bufio` and `fmt` code. The only World calls are
`w.Net()`, the World's replacement for the `net` package, which gives
the listener, and `w.Go`, which starts a goroutine for each connection.

The client gives every attempt 100ms and retries until the store
answers:

<<< @/../examples/tutorial/ch2/kv.go#client

Over a cut link, nothing arrives and nothing fails, so without the
deadline the client would wait until the partition heals. `c.w.Now()`
is the World's `time.Now`, which reads the simulated clock in a test.

## Retries that apply once

A retry is safe only if the store can tell it apart from a new write.
So each write carries a request id, which stays the same on every
attempt, and the store remembers the version it gave each id:

<<< @/../examples/tutorial/ch2/kv.go#put

## The test

The clients are the **workload**. `h.Go` starts them on the test's own
host, which never crashes, and they reach the `kv` host over the
network. The check compares what the clients were told with what the
store did:

<<< @/../examples/tutorial/ch2/kv_test.go#test

Every workload goroutine must return by the end of the recovery phase,
when faults have stopped and before the `Final` checks run. Otherwise
the seed fails. [Chapter 6](/tutorial/6-a-failing-seed) relies on this.

`link.cut` partitions the network, and `link.reset` resets connections.
Each is off in some seeds and runs at a rate drawn from the seed in the
others. The run reports how often each one fired:

<!-- recorded: examples/tutorial/ch2 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20.001s simulated in 2.754s (726x), 2445295 steps
    coverage (seeds that reached it, and times summed over seeds):
          fault: link.cut                                     67 seeds ( 67.0%)      255 times
          fault: link.reset                                   43 seeds ( 43.0%)      161 times
--- PASS: TestStore (3.02s)
```

## Breaking it

Plant the bug `NewIDPerAttempt`, which gives each attempt its own
request id, and seed 2 fails:

<!-- recorded: examples/tutorial/ch2 -->
```text
$ KV_PLANT=NewIDPerAttempt go test -run TestPlanted -v
seed 2 failed: final check "every write applied once" failed: 589 writes acknowledged, the store applied 593
    faults: link.cut (every ~1.36s, for ~1.1s, a split of the hosts); link.reset (rate 0.0921%)
```

A cut or a reset lost the reply to a write the store had applied, and
the retry under a new id applied the write again. The
`faults:` line shows what this seed drew: a cut about every 1.4 seconds,
each lasting about a second.

## What's missing

A crash of the `kv` host would lose every write and every request id.
[Chapter 3](/tutorial/3-disks-and-crashes) puts them on disk and turns
on power loss.
