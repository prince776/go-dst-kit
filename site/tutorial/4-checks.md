# 4. A replica, and reads that must be fresh

Clients now also read, and each read must return the latest acknowledged
write, even while a second copy of the data lags behind. This chapter
adds a replica and reads, and checks the clients' history for
linearizability with the `check` package. The code is in
[`examples/tutorial/ch4`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch4).

## A replica

A second host, `kv2`, runs a replica. Every 50ms the store sends it the
latest value of every key, and the replica keeps whichever value is
newer:

<<< @/../examples/tutorial/ch4/kv.go#replica

The replica lags by up to 50ms, or for a whole partition when it is cut
off. That is fine for a backup, but wrong for serving reads.

## Recording a history

A check of the final state can't see a stale read. A history can: the
call time, return time and result of every operation. The workload
records one with `check.History`, next to chapter 2's count:

<<< @/../examples/tutorial/ch4/kv_test.go#history

Each operation runs from `Invoke` to `Return` on the simulated clock. A
read that never got an answer is marked with `Abandon`, which means its
outcome is unknown rather than wrong. Every written value is unique, so a
read's result names the write it saw.

`check.Linearizable` asks whether the operations can be put in one
order, with each operation placed somewhere between its call and its
return, such that every read returns the latest write before it. It
checks this against `check.KVModel()`, which models the store as a
map. With chapter 3's faults, the store passes:

<!-- recorded: examples/tutorial/ch4 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20.001s simulated in 3.175s (630x), 2491960 steps
--- PASS: TestStore (3.17s)
```

## Breaking it

Plant the bug `ReadFromReplica`, which sends reads to the replica, and
seed 1 fails right away:

<!-- recorded: examples/tutorial/ch4 -->
```text
$ KV_PLANT=ReadFromReplica go test -run TestPlanted -v
seed 1 failed: final check "the clients' history is linearizable" failed: not linearizable (partition "x"):
    111 operations; the longest valid order found places 4 of them.
    No valid order can place this one before it returned:
      client 2  [12.50775ms, 16.268798ms]  get("x") -> <none>
    Operations (by call time; * = placed in that order):
      * client 0   [0s, 1.632119ms]  put("x", "c0-w0")
      * client 1   [0s, 6.268798ms]  put("x", "c1-w0")
      * client 2   [0s, 2.50775ms]  put("x", "c2-w0")
      * client 0   [11.632119ms, 16.049151ms]  put("x", "c0-w1")
        client 2   [12.50775ms, 16.268798ms]  get("x") -> <none>
    ...
```

Every client's first put had returned by 3.2ms, yet client 2's read at
12.8ms found nothing, because the replica hadn't received its first
update yet. No order of the operations explains that read, and the
checker names it.

Chapter 2's count of applied writes still passes. Only the reads are
wrong.

## What's missing

Real services also call services that you don't run. [Chapter
5](/tutorial/5-faking-a-service) fakes one and makes its calls fail the
way remote calls do.
