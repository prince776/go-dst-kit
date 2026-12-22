# 5. Faking a service

Real services call other services that you don't run. In a test, each
of these becomes a fake behind a fault point, so that its calls fail the
way remote calls do: refused, lost after the service acted, slow, or
stopped halfway. In this chapter, the KV store mirrors every write to a
search index, and the test fakes the index. The code is in
[`examples/tutorial/ch5`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch5).

## The call

The store holds an index client, which is an interface. In
production it is the real client, and in the test it is a fake. The
store calls it as plain Go, with no fault code:

<<< @/../examples/tutorial/ch5/kv.go#mirror

The faults come from a wrapper in the test, which has the client's
interface. Its method is one `dst.Call` around the fake's method:

<<< @/../examples/tutorial/ch5/kv_test.go#wrapper

`dst.Call(w, ctx, "index.add", errs, op)` is a fault point. `op` takes
the context `dst.Call` hands it: on a service host it carries the
service's World and isn't cancelled when the caller gives up, so the
fake's work belongs to the service. In a
simulation, the seed picks one of these outcomes for each call:

- The call is refused before the index acts. `op` doesn't run, and the
  caller gets `errs.Before()`, which is `ErrRefused` here.
- The reply is lost after the index acted. `op` runs, and the caller
  gets `errs.After()`, which is the default `dst.ErrInjected` here.
- The call is slow, so `ctx` runs out first.
- The call stops partway, at a `dst.Step` inside `op`.

Faults name a point as `service.operation`, here `index.add`. The
`service.outage` fault takes down a whole service.

`Put` mirrors the write after applying it and before answering the
client. A retried `Put` mirrors it again under the same key, which the
index ignores, so each write is indexed once.

## The fake

The fake is ordinary Go code in the test file. It stores a document
unless it already knows the key, and replies. Its state, `Docs`, lives
outside every host, so it survives outages. The fake models the index's
own progress, so the steps go here, and not in the store or the wrapper:

<<< @/../examples/tutorial/ch5/kv_test.go#fake

The `dst.Step` calls mark where the index can stop. At `received`,
nothing has been stored yet. At `stored`, the document is stored but no
reply is sent. Either way, the caller sees `errs.Before()`, a refusal. A
stop can also crash the index's host.

The wrapper's `dst.Call` supplies the faults, so the fake needs no code
for them. A fake that decides its own faults uses `dst.Inject` instead
(see [Faking the services you call](/guides/fakes)).

## A service host

In the test, `h.Service` gives the index a host:

<<< @/../examples/tutorial/ch5/kv_test.go#service

The host is the network endpoint for calls named `index.*`. Its own
process does nothing but stay up, and `service.outage` powers it off.
Every call to `index.*` now crosses the simulated network. A cut link
holds the request or the reply, and an index whose host is down or out
of service refuses calls.
The test enables `service.outage` and `fault.Points` (the faults at
every fault point):

<<< @/../examples/tutorial/ch5/kv_test.go#opts

It then checks that every acknowledged write is in the index once:

<<< @/../examples/tutorial/ch5/kv_test.go#indexed

The test passes with every kind of point failure:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20.001s simulated in 5.378s (372x), 4832393 steps
    coverage (seeds that reached it, and times summed over seeds):
          ...
          point index.add: fail                               29 seeds ( 29.0%)      368 times
          point index.add: fail-after                         24 seeds ( 24.0%)      276 times
          point index.add: slow                               28 seeds ( 28.0%)      610 times
          point index.add: stopped                            46 seeds ( 46.0%)     2087 times
--- PASS: TestStore (4.60s)
```

## Breaking it

The planted bug `NewKeyOnRefused` treats a refusal as "nothing
happened", and retries under a fresh key. Seed 2 fails:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ KV_PLANT=NewKeyOnRefused go test -run TestPlanted -v
seed 2 failed: final check "every acknowledged write indexed once" failed: "c0-w6" is in the index 41 times
```

`mirror` logs each attempt with `dst.Logf`, which does nothing in
production. The replay shows the same write arriving again and again:

<!-- recorded: examples/tutorial/ch5 -->
```text
$ KV_PLANT=NewKeyOnRefused go test -run '^TestPlanted$' -dst.seed=2 -dst.v
227.888544ms mirror c0-3: attempt 2 as c0-3: index: request refused
247.890545ms mirror c0-3: attempt 3 as c0-3-2: index: request refused
...
10.000218665s mirror c2-3: attempt 430 as c2-3-429: <nil>
...
10.166368023s mirror c0-3: attempt 1 as c0-3: <nil>
```

The index was down. After each refusal, the mirror changed its key, and
when the index came back at 10s, the write landed as `c0-3-244`.
Meanwhile the client had no reply, so it retried 40 times. Each retry
applied nothing new in the store, but started another mirror, and each
mirror landed under a key the index had never seen. The result was 41
documents for one write.

The fix is to tie the key to the write, not to the attempt, because one
write can be mirrored more than once.

## What's missing

Here, the code already logged what mattered. Usually you don't know in
advance what to log. [Chapter 6](/tutorial/6-a-failing-seed) works a
failing seed with the bundle, `dst explain`, and a debugger.
