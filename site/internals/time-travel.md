# How time-travel debugging works

A failing seed can be stopped at any step, because the run that failed is
deterministic. [Time-travel debugging](/guides/time-travel) says what to
type. This page says why it works and what it costs.

## Prior art

Debuggers that move backwards usually record the program. Replaying the
recording gives every instruction again, in either direction.

- **rr** records a Linux process tree and replays it under gdb, with
  reverse-continue and reverse watchpoints. It runs on Linux, on x86 and
  some ARM CPUs ([rr-project.org](https://rr-project.org/)). Delve can
  replay an rr trace with `--backend=rr`
  ([GoLand's guide](https://www.jetbrains.com/help/go/debugging-with-mozilla-rr.html.md)).
- **Undo's UDB** offers reverse debugging for Go through a Delve fork,
  `--backend=undo`, with a license key ([Undo's docs](https://docs.undo.io/GoDelve.html)).
- **Delve** has `rewind`, `checkpoint` and the `rev` commands, but they
  work only against such a recorded backend
  ([source](https://raw.githubusercontent.com/go-delve/delve/master/pkg/proc/gdbserial/gdbserver.go)).
  Upstream Delve on macOS has none of them.
- **Pernosco** adds dataflow queries over rr recordings
  ([pernos.co](https://pernos.co/)).

They record one process tree at instruction level, and they don't know
that your goroutines belong to different hosts of a simulated cluster.

Deterministic simulation tools replay by seed, and most stop there.
TigerBeetle's VOPR reruns a failure from its seed and commit
([docs](https://docs.tigerbeetle.com/about/vopr)), and madsim from
`MADSIM_TEST_SEED`. Coyote's `--break` attaches the Visual Studio debugger when the
replay reaches the bug ([Coyote docs](https://microsoft.github.io/coyote/get-started/using-coyote)).
We found no tool in that group that stops at a chosen step.

**Antithesis** goes furthest. It snapshots a whole system under a
deterministic hypervisor, so you can rewind to a moment before a failure,
attach a debugger, change something and compare ([Antithesis docs](https://antithesis.com/docs/product/debugging/)).
It is hosted, and its unit is a container, not a goroutine's step.

This kit takes the replay route, with the simulation's own structure:
the unit is the scheduler's step, the machines are the simulation's
hosts, and nothing needs a recorder or a platform, because the run is
the recording.

## The run is the recording

A seed fixes every choice of a run: scheduling, faults, time, the
program's randomness. The same seed on the same code plays the same
steps ([determinism](/internals/determinism)). So the state at step N
needs no snapshot: run the seed to step N and stop. A failing seed's
bundle also holds the events of the run and its **step list**, one record
per step: the goroutine that took it, the code it resumed at and handed
off at, the decision's hash and the hash of the random draws.

"Go back" is therefore "run again to an earlier step". It costs a replay,
about two seconds for the 23,000 steps of the tutorial's seed. In return,
nothing is recorded in a sweep, and stepping adds no cost to your
program.

## Stopping between steps

The scheduler runs one goroutine at a time, and hands a baton from one
goroutine to the next. Two stops use that.

**`StopAt`, for `dst explain`.** `-dst.at=N` makes the scheduler stop at
the start of step N, on the scheduler's own goroutine between steps,
where the `Always` checks run. Step N's goroutine is picked, and none of
its code has run. The run captures the cluster there and ends without
failing ([at-stops-between-steps]): each goroutine's name, what it waits
on, its stack cut to the program's frames, each component's `Describe()`,
and the watches' values.

**The trap, for `dst debug`.** `-dst.breakat` stops differently: the
goroutine that takes step N calls a hook as it wakes up
(`Task.breakHere`), on its own goroutine, so the debugger's selected
goroutine is the one that is about to run. The hook does two things:

1. It fills `dsttest.debugWhere`, a plain struct: the step, the time, the
   moment asked and resolved, the host, the process, the goroutine, its
   waker, its frames as full and short sites, the last events and the
   watches.
2. It calls `stopAtStep`, a `//go:noinline` function whose body is
   `runtime.Breakpoint()`.

Delve stops in `stopAtStep` (it skips the `runtime.Breakpoint` itself).
The session script runs to that trap with `raw_command`, which prints no
stop report of its own, and finds the frame by name. It reads `debugWhere`
with `eval`, so there is no global state to match, and prints `where`.
Then it finds the frame where the goroutine resumes in your code. That is
its innermost program frame, the same one `where` lists first. If the
goroutine has none (the runner's own check phase), it is the innermost
frame outside the scheduler and the World layer.

Delve can't run `next` or `step` from a frame other than the topmost, so
the script sets a breakpoint at that frame's return address, continues to
it, clears it, and lists the source there. Only the kit's code between the
trap and your frame runs (the goroutine returning through the baton
handoff), so the step has not begun and the program's state is the trap's:
the test compares your variable and the scheduler's step in that frame
with what the trap recorded. A breakpoint of your own at the same address
is left alone. `into` is kept as a command that does nothing, for old
habits. The watchdog and the stall warnings are off while the trap is
armed, because a debugger's pause stops the simulation, not the clock.

## Moments

A moment resolves to a step **offline**, from the bundle's events and
step list (`internal/moment`). The test binary uses the same resolver for
`-dst.breakat=MOMENT`, with `-dst.momentsfrom=DIR` to find the bundle, so
`dst explain` and the session agree. A moment is one of two kinds:

- **After an event:** a fault, a log line, a marker, a watch change. The
  event has the step it happened in, and the moment is the start of the
  step after. The cluster has the event's effect.
- **Before a step:** `t=`, `prev G`, `next G`, `waker`, a number. The
  moment is the start of a step that a goroutine takes, so you can watch
  that goroutine do it.

Offsets (`+3`) move the step. Relative moments count from the failing
step, or from `-dst.from=STEP`, which is the step a `goto` leaves. An
unknown, ambiguous or out-of-range moment is an error with the nearest
candidates ([moment-never-guesses]).

## `goto`

The script's `goto` does not move a running program backwards. It
restarts the process with the new arguments (`-dst.breakat=MOMENT`,
`-dst.from=` the current step) and continues to the trap, so a `goto` is
a full replay. Your breakpoints are switched off for that replay and back
on after it, because one in the client code would stop the replay before
the moment. Delve's `restart` keeps them. If the new moment doesn't
resolve, the replay stops at `-dst.from` with the resolver's error in
`debugWhere.Error`, so the session stays where it was.

## The drift check

A replay of the bundle's seed is right only if the code is the bundle's.
An edited program, another Go version or a binary of another build plays a
different run, and a step number would then name the wrong step. Each
stop checks it:

- `dst explain` passes the bundle's hashes for the step as `-dst.athash`,
  and the run compares its own. If they differ, the capture carries the
  run's step list, and `dst explain` names the first step at which the
  runs part, as `dst diff` does, and prints nothing else.
- A debug run compares at the trap: the hash of its decisions and of its
  random draws at the step, against the bundle's record of that step
  ([debug-detects-drift]). If they differ, the stop's first line says the
  code no longer plays the bundle's run and shows the first step that
  differs. A debug binary is built without optimisations, so a function
  may have another name there (an inlined one). The check compares only
  hashes, and takes the steps before the first different hash as equal.
- A run that ends before the trap says so on stderr.

## Wakers and wait objects

A run that records its steps (`-dst.at` and `-dst.breakat`, never a sweep)
keeps, for each goroutine, how it last became runnable
([wakers-name-the-edge]):

- the step, and the goroutine whose step did it;
- the kind: a goroutine's wake-up (a channel send, an unlock), a spawn, or
  a timer, with the step the timer was armed at;
- the object it waited on, such as `dst.Cond#2470`, numbered among its
  kind in the order the run first used them ([waits-name-their-object]);
- for a callback, the machine whose timer or device callback it was.

A device's delivery or completion arrives as a callback. The World layer
can't tell a timer from a delivery, and all the scheduler knows is the
machine, so the explanation names only that.

**Groups.** `dst explain` groups goroutines that wait at the same code on
the same kind of object, and prints the stack once.

## Watches

`h.Watch` registers a function. In a run that records its events, the
runner calls the function after each step, compares `fmt.Sprint` of the
value with the last one, and logs a `watch` event on a change: the step,
the old and the new value, and the goroutine that ran the step. Progress
quantities and state hashes go through the same loop.

- **A baseline.** The first look at a watch, whenever it is registered, is
  its baseline. A watch registered late (a setup that waits) has changes
  only after its first look ([watch-first-look-is-baseline]).
- **Determinism.** The function is read twice at a step. A different
  value the second time fails the run, naming the watch.
- **Not in sweeps.** A run that doesn't record events never calls the
  function ([watch-not-in-sweeps]).
- **The bundle.** A failing seed's bundle is a rerun with events, so it
  holds the changes. A change inside step 1, before the first look, is
  not logged.

## The environment a test reads

A replay that doesn't get the variables the test read plays another run
(chapter 6 plants its bug from `KV_PLANT`). Go's testing package already
keeps a log of them: with `-test.testlogfile=FILE` it writes `getenv NAME`
for each `os.Getenv` and `os.LookupEnv` (`os` calls `internal/testlog`, and
`testing/internal/testdeps` writes the line), which is how `go test`
decides what a cached result depends on. The log holds names only, and is
written as the process's tests end.

So when a sweep has a failing seed, the coordinator runs the test binary
once more on that one path, in a process of its own (a worker never ends
its tests), with the log on, and reads the names. For each name it records
whether the variable is set in its own environment. The names go into the
bundle's manifest, never values: a value can be a secret, and bundles are
shared. Go's and the kit's own variables (`GOMAXPROCS`, `GODEBUG`,
`GORACE`, the other `GO*` settings, `DST_*`, the test runner's `TEST_*`,
`PATH`, `HOME`, `TMPDIR` and a few more) are left out: the runtime and the
kit read them on every run.

`dst explain` and `dst debug` compare the names with their environment
before they build or replay, and stop at a difference. The seed's
`replay:` line starts with `NAME=…` for each that was set, the `…`
standing for the value it had.

## The cached binaries

`dst explain` and `dst debug` build the seed's test binary once, and keep
it in `DIR/.dst-at`. The file's name is a hash of the package, its build
flags, the Go version and platform, and the contents of the Go files of
every non-standard package the test depends on (the kit's own included),
with `go.mod` and `go.sum`. Edit any of them and the next query builds
again. Then the drift check catches an edit that changes the run.

`dst debug` keeps a second binary, built with `-gcflags=all=-N -l`, so a
debugger sees variables and lines as written. The two don't evict each
other. The first debug build recompiles the standard library without
optimisation, which took about 12 seconds with a cold build cache and
one to three seconds after.

Each query runs the binary with the seed's replay arguments in the
package's directory, so relative paths in the test mean what they did.

## The served timeline

`dst timeline DIR -serve` is a small `net/http` server in `cmd/dst`. It
serves the same page that the command writes without `-serve`, and one
endpoint, `/api/explain?moment=M`, which runs what `dst explain DIR M -json`
runs (the same cached binary, the same drift and environment checks) and
returns the same JSON. `/api/info` names the bundle's directory and step
count. The page opened from disk never calls either: it asks only when its
address isn't `file:`, and shows the slider and panel only if `/api/info`
answers.

- **Loopback only.** It listens on `127.0.0.1` and a free port. A request
  must come from a loopback address, name `127.0.0.1` or `localhost` with
  the server's port as its Host, and carry no Origin of another site: a web
  page you have open can't use it, even by pointing a DNS name here.
- **One replay at a time, the newest wins.** A request first cancels the
  one before it (its test binary is killed), then waits for the single
  replay slot. The cancelled request answers `409` with `superseded`, which
  the page ignores. A closed tab cancels its request the same way.
- **Errors are answers.** A moment that names nothing, a drift, a changed
  environment answer `422` with `{"error": text}`, which the panel prints.

## What it costs

- **In a sweep: nothing.** The scheduler's wake-up bookkeeping, the
  goroutine labels and the watch functions are all off. Each is gated on
  one compare in a place that is already slow (`spawn`, the step record),
  and none moves a decision. The determinism golden checks it.
- **In a debug or explain run:** the step records and waker tracking, a
  per-goroutine pprof label under `-dst.breakat`, and the watch functions
  after each step. The simulated time of the run is the same.
- **A query:** a replay to the step, about two seconds for 23,000 steps,
  after a first build of one to twelve seconds.
- **Disk:** the two binaries in the bundle's `.dst-at`.

For what it can't do, see the [limits](/limits#time-travel-debugging).
