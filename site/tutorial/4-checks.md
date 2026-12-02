# 4. Checks

Until now the test checked one number: how many writes the store
applied. Clients also read, and what they need is that a read returns
the latest acknowledged write, even while a second copy of the data
lags behind. This chapter adds a replica, has clients read as well as
write, and checks their whole history for linearizability with the
`check` package. The code is in
[`examples/tutorial/ch4`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch4).

## A replica

Host `kv2` runs a replica. Every 50ms the store sends it the latest
value of every key, and the replica keeps whatever is newer than what it
has:

<<< @/../examples/tutorial/ch4/kv.go#replica

The replica is always a little behind: by up to 50ms on a quiet network,
by a whole partition when `kv2` is cut off. That's fine for a backup.
It's wrong for reads, which is what the check has to show.

## Recording a history

A check on the final state can't see a stale read: the read is over by
then, and the state is right. What can see it is the history of every
operation, when it started, when it returned, and what it returned. The
workload records one with `check.History` and checks it at the end,
after chapter 2's count, which stays:

<<< @/../examples/tutorial/ch4/kv_test.go#history

Each operation is a `call` from `Invoke` to `Return`, with times from
the simulated clock. A read that got no answer is `Abandon`ed: the
client doesn't know what it would have returned, so the checker treats
its outcome as unknown rather than wrong. Every write's value is unique,
so a read's value names the write it saw.

`check.Linearizable` asks whether some order of the operations, each
placed somewhere between its call and its return, gives every read the
value of the latest write before it. `check.KVModel()` is the model it
checks against: a map from keys to values. The store passes, with the
same faults as chapter 3:

```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 3.17s (631x), 2705529 steps
--- PASS: TestStore (3.17s)
```

## Breaking it

Send reads to the replica (`ReadFromReplica`) and the first seed fails
at the start of the run:

```text
$ KV_PLANT=ReadFromReplica go test -run TestPlanted -v
seed 1 failed: final check "the clients' history is linearizable" failed: not linearizable (partition "x"):
    238 operations; the longest valid order found places 5 of them.
    No valid order can place this one before it returned:
      client 2  [12.842077ms, 15.757982ms]  get("x") -> <none>
    Operations (by call time; * = placed in that order):
      * client 0   [0s, 1.433524ms]  put("x", "c0-w0")
      * client 1   [0s, 3.232885ms]  put("x", "c1-w0")
      * client 2   [0s, 2.842077ms]  put("x", "c2-w0")
      * client 0   [11.433524ms, 15.611165ms]  put("x", "c0-w1")
        client 2   [12.842077ms, 15.757982ms]  get("x") -> <none>
    ...
```

All three clients' first puts had returned by 3.2ms. Client 2's read,
called at 12.8ms, found no value at all: the replica hadn't had its
first update yet. No order of these operations can explain that read,
and the checker names it. The rest of the listing shows the same lag
for the rest of the run.

Chapter 2's count passes this store, and still runs beside the new
check: every write is applied exactly once. Only the reads are wrong.

## What's missing

Every call the store makes is to a host the simulation runs. Real
services also call things the test doesn't run: a payment provider, a
cloud queue, a managed database. [Chapter 5](/tutorial/5-faking-a-service)
adds one, fakes it, and makes its calls fail the way a real remote call
does.
