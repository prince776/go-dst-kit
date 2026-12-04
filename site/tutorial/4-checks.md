# 4. Checks

Clients also read, and each read must return the latest acknowledged
write, even while a second copy lags. This chapter adds a replica and
reads, and checks the history for linearizability with the `check`
package. The code is in
[`examples/tutorial/ch4`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch4).

## A replica

Host `kv2` runs a replica. Every 50ms the store sends it the latest value
of every key, and it keeps whatever is newer:

<<< @/../examples/tutorial/ch4/kv.go#replica

It lags by up to 50ms, or a whole partition when cut off: fine for a
backup, wrong for reads.

## Recording a history

A final-state check can't see a stale read; the history of every
operation's call, return and result can. The workload records one with
`check.History`, beside chapter 2's count:

<<< @/../examples/tutorial/ch4/kv_test.go#history

Each operation runs from `Invoke` to `Return` on the simulated clock. An
unanswered read is `Abandon`ed: unknown, not wrong. Written values are
unique, so a read names the write it saw.

`check.Linearizable` asks whether some order, each operation placed
between its call and return, gives every read the latest write before
it, against `check.KVModel()`, a map. The store passes with chapter 3's
faults:

<!-- recorded: examples/tutorial/ch4 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 1.164s (1718x), 2704442 steps
--- PASS: TestStore (3.17s)
```

## Breaking it

Send reads to the replica (`ReadFromReplica`) and seed 1 fails right
away:

<!-- recorded: examples/tutorial/ch4 -->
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

Every first put had returned by 3.2ms, yet client 2's read at 12.8ms
found nothing: the replica hadn't had its first update. No order
explains that read, and the checker names it.

Chapter 2's count still passes; only the reads are wrong.

## What's missing

Real services also call things you don't run. [Chapter
5](/tutorial/5-faking-a-service) fakes one and makes its calls fail like
remote calls.
