# Runs and worker processes

This page explains where a sweep's seeds run, and why they run in
processes of their own.

## Runs, sweeps, workers

A **run** is one seed (or one [path](/internals/determinism)) of a test,
from start to finish, in a simulated World. A **sweep** is a test's many
runs, started by `dsttest.Run`, `Sweep`, `Explore` or `Plants`.

The test's own process, the **parent**, runs none of them
([no-seed-in-coordinator]). The one exception is a single `-dst.seed`
replay, which runs in the parent. The parent starts **worker
processes**, which are copies of the test binary, and hands each worker
one seed at a time over a pipe. Each worker runs the seed and sends back
the Result. Only the parent decides what runs next (exploration's
forks, determinism reruns, a bundle's rerun), and it builds the
Report.

```text
 go test ─► parent: the test function ─► Sweep ─┬─► worker 1: seed 1, seed 4, ...
            decides what runs,                  ├─► worker 2: seed 2, seed 5, ...
            builds the Report                   └─► worker 3: seed 3, seed 6, ...
                       ▲                                    │
                       └──────── one Result per seed ───────┘
```

`-dst.parallel=N` (`Options.Parallel`, GOMAXPROCS by default) sets the
number of workers. A run executes one goroutine at a time, so each
worker gets GOMAXPROCS 1, however many workers there are, unless you set
GOMAXPROCS or `-test.cpu` ([worker-gomaxprocs]). More Ps would only add
thread wake-ups to each handoff. For example, one worker of tutorial
chapter 5 ran 14 to 20% slower with 2 or 8 Ps than with 1.

## Why processes

- **A death is one failed seed.** `os.Exit` (even `os.Exit(0)`),
  `log.Fatal`, a stack overflow, running out of memory, concurrent map
  writes and signals each end their worker. That seed fails with what
  the worker printed (`EndedError`), and the other seeds run on in a new
  worker ([process-end-is-one-seed]). In a single process, the first of
  these would end the whole test, and the seed that caused it would be
  lost.
- **Memory is returned.** A worker is replaced when it uses up its
  budget, and everything its runs left behind goes with it (below).
- **Parallelism without sharing.** Seeds that run at the same time are
  in separate processes, and share no package variable, `sync.Pool` or
  cache. Seeds that run one after another in the same worker share
  package variables and process-wide pools. `dst.Pool` never pools
  across seeds ([pools-dont-cross-seeds]), and `-dst.freshpools` empties
  the process-wide ones before each seed ([pools-emptied-between-seeds]).
  A seed that depends on what earlier seeds left behind is caught by the
  determinism check's fresh-process rerun ([rerun-fresh-process]).

## Why one process fills up: kill semantics

When a simulated process is killed or loses power, its goroutines are
**halted** at their next World operation and never run again. No
further statement runs, and no deferred function either, just as with a
real `kill -9`. Go has no way to end another goroutine, so a halted
goroutine stays parked, with its stack and everything it references,
until its process exits.

Unwinding the goroutine instead, by running its defers as
`runtime.Goexit` would, is wrong, not just unrealistic. A killed
goroutine's `defer pool.Put(buf)` would put a half-written buffer back
into a process-wide pool, and a later seed in the same process would
pick it up. That would cause panics and nondeterminism in seeds that did
nothing wrong.

So a process that runs many seeds accumulates their halted goroutines.
What those goroutines reference can still be emptied. Once a run's
result is complete, the runner releases the run in place
([released-runs-hollow]):

- the scheduler's tasks, timers, logs and machines;
- every device with a `Release` (`device.Releaser`): simdisk's files,
  simnet's unread and in-flight data, and your own devices' contents;
- the test's checks and hooks, and what they close over (a history);
- whatever your `h.OnRelease` functions empty (your fakes).

A halted goroutine then keeps only a shell: its stack, and what its own
frames hold. The release removes what the kit owns. That is most of the
memory in a small or disk-heavy program, and a few percent in one with
large buffers per connection. This table shows the heap retained per
finished seed, in one process, measured from 40 to 160 seeds:

| Test | Without the release | With it |
|---|---|---|
| Tutorial chapter 5 (replicated store) | 680 KB | 160 KB |
| Tutorial chapter 7 | 700 KB | 165 KB |
| Quickstart (disk) | 322 KB | 195 KB |
| A disk-heavy key-value store | 28.6 MB | 1.8 MB |
| A network-heavy consensus library | 11.7 MB | 11.5 MB; 8.4 MB with an `OnRelease` hook |

The release pays off where the kit holds most of the memory, and does
little where the program's parked goroutines pin their own buffers:

- In the key-value store, 93% was the simulated disk's contents. What
  remains is the store's own log buffers, held by parked goroutines, and
  its test's model.
- In the tutorial, it is mostly the test's own data and the `bufio`
  buffers on its connections.
- In the consensus library, it is the library's own memory: a 256 KB
  `bufio.Reader` per accepted connection, in the frame of a goroutine
  parked at the seed's end, and a 256 KB `bufio.Writer` per pooled
  connection. The kit's share was about 2%.

Nothing can reach a buffer that only a parked frame holds. A pool,
however, can be reached. A 10-line hook that empties the transport's
pool took 3.3 MB off each seed:

<<< @/snippets/fakes/release.go#pool

Beyond that, what bounds memory is the worker's budget, not the
release. Replacing the worker is how that memory is given back.

## How a worker finds its sweep

A worker is the test binary run again, with `-test.run` naming the test
(subtests included). It runs the test function from the start. When it
reaches the call it serves, identified by the test's name and the order
of its calls, it serves seeds there and exits. Code after that call
never runs in a worker.

- **Code before the call runs once per worker.** Keep expensive setup in
  the setup function, or behind a `sync.Once`.
- **Earlier calls return the parent's reports.** Each `Run`, `Sweep`,
  `Explore` or `Plants` call before the one being served runs nothing in
  the worker. It returns the report it returned in the parent, read from
  a file the parent writes ([worker-replays-earlier]), so a test can
  assert between sweeps. Reports larger than 64 MiB in total aren't
  handed over, and those calls return an empty report.
- **The path must not depend on the process.** A run that is made or
  skipped because of the time, randomness, the environment or a map's
  order differs in the worker. The worker refuses rather than serve the
  wrong call ([worker-same-path], [worker-same-call]). `dstlint` reports
  a run started inside a range over a map (`[run-order]`).

When this goes wrong, the sweep's failure says so. Here is the message
for a run made only in the worker (`if os.Getenv("DSTTEST_WORKER") !=
""`, before a subtest's sweep):

```text
dsttest: this worker ran TestExtra again to serve its run 1 of TestExtra/sub, but the
test took another path than in the test's process: it made run 1 of TestExtra
(store_test.go:18), which the test's process hadn't made before that run. The runs a
test makes before a sweep must not depend on what differs between processes (the time,
randomness, the environment, a map's order) ([worker-same-path]).
```

And here is the message for a test that stops in the worker before the
call it serves ([worker-explains-early-end]):

```text
dsttest: this worker ran TestStops again to serve its run 2 of TestStops (runs counted
from 1), but the test failed before reaching it. Its last run before that, run 1 of
TestStops (store_test.go:24), returned the report the test's own did. Make the runs, and
what decides them, independent of what differs between processes (the time, randomness,
the environment, a map's order) ([worker-explains-early-end]).
```

## Budgets and recycling

A worker is replaced when it has used up any part of its budget
(`-dst.budget`, by default `runs:1000,parked:4000` and a share of the
heap) ([worker-recycle]):

| Part | Measures |
|---|---|
| `runs` | runs it has made: seeds, and reruns (determinism, bundles) |
| `parked` | goroutines its runs left halted for good |
| `heap` | memory the Go runtime holds from the OS (heap and goroutine stacks), less what it returned |

The default heap share is a quarter of the machine's physical memory,
divided among the workers, with at least 128 MiB and at most 1 GiB each
([worker-heap-default]). On 16 GB that is 1 GiB each for 4 workers, or
512 MiB each for 8. Where physical memory can't be read (on systems
other than macOS and Linux), it is 1 GiB. On Linux, "physical
memory" is the least of the machine's and the process's cgroup limit (a
container's: cgroup v2 `memory.max` of its cgroup or an ancestor's, else v1
`memory.limit_in_bytes`; "max" is no limit), so a 4 GB container on a 64 GB
host counts as 4 GB, for the worker count as well. A limit set another way
(a VM's, `ulimit`) isn't read: set `heap` and `-dst.parallel` yourself.

`parked` stays at 4,000 whatever the memory size. The memory a parked
goroutine costs (its stack and what it holds) is already counted in
`heap`. The count of parked goroutines bounds the costs that grow with
the number of goroutines whatever the memory: the garbage collector's
stack scans, and the stall watcher's goroutine profiles.

As a rule of thumb, a worker runs about (heap budget ÷ memory retained
per seed) seeds, or (4,000 ÷ goroutines left parked per seed) seeds,
whichever is fewer. For example:

- The consensus library above retains 11.7 MB and leaves 98 goroutines
  parked per seed. `parked` binds at about 40 seeds (470 MB), and a 512
  MiB heap share (16 GB, 8 workers) at about 44. A test like it
  therefore replaces each worker about every 40 seeds, at a cost of
  about 9 ms each time.
- Tutorial chapter 5 retains 160 KB per seed and leaves about 24
  goroutines parked. `parked` binds at about 170 seeds, near 30 MB.

The worker reports these numbers **after each run's answer**, and the
parent checks them then.

**The default number of workers** is GOMAXPROCS, but no more than a
quarter of physical memory holds at 512 MiB each, rounded to the
nearest, and at least 1 ([default-workers]):

| Memory | 2 cores | 4 cores | 8 cores | 16 cores |
|---|---|---|---|---|
| 4 GB | 2 | 2 | 2 | 2 |
| 8 GB | 2 | 4 | 4 | 4 |
| 16 GB | 2 | 4 | 8 | 8 |
| 64 GB | 2 | 4 | 8 | 16 |

The heap share above is then at least about 512 MiB when memory set the
count. When it did, the sweep's summary line says so. `-dst.parallel`
overrides the count; where physical memory can't be read, it is GOMAXPROCS.

**A run is bounded while it runs too** ([heap-limit]). Every 256 steps
(and at steps 1, 2, 4, ... before that, and once at the end) the run
reads the memory the Go runtime has in use. If it grew past the worker's
heap budget since the run began, the run collects garbage and reads
again; if it is still past, the seed fails with a `LimitError`:

```
heap: the run's memory in use grew by 612 MiB, to 700 MiB, past the 512 MiB a worker's heap budget allows (-dst.budget heap:); ...
```

The check is a read of three runtime counters, so its cost is far below
a step's. A step that allocates the whole excess between two samples is
caught at the next one, so a runaway allocation in a single step (one
`make` of many GiB) can still take the worker down; that is reported as
the usual crash. In `-dst.inprocess` the limit is the budget of every
seed at once, since the memory is shared.

What the machine does with memory is not the seed's doing, so a heap
failure is not rerun to check determinism, has no bundle, and may not
fail again on replay (`-dst.seed` runs with no limit); it is not part
of the run's fingerprint. To see what a seed holds, replay it and take a
heap profile, or raise `heap` and run it. `heap:0` turns the limit off.

So:

- **A single run is bounded** by its worker's heap budget, past the
  memory it started with, up to the sampling interval.
- **A worker is bounded by its budget plus one run's limit**: it was
  under its heap share when its last run started, and that run can grow
  by at most the limit.
- **The total** is about N × (heap share + a run's growth), plus the
  parent's Reports: at most about half of memory by default. A retired
  worker exits as its replacement starts, so both exist for a moment.

**Hung workers.** A sweep stops starting seeds a margin (a tenth of the
time, between 1 and 30 seconds) before the test's deadline, and ends its
workers half that margin later, each by its own testing package's
`-test.timeout`. A seed that never answers fails as `seed N hung, or needs
more time than it had: its worker gave no answer before the test's
timeout`, with how long it had run and the worker's goroutines
([hung-seed-says-so]): a healthy seed far slower than the others looks the
same. A seed still running then that had run
for less than the margin, or than four times the slowest seed that
finished, only ran out of time: it is counted as not run and named in the
"cut short" failure ([sweep-honours-deadline]). With no deadline, there is
no limit, as for any test. A goroutine blocked
outside the World for 10 seconds is caught sooner, by the
[watchdog](/internals/scheduler#what-the-scheduler-catches).

**Races.** Under `-race`, a data race the detector reports in a worker
fails the seed that ran then, and no other, with a `RaceError`
([worker-races-reported]). With [race detection](/guides/race) on, the
worker judges the reports itself instead: each worker logs its reports
to a file of its own, reads what each seed added, and retires after a
seed with a race it kept ([How race detection
works](/internals/race#two-passes-the-workers-and-why-the-run-is-unchanged)).

**The test's own `t`, failed by simulated code.** A worker runs the test
function again, so a `t` the setup captured is the worker's own
`*testing.T`, and the worker never reports its failures: a
`t.Errorf` from simulated code would pass silently. So the runner reads
the test's `t` before and after each run. A run during which it went from
passing to failed fails as a `MisuseError` that points at
[`h.T`](/guides/assertions), and the worker, whose `t` stays failed,
reports itself poisoned and is replaced, whatever its budget
([outer-tb-flip]). In this process (`-dst.inprocess`) the same check
blames the run, but only the first: the test's `t` stays failed, and
testing fails the test anyway. A worker mirrors the test's failures
made before its sweep (see above), so a test that had already failed
gets no such report.

## Determinism across workers

A seed's Result is the same in any worker, and in the parent with
`-dst.inprocess` ([exec-same]), because both go through the same
encoding. The [determinism check](/internals/determinism)'s second run
is always in another worker, so an input that differs per process, such
as a key generated when the test starts, shows up as nondeterminism.

A Result's `Err` keeps the kit's error types. `errors.As` works, and
`Result.Kind` names the kind of failure (`"always"`, `"final"`,
`"stuck"`, `"deadlock"`, `"panic"`, `"ended"` and others). An error of
your own crosses the process boundary as its text, so `errors.Is`
against your sentinel error doesn't match it. A note (`h.Note`) crosses
as `gob`, so it must be a basic value, or of a type registered with
`gob.Register` (time values are). A value that can't cross fails its
run with a message that says so ([notes-cross-processes]).

`-dst.inprocess` runs every seed in the test's own process, which is
useful with a debugger. Every sweep also runs that way where workers
can't run (on Windows). There is then no isolation, no recycling and no
rerun in another process, so don't rely on it for correctness.

## What it costs

The table below measures tutorial chapter 5's `TestStore` (a replicated
KV store, with every fault) on a Linux machine with 4 cores and 16 GB,
otherwise idle, with Go 1.27 and 4 workers. Each number is the mean of
two rounds. Memory is the peak of the summed resident memory of every
process of the test (the parent and its workers), sampled every 0.2s:

| Seeds | | Wall | CPU | Peak memory |
|---|---|---|---|---|
| 100 | workers | 4.7s | 18.0s | 138 MB |
| 100 | one process | 4.9s | 18.1s | 77 MB |
| 2,000 | workers | 84.1s | 321s | 403 MB |
| 2,000 | one process | 87.3s | 332s | 1.3 GB |

Workers cost nothing in time, and on long sweeps they are slightly
faster, because their heaps stay small. On short sweeps they cost more
memory, because each worker is a process with its own baseline. A single
process grows with every seed's halted goroutines, minus what the
release frees, and gives nothing back. To repeat the measurement (on
Linux):

```sh
tools/measure-workers.sh 2000 workers
tools/measure-workers.sh 2000 inprocess
```

## What the kit doesn't do, and why

- **Kill goroutines.** Go can't. Halting at the next World operation is
  as close as it gets, and the process is the unit that can be freed.
- **Unwind killed goroutines.** Their defers would run code a real crash
  never runs, and leak state into later seeds (the pools above).
- **Free what only a parked frame holds.** A halted goroutine's stack is
  live to the garbage collector, and so is everything its local
  variables point at. Only unwinding the goroutine would drop them, and
  unwinding is ruled out (above). The kit empties what it owns in place,
  and `device.Releaser` and `h.OnRelease` let you empty what you own. A
  buffer that only a parked frame holds, such as a `bufio.Reader` in a
  connection's read loop, stays until the worker is replaced.
- **Fork the process per seed.** Go can't fork safely while threads are
  running, and a fresh process per seed would cost a process start and a
  rerun of the test function each time. Workers spread both costs over
  up to 1,000 seeds.
- **Ship closures to workers.** Options and setups hold functions, which
  can't cross a process boundary. Running the test function again
  rebuilds them exactly as the test wrote them.
