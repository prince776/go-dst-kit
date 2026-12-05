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
    100 seeds from 1: 33m20s simulated in 1.641s (1219x), 4547284 steps
    coverage (seeds that reached it, and times summed over seeds):
          ...
          point index.add: fail                               29 seeds ( 29.0%)      370 times
          point index.add: fail-after                         24 seeds ( 24.0%)      276 times
          point index.add: slow                               28 seeds ( 28.0%)      605 times
          point index.add: stopped                            46 seeds ( 46.0%)     2114 times
--- PASS: TestStore (4.60s)
```

## Breaking it

`NewKeyOnRefused` treats a refusal as "nothing happened" and retries
under a fresh key. Seed 2 fails:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ KV_PLANT=NewKeyOnRefused go test -run TestPlanted -v
seed 2 failed: final check "every acknowledged write indexed once" failed: "c0-w6" is in the index 41 times
```

`mirror` logs attempts with `dst.Logf` (a no-op in production). The
replay shows the write arriving again and again:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ KV_PLANT=NewKeyOnRefused go test -run '^TestPlanted$' -dst.seed=2 -dst.v
227.888544ms mirror c0-3: attempt 2 as c0-3: index: request refused
247.890545ms mirror c0-3: attempt 3 as c0-3-2: index: request refused
...
10.000058261s mirror c0-3: attempt 245 as c0-3-244: <nil>
...
10.166368023s mirror c0-3: attempt 1 as c0-3: <nil>
```

The index was down. Refused, the mirror rotated its key at every
attempt, and when the index came back at 10s it landed as `c0-3-244`.
Meanwhile the client, with no reply, had retried 40 times; each time the
store applied nothing but started another mirror, and each landed under
a key the index had never seen. 41 documents for one write.

The key belongs to the write, not the attempt, because one write can be
mirrored more than once.

## What's missing

Here the code already logged what mattered. Usually you don't know what
to log. [Chapter 6](/tutorial/6-a-failing-seed) works a failing seed
with the bundle, `dst explain`, and a debugger.
