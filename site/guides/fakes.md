# Faking the services you call

A service the simulation can't run, such as an object store, a managed
database or a payments API, becomes a **fake**. A fake that always
succeeds tests nothing: it must fail the way the real one does, on the
seed's schedule.

## Which tool for which fault

Most faults need nothing from you:

| What goes wrong | Enable | You write |
|---|---|---|
| Your host loses power | `host.power-loss` (or `host.crash`: kills and power loss on one schedule) | nothing: recover on restart |
| Your process dies, the host stays up | `process.kill`: the disk keeps unsynced writes | nothing |
| A graceful stop (a deploy) | `process.terminate`: SIGTERM, then a grace period | a SIGTERM handler, if needed |
| Your disk loses or tears unsynced writes | `faults.PowerLossEffects()` | nothing |
| Your disk fills, or its calls fail | `disk.full`, `disk.errors` (every `disk.errors.*`) | nothing: handle the errors |
| The network between your hosts | `link.cut`, `link.cut-one-way`, `faults.Network()` | nothing |
| Your process or host stalls (GC, VM freeze) | `process.pause`, `host.pause` | nothing |
| A service you call fails, times out, is slow | `points`: its fake's fault points | one `dst.Call` per method |
| That whole service goes down | `service.outage`, with a service host (`h.Service`) | points named `service.op` |
| A service *answers* with an error (429, 503) | `dst.Inject` in the fake | the error response |
| Your own code should take a rare legal path | `dst.Buggify` ([Buggify](/guides/buggify)) | the other path |

Enable them with `fault.Enable(...)` in `Options.Faults` (full list in
[the fault model](/reference/fault-model)).

## Designing a fake with faults

Build it in two layers:

1. **A plain fake:** a correct in-memory client with the real one's
   interface, usable in any test.
2. **A wrapper that adds faults,** with the same interface: each method
   is one `dst.Call`, named `service.operation`, around the fake's
   method.

<<< @/snippets/fakes/faulty.go#wrapper

The fake stays simple and correct; every failure comes from the
wrapper, on the seed's schedule. In production, wrap the real client the
same way: in the real World `dst.Call` just runs the operation.

If an operation has effects in several steps (a debit, then a credit),
mark each place it could stop with `dst.Step` ([half-done
operations](/guides/services#half-done-operations-dst-step)).

## What a call can do

Each call gets one of these, drawn from the seed:

| Decision | The operation | The caller gets | Models |
|---|---|---|---|
| None | happens | the real result | normal |
| Fail | doesn't happen | `Errors.Before` | refused (503, throttled), connection refused |
| FailAfter | happens | `Errors.After` instead of the result | a timeout or reset after the service acted: the lost reply |
| Stopped at a `dst.Step` | partly happens: the steps before the stop | `Errors.Before` (no reply at all if the stop crashed a service host) | a service that failed partway through the request |

A call can stop at a `Step` only if its operation takes steps; a call
chosen to stop that passes every step ends as FailAfter.

Most bugs live in FailAfter: the write happened and the caller thinks it
didn't. Blind retries write twice; reporting failure loses an
acknowledgement.

Injected latency waits on the caller's context. If the context ends
first, `Call` returns its error, but the operation still happens unless
the decision was Fail. A context already done means the request is
never sent. So the fake should act like a server that has the request,
not give up because the caller's context is done.

If you already write wrappers with pre- and post-call error hooks, Fail
is the pre-call error and FailAfter the post-call one; the runner
chooses them from the seed, so a failure replays, rates vary per seed
and each firing is counted. `dst.Do` is `Call` for an operation that
returns only an error and takes no context: both faults return
`dst.ErrInjected`.

## Choosing the errors

Return what your real client returns. Map "definitely not done" (a 503
before processing, a failed precondition) to Fail and "don't know" (a
timeout) to FailAfter. If your client can't tell them apart, use one
error for both, so your code treats every error as possibly applied.

- **A read** has no side effects: use one error for both.
- **A write** is where FailAfter matters.
- **A read with side effects** (a consuming queue receive, a lease
  renewal) is a write.
- **A multi-step operation** (a multipart upload) gets one point per step.

## Model the answers too

`dst.Call` can't make a service *answer* with an error, and an error
response is easy to save as an answer. Model (with `dst.Inject`) the
documented failure modes:

| Service | Model at least |
|---|---|
| A database | throttling (the request didn't run), timeouts that may have committed, not found, precondition failed, latency |
| An object store | not found, precondition failed, throttling, a write that committed but whose reply was lost |
| An HTTP API | 4xx for bad requests, 429 with retry-after, 500/503, slow answers, errors inside a 200 |
| A webhook sender | at-least-once delivery, duplicates, any order, retries after a non-2xx |

## Rates, names and coverage

- **Names** are `service.operation`. `service.outage` with a service
  host (`h.Service`) takes the whole service down for a while.
- **Rates** are drawn per seed: quiet in a third of seeds, otherwise
  0.1% to 20% of calls fail (a random share after acting), sometimes
  slowed by 1ms to 1s. Adding a point leaves the others' draws unchanged.
- **Overrides:** `Options.Points` sets points by name prefix:
  `{"objstore.": {}}` silences the object store,
  `{"objstore.put": {FailAfter: 0.1}}` loses 10% of put replies.
- **Coverage:** firings count as `point NAME: fail`, `: fail-after`,
  `: slow`, `: stopped` or `: outage`. Declaring one with `h.Sometimes`
  in setup fails a sweep in which no seed reached it; the runner counts
  the firings, so the marker it returns goes unused:

<<< @/snippets/fakes/require.go#require-point

::: warning Crashes need something slow
With instant fakes, crashes land only *between* requests. Give fault
points latency (`Options.Points` with `Slow`): a service can pass a
thousand crash seeds with instant calls and fail most once they're slow.
:::

## When a run ends

Goroutines still blocked when a run ends stay parked for good: Go can't
stop a goroutine. One that holds your fake keeps everything the fake
holds, for every seed the worker runs. Empty the fake with
`h.OnRelease`:

<<< @/snippets/fakes/release.go#release

The runner calls each function once, in order, when the run's result is
complete, after the devices are released. No simulated goroutine runs
again, so it needs no lock. Leave the fake safe to hold: nothing calls
it afterwards. A run the watchdog aborted isn't released.

Next: [Rare paths in your own code: Buggify](/guides/buggify).
