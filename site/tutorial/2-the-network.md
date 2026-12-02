# 2. The network

Chapter 1's clients shared the store's process. Here they move off the
store's host and reach it over TCP, on a simulated network that
the seed can cut and reset. A cut can lose a reply after the store
applied the write, and the client can't tell that from a request that
never arrived. This chapter makes retries safe for it. The code is in
[`examples/tutorial/ch2`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch2).

## A server and a client

The server answers one line per request, `PUT id key value`, with
`OK version`:

<<< @/../examples/tutorial/ch2/kv.go#serve

Nothing in it is simulation-specific: it's a `net.Listener`, a
`bufio.Reader` and `fmt.Fprintf`. The listener comes from `w.Net()`,
which in production is the `net` package, and each connection gets a
goroutine from `w.Go`.

The client gives every attempt 100ms, and retries until the store
answers:

<<< @/../examples/tutorial/ch2/kv.go#client

The deadline is the important line. Over a cut link nothing arrives and
nothing fails: without a deadline, the client would wait until the
partition heals. `c.w.Now()` reads the simulated clock, so the deadline
passes in simulated time.

## Retries that apply once

A retry is only safe if the store can tell it from a new write. Each
write carries a request id, the same on every attempt, and the store
remembers the version each id got:

<<< @/../examples/tutorial/ch2/kv.go#put

## The test

The store runs on host `kv`. The clients are the test's **workload**:
`h.Go` starts each one on the test's own host, which never crashes and
reaches `kv` over the simulated network like any other. The clients
write for the whole fault phase, and the check compares what they were
told with what the store did:

<<< @/../examples/tutorial/ch2/kv_test.go#test

The workload is also what the runner waits for. Once the fault phase
ends, the system gets a recovery phase without faults, and every
workload goroutine has to return by its end; the `Final` checks run
after that. A client that never returns fails the seed, which
[chapter 6](/tutorial/6-a-failing-seed) puts to use.

`Faults` turns on two faults. `link.cut` partitions the network now and
then, and `link.reset` resets connections. A fault the test enables is
still off in some seeds, and its rate is drawn per seed, so the hundred
seeds range from a quiet network to a stormy one. The run reports how
often each fault fired:

```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 3.018s (663x), 2790833 steps
    coverage (seeds that reached it, and times summed over seeds):
          fault: link.cut                                     67 seeds ( 67.0%)      255 times
          fault: link.reset                                   50 seeds ( 50.0%)      178 times
--- PASS: TestStore (3.02s)
```

## Breaking it

Give each attempt its own request id (the client's `NewIDPerAttempt`)
and the second seed fails:

```text
$ KV_PLANT=NewIDPerAttempt go test -run TestPlanted -v
seed 2 failed: final check "every write applied once" failed: 975 writes acknowledged, the store applied 979
    faults: link.cut (every ~1.36s, for ~1.1s, a split of the nodes); link.reset (rate 0.0921%)
```

Four times in that seed, a cut or a reset lost the reply to a write the
store had applied. The client timed out and retried under a new id, so the store
applied the write again. The `faults:` line is the seed's draw: a cut
about every 1.4 seconds, each lasting about a second.

## What's missing

The store keeps everything in memory, so a crash of host `kv` loses every
write, and with them the request ids that make retries safe.
[Chapter 3](/tutorial/3-disks-and-crashes) writes them to the host's
disk, and turns on power loss.
