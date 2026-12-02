# Faking the services you call

You need this when your system talks to a service the simulation can't
run, and the test needs a fake that fails the way the real one does.

Your system talks to things you don't run: an object store, a managed
database, a payments API, a webhook sender. The simulation can't run
them, so you give it a **fake**. A fake that only ever succeeds tests
nothing, though. The point of a fake here is to fail the way the real
service fails, on the seed's schedule.

## Which tool for which fault

Most faults need nothing from you. Reach for fault points only for what
the runner can't do itself:

| What goes wrong | Enable | You write |
|---|---|---|
| Your host loses power | `host.power-loss` (or `host.crash`: kills and power loss on one schedule) | nothing: the code must recover on restart |
| Your process dies, the host stays up | `process.kill`: the disk keeps unsynced writes | nothing |
| It's stopped gracefully (a deploy) | `process.terminate`: SIGTERM, then a grace period | a SIGTERM handler, if it needs one |
| Your disk loses or tears unsynced writes | `faults.Disk()` | nothing |
| Your disk fills, or its calls fail | `disk.full`, `disk.errors` (every `disk.errors.*`) | nothing: the code must handle the errors |
| The network between your hosts | `link.cut`, `link.cut-one-way`, `faults.Network()` | nothing |
| Your process or host stalls (GC, VM freeze) | `process.pause`, `host.pause` | nothing |
| A service you call fails, times out, is slow | `points`: the fault points in its fake | one `dst.Call` per method |
| That whole service goes down | `service.outage`, with a service host (`h.Service`) | nothing beyond naming points `service.op` |
| A service *answers* with an error (429, 503) | `dst.Inject` in the fake, returning that response | the error response |
| Your own code should take a rare legal path | `dst.Buggify` | the other path |

Enable them with `fault.Enable(...)` in `Options.Faults`; the full list
is in [the fault model](/reference/fault-model).

## A plain fake, and a wrapper that adds faults

Keep the fake plain: a correct, in-memory implementation of the client
interface, usable in any test. Add faults in a wrapper with the same
interface, one `dst.Call` per method:

<<< @/snippets/fakes/faulty.go#wrapper

## The three decisions

Each call through a fault point gets one decision from the seed:

| Decision | The operation | The caller gets | Models |
|---|---|---|---|
| None | happens | the real result | normal |
| Fail | doesn't happen | `Errors.Before` | refused (503, throttled), connection refused |
| FailAfter | happens | `Errors.After` instead of the result | a timeout or reset after the service acted: the lost reply |

FailAfter is where most bugs live. The write happened, and the caller
thinks it didn't. Code that retries blindly writes twice; code that
reports failure loses an acknowledgement.

Injected latency waits on the caller's context. If the context ends
first, `Call` returns the context's error, and the operation still happens
unless the decision was Fail, as with a real service that received a slow
request. A context already done when the call starts means the request is
never sent.

## Choosing the errors

Return what your real client returns in that situation. If the real
service distinguishes "definitely not done" (a 503 before processing, a
failed precondition) from "don't know" (a timeout), map Fail to the first
and FailAfter to the second. If your real client can't tell them apart,
use the same error for both. That forces your code to treat every error
as possibly applied, which is what production demands.

By kind of operation:

- **A read** has no side effects, so a lost reply looks exactly like a
  refused request: map both to the same error.
- **A write** is where FailAfter matters.
- **A read with side effects** (a queue receive that consumes, a read that
  renews a lease) is a write.
- **A multi-step operation** (a multipart upload) gets one point per step.

## Model the answers too

`dst.Call` models a request failing or its reply being lost. It can't make
the service *answer* with an error. Real services do both, and code often
handles them differently. An error response is easy to mistake for an
answer and save. Model the documented failure modes:

| Service | Model at least |
|---|---|
| A database | throttling (the request didn't run), timeouts that may have committed, not found, precondition failed, latency |
| An object store | not found, precondition failed, throttling, a write that committed but whose reply was lost |
| An HTTP API | 4xx for bad requests, 429 with retry-after, 500/503, slow answers, errors inside a 200 |
| A webhook sender | at-least-once delivery, duplicates, any order, retries after a non-2xx |

## Rates, names and coverage

- **Names** are `service.operation`. With `service.outage` on and a
  service host (`h.Service`), the runner takes a whole service down for a
  while, as a real outage would.
- **Rates** are drawn per seed: a point is quiet in a third of seeds,
  otherwise it fails 0.1% to 20% of calls (a random share of them after
  acting), sometimes slowed by 1ms to 1s. Adding a point doesn't change
  the other points' draws.
- **Overrides:** `Options.Points` sets points by name prefix:
  `{"objstore.": {}}` silences the object store,
  `{"objstore.put": {FailAfter: 0.1}}` loses 10% of put replies.
- **Coverage:** each firing counts as `point NAME: fail`, `: fail-after`,
  `: slow` or `: outage`, so `h.Expect("point objstore.put: fail-after")`
  makes sure the ambiguous case was reached.

::: warning Crashes need something slow
If your fakes answer instantly, a request takes no simulated time, and
crashes can only land *between* requests, never inside one. Give your
fault points some latency (`Options.Points` with `Slow`). One service
passed 1,000 crash seeds, and failed most of them once its calls were
slow.
:::

## Buggify

`dst.Buggify(w, name)`, after FoundationDB's BUGGIFY, is a point in your own
code. It returns true now and then in a simulation (active in about a
quarter of seeds, then on about a quarter of calls) and always false in
the real World. Use it to take a legal but rare path: a tiny buffer, an
early flush, a spurious retry.

<<< @/snippets/fakes/faulty.go#buggify

Next: [Proving your checks work](/guides/proving-checks).
