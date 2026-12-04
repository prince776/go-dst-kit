# 5. Faking a service

Real services call things you don't run. In a test each becomes a fake
behind a fault point, so calls fail like remote calls: refused, lost
after acting, slow, or stopped halfway. This chapter mirrors every write
to a faked search index. The code is in
[`examples/tutorial/ch5`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch5).

## The call

The store calls the index client, an interface, through `dst.Call`:

<<< @/../examples/tutorial/ch5/kv.go#mirror

`dst.Call(w, ctx, "index.add", errs, op)` is the fault point. In
production it just runs `op`. In a simulation the seed picks, per call:

- refused before the index acts: `op` doesn't run, and the caller gets
  `errs.Before()` (here `ErrRefused`);
- reply lost after the index acted: `op` runs, and the caller gets
  `errs.After()` (here `dst.ErrInjected`, the default);
- slow, so `ctx` runs out first;
- stopped partway, at a `dst.Step` inside `op`.

Faults address points by name (`service.operation`); `service.outage`
takes down a whole service.

`Put` mirrors after applying and before answering. A retried `Put`
mirrors again under the same key, which the index ignores, so each write
is indexed once.

## The fake

The fake stores a document unless its key is known, and replies. Its
state, `Docs`, lives outside every host, so it outlives outages:

<<< @/../examples/tutorial/ch5/kv_test.go#fake

The `dst.Step`s mark where the index can stop: at `received` nothing is
stored, at `stored` the document is in but no reply leaves. Either way
the caller sees `errs.Before()`, a refusal. A stop can also crash the
index's host.

`dst.Call` supplies the faults, so the fake has none. (`dst.Inject` is
for fakes that decide their own; see [Faking the services you
call](/guides/fakes).)

## A service host

`h.Service` gives the index a host:

<<< @/../examples/tutorial/ch5/kv_test.go#service

The host runs nothing, but calls to `index.*` now cross the network: a
cut holds the request or reply, and a dead or out-of-service index
refuses. The test enables `service.outage` and `fault.Points`:

<<< @/../examples/tutorial/ch5/kv_test.go#opts

and checks the index:

<<< @/../examples/tutorial/ch5/kv_test.go#indexed

It passes with every kind of point failure:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 1.894s (1056x), 4926816 steps
    coverage (seeds that reached it, and times summed over seeds):
          ...
          point index.add: fail                               30 seeds ( 30.0%)      401 times
          point index.add: fail-after                         27 seeds ( 27.0%)      294 times
          point index.add: slow                               28 seeds ( 28.0%)      630 times
          point index.add: stopped                            46 seeds ( 46.0%)     2271 times
--- PASS: TestStore (4.60s)
```

## Breaking it

`NewKeyOnRefused` treats a refusal as "nothing happened" and retries
under a fresh key. Seed 1 fails:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ KV_PLANT=NewKeyOnRefused go test -run TestPlanted -v
seed 1 failed: final check "every acknowledged write indexed once" failed: "c0-w66" is in the index 2 times
```

`mirror` logs attempts with `dst.Logf` (a no-op in production). The
replay shows the write arriving twice:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ KV_PLANT=NewKeyOnRefused go test -run '^TestPlanted$' -dst.seed=1 -dst.v
2.495978224s mirror c0-35: attempt 1 as c0-35: index: request refused
2.515977316s mirror c0-35: attempt 2 as c0-35-1: <nil>
 8.96891748s mirror c0-35: attempt 1 as c0-35: <nil>
```

Refused, the first mirror rotated its key and landed as `c0-35-1`. The
client's reply was lost, so it retried; the store applied nothing but
mirrored again as `c0-35`, a key the index had never seen. Two documents
for one write.

The key belongs to the write, not the attempt, because one write can be
mirrored more than once.

## What's missing

Here the code already logged what mattered. Usually you don't know what
to log. [Chapter 6](/tutorial/6-a-failing-seed) works a failing seed
with the bundle, `dst explain`, and a debugger.
