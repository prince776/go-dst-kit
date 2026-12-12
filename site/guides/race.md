# Race detection

Two goroutines that touch the same memory without synchronisation, one
of them writing, make a data race. Go's race detector finds them in an
ordinary test. In a simulation it finds almost nothing, because the
scheduler runs one goroutine at a time and its hand-offs look like
synchronisation to the detector.

**Race detection** makes the race detector see a simulated run the way
it sees the real program. The program's data races fail the seed. The
simulation's own memory traffic, between its scheduler, its devices and
its harness, is not reported.

```sh
go test -race -dst.race ./...
```

or in the test itself, so CI and everyone else gets it:

<<< @/snippets/race/race.go#turn-on

It needs a `-race` build. Without `-race` the option is accepted and does
nothing: the test logs one line saying race detection is off, and the
sweep runs as usual.

It is one of the [detectors](/guides/detectors).

## What it finds

This counter forgets its lock, and two goroutines serve a request each:

<<< @/snippets/race/race.go#racy

Every seed fails with a `RaceError`, kind `race`. Trimmed:

```text
seed 1 failed: data race: read by example.com/app.(*counter).serve (app.go:34) vs write by example.com/app.(*counter).serve (app.go:34)
  Read at 0x00c0000fe3f0 by goroutine 14:
    example.com/app.(*counter).serve
        /src/app/app.go:34
    example.com/app.TestServe.func1.1
        /src/app/app.go:40
  Previous write at 0x00c0000fe3f0 by goroutine 15:
    example.com/app.(*counter).serve
        /src/app/app.go:34
    example.com/app.TestServe.func1.2
        /src/app/app.go:41
race detection: 1 race reports in the seed's race pass, 1 kept
replay: go test -race -run '^TestServe$' -v example.com/app -dst.seed=1 -dst.v -dst.race
```

The sweep ends with a summary line:

```text
race detection: 3 seeds, 3 race reports in their race passes, 3 kept (3 seeds failed by them)
```

The detector reports a race when the two accesses are unordered in Go's
memory model, whatever order this run took them in. In this run the two
goroutines never overlapped. They still race, because nothing orders
them.

## Reading a finding

- **The first line names the two sides.** Each is the access (read or
  write) and the function and file:line that made it. Look there first.
- **A device's side** reads `write by device code F, called from G`: F is
  the device's (or fake's) own frame, and G is the program's call that
  led to it. Fix the program at G, or the device at F if it shares state
  it shouldn't.
- **The stacks** follow, one per access, as the race detector printed
  them, cut where the simulated goroutine starts. The address is the raced
  word's in this run.
- **The verdict line** counts the race pass's reports: kept, and dropped
  by why ([below](#how-it-s-controlled)).
- **Several races** are shown up to 8, one per distinct pair of places,
  then `... and N more`.
- **A lost stack** is said in so many words. The race detector keeps
  little history by default here ([the knobs](#the-knobs)). Replay the
  seed with a larger one.

The replay line asks for `-race` and `-dst.race`, so the replay finds the
same race.

To fix one, order the two accesses the way Go orders them: a lock both
take, a channel between them, a `WaitGroup`, an atomic. Here, take the
counter's lock:

<<< @/snippets/race/race.go#fixed

## How it's controlled

| | |
|---|---|
| **Enabled by** | `-dst.race` or `Options.Race`. |
| **Needs `-race`** | Without it, race detection is off and the test logs a line saying so. It runs only in worker processes. Where seeds run in the test's own process (`-dst.inprocess`, a platform without workers), it is off, and the sweep says so. `RunSeed` and `RunPath` run without it too, silently: they have no test to log to. |
| **The two passes** | Each seed runs twice in its worker. The **race pass** runs without the checks between steps (`Always`, `State`, `Progress`, the heap check), and its races fail the seed. The **invariant pass** is the run as without race detection, and its checks, failures and exploration signals are the seed's. A check reading memory between steps would make the race detector forget that word's history, and hide the program's later race on it. |
| **What's reported** | A race with the program on at least one side: two program goroutines, the program and a device or fake (a buffer it keeps, state it hands out), the program and a check goroutine of the test's. Also two runs' schedulers racing in one process, which is a bug of the kit's. |
| **What's dropped** | A race between two device-code sides: a device's or a fake's own internals. A race on one of the scheduler's goroutines, or in the kit's code. A race whose two sides are both in `_test.go` files. The verdict line counts each. |
| **Devices and fakes** | Judged alike: the built-in disk and network, [your own devices](/guides/devices), named devices (`dsttest.Device`, [in a package of their own](/guides/custom-devices#under-race-detection)) and fakes behind `dst.Call` are all device code. Each must keep the [device contract](/guides/devices#under-race-detection). |
| **Workers** | The race detector reports a pair of stacks once per process. So a worker that kept a race retires after that seed, and the next seed gets a fresh worker. |
| **Effect on the run** | None on the run itself: a seed takes the same steps with race detection on or off. But the invariant pass is the seed's second run in its worker process, so a program with package-level state starts it with what the race pass left there, and its history can differ from the same seed in a sweep without race detection ([limits](/limits#race-detection)). The determinism check leaves race findings out, because a second run in another process may report the same race differently. |
| **Cost** | Two runs a seed under `-race`. On real systems' seeds, about 1.8x to 9x a `-race` run without race detection. [Internals](/internals/race#what-it-costs). |

## What it reports that may surprise you

A test often watches the program from a goroutine of its own. In a
simulation that looks safe: the watcher never runs at the same time as
the program. In Go's memory model it is a race all the same:

<<< @/snippets/race/race.go#monitor

```text
data race: read by example.com/app.TestServe.func1.2 (app_test.go:65) vs write by example.com/app.(*counter).serveLocked (app.go:51)
```

The program locks `served`. The watcher doesn't, so a real deployment
with a real monitoring goroutine could read a torn value. Take the
program's lock, as its own readers do:

<<< @/snippets/race/race.go#monitor-locked

If the program has no lock to take, read the state through a method that
takes one, or send it over a channel. A race between two sides that are
both in `_test.go` files is never reported, so a watcher racing only
with other test code passes.

## What it can't see

Race detection finds only what the race detector finds in the run:
races on paths no seed reaches go unseen. Like plain `-race`, it may
miss a race in some runs. Races inside a device's or fake's code are
its own business and dropped. A device that calls the program back from
its own timer, or a fake that calls it without `dst.Callback`, runs the
program's code as device code. The full list is in the
[limits](/limits#race-detection).

## The knobs

| Option | Flag | Default | Meaning |
|---|---|---|---|
| `Race` | `-dst.race` | off | report the program's data races, under `go test -race` |

The workers run with these `GORACE` settings, which the verdict relies
on. Your own `GORACE` is passed on with these keys replaced:

| Key | Value | Why |
|---|---|---|
| `halt_on_error` | 0 | most reports are dropped, so the first must not end the worker |
| `suppress_equal_stacks` | 1 | a repeated pair of stacks is reported once; turning it off costs about 4x |
| `suppress_equal_addresses` | 0 | a later seed's race on a reused address is still reported |
| `strip_path_prefix` | removed | the filter reads full file paths |
| `log_path` | the worker's own | the worker reads its reports there |
| `history_size` | 0 | the default here, and yours if you set one: raise it (up to 7) when a finding says a stack was lost |

Next: [Running in CI](/guides/ci).
