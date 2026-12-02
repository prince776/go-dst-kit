# 5. Faking a service

Every host so far runs code you own. Real services also call things you
don't run: a payment provider, a managed queue, a search index. In a test
each becomes a fake, and the calls to it go through a fault point, so
the simulation can make them fail the way remote calls fail: refused,
lost after acting, slow, or stopped halfway. This chapter mirrors every
write to a search index and fakes it. The code is in
[`examples/tutorial/ch5`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch5).

## The call

The store takes the index's client as an interface, and calls it
through `dst.Call`:

<<< @/../examples/tutorial/ch5/kv.go#mirror

`dst.Call(w, ctx, "index.add", errs, op)` is the fault point. In
production it just runs `op`, the real client's request. In a
simulation, the seed decides per call whether `op` runs and what the
caller sees:

- the request is refused before the index acts: `op` doesn't run, and
  the caller gets `errs.Before()` (here `ErrRefused`);
- the reply is lost after the index acted: `op` runs, and the caller
  gets `errs.After()` (here the default, `dst.ErrInjected`);
- the call is slow, and `ctx` runs out first;
- the index stops partway, at a `dst.Step` inside `op`.

The name is `service.operation`. Faults address points by it, and a
`service.outage` takes down every point of a service at once.

`Put` mirrors after applying the write, and before answering. A retried
`Put` mirrors again under the same request id, and the index ignores a
document key it already has, so a write is in the index once however
many times it was mirrored.

## The fake

The fake is the index's side of a request: it receives it, stores the
document unless its key is known, and replies. Its state, `Docs`, lives
outside every host, so the index's documents outlive its outages:

<<< @/../examples/tutorial/ch5/kv_test.go#fake

The two `dst.Step`s mark where the index can stop partway. A call the
seed chose to stop returns at one of them: stopped at `received`,
nothing was stored; stopped at `stored`, the document is in but the
reply never left. Either way the caller sees `errs.Before()`, a
refusal, even when the document landed. A stop can also crash the
index's host.

The fake needs no fault logic of its own: `dst.Call` around it does
that. (`dst.Inject` is for the other style, a fake that decides its own
failures; [Faking the services you call](/guides/fakes) covers both.)

## A service host

`h.Service` gives the index a host of its own:

<<< @/../examples/tutorial/ch5/kv_test.go#service

The host runs nothing; what it changes is the path. Each `dst.Call` to
`index.*` now crosses the simulated network to it and back, so a cut
link holds the request or the reply, and a dead or out-of-service index
refuses requests. The test enables `service.outage` and `fault.Points`,
every fault point's failures and stops:

<<< @/../examples/tutorial/ch5/kv_test.go#opts

and adds a check on the index:

<<< @/../examples/tutorial/ch5/kv_test.go#indexed

The store passes, with every kind of point failure in the mix:

```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 4.594s (435x), 4927315 steps
    coverage (seeds that reached it, and times summed over seeds):
          ...
          point index.add: fail                               30 seeds ( 30.0%)      399 times
          point index.add: fail-after                         27 seeds ( 27.0%)      294 times
          point index.add: slow                               28 seeds ( 28.0%)      630 times
          point index.add: stopped                            46 seeds ( 46.0%)     2261 times
--- PASS: TestStore (4.60s)
```

## Breaking it

`NewKeyOnRefused` reads a refusal as "nothing happened", and retries
under a fresh document key. It fails at the first seed:

```text
$ KV_PLANT=NewKeyOnRefused go test -run TestPlanted -v
seed 1 failed: final check "every acknowledged write indexed once" failed: "c0-w66" is in the index 2 times
```

`mirror` logs each attempt with `dst.Logf`, which writes to the replay's
event log and does nothing in production. The replay shows the write's
two journeys to the index:

```text
$ KV_PLANT=NewKeyOnRefused go test -run '^TestPlanted$' -dst.seed=1 -dst.v
2.495978224s mirror c0-35: attempt 1 as c0-35: index: request refused
2.515977316s mirror c0-35: attempt 2 as c0-35-1: <nil>
 8.96891748s mirror c0-35: attempt 1 as c0-35: <nil>
```

The first mirror was refused, rotated its key, and landed as `c0-35-1`.
But the store's reply to the client was lost, and six seconds later the
client retried its `Put`. The store recognised the request id, applied
nothing, and mirrored the write again, starting from the original key,
`c0-35`, which the index had never seen. Two documents for one write.

The refusal was honest: nothing had happened on that attempt. What the
planted code got wrong is whose key it was. The key belongs to the
write, not to an attempt, because the same write can be mirrored more
than once: by a retried `Put`, or by an attempt whose reply was lost.

## What's missing

Here the replay told the story because the code already logged the one
thing that mattered. Most failures aren't that kind: the cause is
seconds before the symptom, in another goroutine, and you don't yet know
what to log. [Chapter 6](/tutorial/6-a-failing-seed) works through a
failing seed with the tools built for that: the bundle, `dst explain`,
and replay under a debugger.
