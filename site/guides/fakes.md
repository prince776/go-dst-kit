# Faking the services you call

A service the simulation can't run, such as an object store, a managed
database or a payments API, becomes a **fake** in your tests: an
ordinary Go type, written by you, with the same interface as the real
client. A fake that always succeeds tests very little. It must also fail
the way the real service does, at times the seed chooses.

## Which tool for which fault

Most faults need nothing from you beyond enabling them:

| What goes wrong | Enable | You write |
|---|---|---|
| Your host loses power | `host.power-loss` (or `host.crash`: kills and power loss on one schedule) | nothing: recover on restart |
| Your process dies, the host stays up | `process.kill`: the disk keeps unsynced writes | nothing |
| A graceful stop (a deploy) | `process.terminate`: SIGTERM, then a grace period | a SIGTERM handler, if needed |
| Your disk loses or tears unsynced writes | `faults.PowerLossEffects()` | nothing |
| Your disk fills, or its calls fail | `disk.full`, `disk.errors` (every `disk.errors.*`) | nothing: handle the errors |
| The network between your hosts | `link.cut`, `link.cut-one-way`, `faults.Network()` | nothing |
| Your process or host stalls (GC, VM freeze) | `process.pause`, `host.pause` | nothing |
| A service you call fails, times out, is slow | `points`: its fake's fault points | a test-side wrapper: one `dst.Call` per method |
| That whole service goes down | `service.outage`, with a service host (`h.Service`) | points named `service.op` |
| A service *answers* with an error (429, 503) | `dst.Inject` in the fake | the error response |
| Your own code should take a rare legal path | `dst.Buggify` ([Buggify](/guides/buggify)) | the other path |

Enable them with `fault.Enable(...)` in `Options.Faults`. [The fault
model](/reference/fault-model) has the full list.

## Designing a fake with faults

Your program doesn't change for a fake. It takes the service's client
through its constructor, and `main` passes the real one. Build the test
side in two layers:

1. **A plain fake:** a correct in-memory client with the real one's
   interface, usable in any test.
2. **A wrapper that adds faults,** with the same interface. Each of its
   methods is one `dst.Call` around the fake's method, named
   `service.operation`. The test passes the wrapper to the program.

Here is such a wrapper for an object store. It lives in the test code:
the program never sees it.

<<< @/snippets/fakes/wrapper_test.go#wrapper

The fake stays simple and correct, and every failure comes from the
wrapper, at times the seed chooses. The wrapper takes its World from the
context the program derived from its own World.

The test gives the service a **service host** too, the endpoint its
calls cross; its process does nothing but stay up:

<<< @/snippets/fakes/wrapper_test.go#service

`service.outage` powers the host off, and a cut link holds a request or
its reply ([Services you don't run](/guides/services)).

If an operation has effects in several steps, such as a debit and then
a credit, mark each place where it could stop with `dst.Step`, inside
the fake's method ([half-done
operations](/guides/services#half-done-operations-dst-step)).

## What a call can do

Each call gets one of these decisions, drawn from the seed:

| Decision | The operation | The caller gets | Models |
|---|---|---|---|
| None | happens | the real result | normal |
| Fail | doesn't happen | `Errors.Before` | refused (503, throttled), connection refused |
| FailAfter | happens | `Errors.After` instead of the result | a timeout or reset after the service acted: the lost reply |
| Stopped at a `dst.Step` | partly happens: the steps before the stop | `Errors.Before` (no reply at all if the stop crashed a service host) | a service that failed partway through the request |

A call can stop at a `Step` only if its operation has steps. A call
chosen to stop that passes every step ends as FailAfter.

Most bugs live in FailAfter, where the write happened but the caller
thinks it didn't. A blind retry then writes twice, and reporting a
failure to the user loses an acknowledged write.

Injected latency waits on the caller's context. If the context ends
first, `Call` returns the context's error, but the operation still
happens unless the decision was Fail. If the context has already ended
when the call starts, the request is never sent. The fake should
therefore act like a server that has received the request, and not give
up because the caller's context is done: its work runs with the context
`Call` hands the operation, which carries the service's World and no
cancellation from the caller. On a service host that work is the service
host's, so a crash of the service host interrupts it and a crash of the
caller's host doesn't.

If you already write wrappers with error hooks before and after the
call, Fail is the error before the call and FailAfter the one after it.
The difference is that the runner chooses them from the seed, so a
failure replays, the rates vary per seed, and each firing is counted.
`dst.Do` is `Call` for an operation that returns only an error and takes
no context. Both of its faults return `dst.ErrInjected`.

## Choosing the errors

Return what your real client returns. Map "definitely not done" (a 503
before processing, a failed precondition) to Fail, and "don't know" (a
timeout) to FailAfter. If your real client can't tell them apart, use
one error for both, so that your code treats every error as possibly
applied.

- **A read** has no side effects, so use one error for both.
- **A write** is where FailAfter matters.
- **A read with side effects** (a consuming queue receive, a lease
  renewal) is a write.
- **A multi-step operation** (a multipart upload) gets one point per step.

## Model the answers too

`dst.Call` can't make a service *answer* with an error response, and an
error response is easy to mistake for a real answer and save. Model the
documented failure modes in the fake with `dst.Inject`. At least:

| Service | Model at least |
|---|---|
| A database | throttling (the request didn't run), timeouts that may have committed, not found, precondition failed, latency |
| An object store | not found, precondition failed, throttling, a write that committed but whose reply was lost |
| An HTTP API | 4xx for bad requests, 429 with retry-after, 500/503, slow answers, errors inside a 200 |
| A webhook sender | at-least-once delivery, duplicates, any order, retries after a non-2xx |

## Rates, names and coverage

- **Names** are `service.operation`. `service.outage`, with a service
  host (`h.Service`), takes the whole service down for a while.
- **Rates** are drawn per seed. A point is quiet in a third of the
  seeds. In the others, 0.1% to 20% of its calls fail (a random share of
  them after acting), and calls are sometimes slowed by 1ms to 1s.
  Adding a point leaves the other points' draws unchanged.
- **Turning them on:** `fault.Points` enables every point. To enable
  some, name them: `fault.Enable("objstore.put")`, or `"objstore.*"` for
  the family. `Off` takes names too. A name that no seed reached fails
  the sweep, as it may be a typo.
- **Overrides:** `Options.Points` sets points by name prefix, for the
  points that are on. For
  example, `{"objstore.": {}}` silences the object store, and
  `{"objstore.put": {FailAfter: 0.1}}` loses 10% of the replies to
  `put`.
- **Coverage:** firings are counted as `point NAME: fail`,
  `: fail-after`, `: slow`, `: stopped` or `: outage`. Declaring one
  with `h.Sometimes` in setup fails a sweep in which no seed reached
  it. The runner counts the firings, so the marker it returns goes
  unused:

<<< @/snippets/fakes/require.go#require-point

::: warning Crashes need something slow
With instant fakes, crashes land only *between* requests. Give fault
points latency: enable `points.latency`, or set `Slow` and `Latency` in
`Options.Points`. A service can pass a
thousand crash seeds with instant calls and fail most of them once the
calls are slow.
:::

## Resources your fake hands out

The World's own handles (files, connections, listeners) are tracked for free by the [leak detectors](/guides/leaks), in a fake or a device as anywhere else. A resource your own code hands out (a blob reader, a transaction, a lease, a session) is tracked only if it calls `dst.Opened` ([Your own resources](/guides/leaks#your-own-resources-fakes-and-devices)).

<<< @/snippets/leaks/leaks.go#fake-resource

## Under race detection

[Race detection](/guides/race) treats a fake as a device. The operation
`dst.Call` runs is device code, on the caller's goroutine or on a
service host's, and so are the goroutines and timers it starts. A race
inside the fake is its own business and dropped. A race between the fake
and the program, such as the program reading the fake's state without
its lock, is reported. The [device rules](/guides/devices#under-race-detection)
apply.

A function of the program's that the operation calls (a visitor, an
`io.Writer`, a watch callback) must run through `dst.Callback`. Without
it the function runs as the fake's code, and a race between two of its
calls goes unreported:

<<< @/snippets/race/race.go#callback

In the real World, and without race detection, `dst.Callback` just calls
the function: no allocation, no yield, no random draw.

## When a run ends

Goroutines that are still blocked when a run ends stay parked for good,
because Go can't stop a goroutine. One that holds your fake keeps
everything the fake holds in memory, for every seed the worker runs.
Empty the fake with `h.OnRelease` in the setup function:

<<< @/snippets/fakes/release.go#release

The runner calls each such function once, in order, when the run's
result is complete and after the devices are released. No simulated
goroutine runs again, so the function needs no lock. Leave the fake in a
state that is safe to hold, though nothing calls it afterwards. A run
that the watchdog aborted isn't released.

Next: [Rare paths in your own code: Buggify](/guides/buggify).
