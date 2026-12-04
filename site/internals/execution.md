# Runs and worker processes

Where a sweep's seeds run, and why in processes of their own.

## Runs, sweeps, workers

A **run** is one seed (or one [path](/internals/determinism)) of a test,
start to finish, in a simulated World. A **sweep** is a test's many runs:
`dsttest.Run`, `Sweep`, `Explore` or `Plants`.

The test's own process, the **parent**, runs none of them
([no-seed-in-coordinator]; a single `-dst.seed` replay runs in it). It
starts **worker processes**, copies of the test binary, and hands each a
seed at a time over a pipe; each worker runs it and sends back the Result. The
parent alone decides what runs next (exploration's forks, determinism
reruns, a bundle's rerun) and builds the Report.

```text
 go test ─► parent: the test function ─► Sweep ─┬─► worker 1: seed 1, seed 4, ...
            decides what runs,                  ├─► worker 2: seed 2, seed 5, ...
            builds the Report                   └─► worker 3: seed 3, seed 6, ...
                       ▲                                    │
                       └──────── one Result per seed ───────┘
```

`-dst.parallel=N` (`Options.Parallel`, default GOMAXPROCS) is the number
of workers. A run executes one goroutine at a time, so each worker gets
GOMAXPROCS 1, however many there are, unless you set GOMAXPROCS or
`-test.cpu` ([worker-gomaxprocs]). More Ps only add thread wake-ups to
each handoff: one worker of tutorial chapter 5 ran 14-20% slower with 2
or 8 Ps than with 1.

## Why processes

- **A death is one failed seed.** `os.Exit` (even `os.Exit(0)`),
  `log.Fatal`, a stack overflow, out of memory, concurrent map writes, a
  signal: each ends its worker, and that seed fails with what the worker
  printed (`EndedError`). The other seeds run on in a new worker
  ([process-end-is-one-seed]). In one process, the first of these ends
  the whole test, and the seed that caused it is lost.
- **Memory is returned.** A worker is replaced on a budget, and
  everything its runs left behind goes with it (below).
- **Parallelism without sharing.** Seeds running at once are in
  separate processes, sharing no package variable, `sync.Pool` or cache.
  (Seeds one after another in a worker do share them, which is why
  `dst.Pool` never pools across seeds.)

## Why one process fills up: kill semantics

When a simulated process is killed or loses power, its goroutines are
**halted** at their next World operation and never run again: no statement,
no deferred function. A real `kill -9` runs none either. Go has no way to
end another goroutine, so a halted goroutine stays parked, with its stack
and everything it references, until its process exits.

Unwinding instead (running the defers, as `runtime.Goexit` would) is
wrong, not just unfaithful. A killed goroutine's `defer pool.Put(buf)`
would put a half-written buffer back into a process-wide pool, and a
later seed in the same process would pick it up: panics and
nondeterminism in seeds that did nothing wrong.

So a process that runs many seeds accumulates their halted goroutines.
What they reference can still be emptied. Once a run's result is
complete, the runner releases the run in place
([released-runs-hollow]):

- the scheduler's tasks, timers, logs and machines;
- every device with a `Release` (`device.Releaser`): simdisk's files,
  simnet's unread and in-flight data, and your own devices' contents;
- the test's checks and hooks, and what they close over (a history);
- whatever your `h.OnRelease` functions empty (your fakes).

A halted goroutine then keeps a shell, its stack, and what its own frames
hold. The release removes what the kit owns. That dominates in a small or
disk-heavy program, and is a few percent in one with large buffers per
connection. Retained heap per finished seed, in one process, from 40 to
160 seeds:

| Test | Before | After |
|---|---|---|
| Tutorial chapter 5 (replicated store) | 680 KB | 160 KB |
| Tutorial chapter 7 | 700 KB | 165 KB |
| Quickstart (disk) | 322 KB | 195 KB |
| A disk-heavy key-value store | 28.6 MB | 1.8 MB |
| A network-heavy consensus library | 11.7 MB | 11.5 MB; 8.4 MB with an `OnRelease` hook |

The release pays off where the kit holds the bulk, and does little where
the program's parked goroutines pin their own buffers. In the key-value
store, 93% was the simulated disk's contents; what remains is the
store's own log buffers, held by parked goroutines, and its test's
model. In the tutorial it is mostly the test's own data and the `bufio`
buffers on its connections. In the consensus library it is the
library's own: a 256 KB `bufio.Reader` per accepted connection, in the
frame of a goroutine parked at the seed's end, and a 256 KB
`bufio.Writer` per pooled connection; the kit's share was about 2%.
Nothing can reach a buffer only a parked frame holds. The pool can be
reached: a 10-line hook that empties the transport's pool took 3.3 MB a
seed off:

<<< @/snippets/fakes/release.go#pool

Beyond that, the bound on memory is the worker's budget, not the
release. A worker is how that memory is given back.

## How a worker finds its sweep

A worker is the test binary run again with `-test.run` naming the test
(subtests included). It runs the test function from the start, and when
it reaches the call it serves (counted by the test's name and the order
of its calls), it serves seeds there and exits; code after the call never
runs in a worker.

- **Code before the call runs once per worker.** Keep expensive setup in
  the setup function, or behind a `sync.Once`.
- **Earlier calls return the parent's reports.** Each `Run`, `Sweep`,
  `Explore` or `Plants` call before the one served runs nothing in the
  worker and returns the report it returned in the parent, read from a
  file the parent writes ([worker-replays-earlier]). A test can assert
  between sweeps. Reports past 64 MiB in all aren't handed over: those
  calls return an empty report.
- **The path must not depend on the process.** A run made or skipped
  because of the time, randomness, the environment or a map's order
  differs in the worker. The worker refuses rather than serve the wrong
  call ([worker-same-path], [worker-same-call]); `dstlint` reports a run
  in a range over a map (`[run-order]`).

What you see when it goes wrong, in the sweep's failure. A run made
only in the worker (`if os.Getenv("DSTTEST_WORKER") != ""`, before a
subtest's sweep):

```text
dsttest: this worker ran TestExtra again to serve its run 1 of TestExtra/sub, but the
test took another path than in the test's process: it made run 1 of TestExtra
(store_test.go:18), which the test's process hadn't made before that run. The runs a
test makes before a sweep must not depend on what differs between processes (the time,
randomness, the environment, a map's order) ([worker-same-path]).
```

A test that stops in the worker before the call it serves
([worker-explains-early-end]):

```text
dsttest: this worker ran TestStops again to serve its run 2 of TestStops (runs counted
from 1), but the test failed before reaching it. Its last run before that, run 1 of
TestStops (store_test.go:24), returned the report the test's own did. Make the runs, and
what decides them, independent of what differs between processes (the time, randomness,
the environment, a map's order) ([worker-explains-early-end]).
```

## Budgets and recycling

A worker is replaced when it has spent any part of its budget
(`-dst.budget`, default `runs:1000,parked:4000` and a heap share)
([worker-recycle]):

| Part | Measures |
|---|---|
| `runs` | runs it has made: seeds, and reruns (determinism, bundles) |
| `parked` | goroutines its runs left halted for good |
| `heap` | memory the Go runtime holds from the OS (heap and goroutine stacks), less what it returned |

The default heap share is a quarter of the machine's physical memory
divided among the workers, at least 128 MiB and at most 1 GiB
([worker-heap-default]): 1 GiB each for 4 workers on 16 GB, 512 MiB
each for 8. Where physical memory can't be read (not macOS or Linux),
it is 1 GiB. A container's memory limit isn't read: set `heap` yourself
there. `parked` stays 4,000 at any size: what a parked goroutine costs
in memory (its stack, what it holds) is already in `heap`; the count
bounds what grows with goroutines whatever the memory, the garbage
collector's stack scans and the stall watcher's goroutine profiles.

As a rule of thumb, a worker runs about heap budget ÷ (retained per
seed) seeds, or 4,000 ÷ (goroutines left parked per seed), whichever is
fewer. The consensus library above retains 11.7 MB and leaves 98
goroutines parked per seed: `parked` binds at about 40 seeds (470 MB),
and a 512 MiB heap share (16 GB, 8 workers) at about 44. So a test like
it replaces each worker about every 40 seeds, at about 9 ms each. Tutorial chapter 5 retains
160 KB per seed and leaves about 24 parked: `parked` binds at about 170
seeds, near 30 MB.

The worker reports these **after each run's answer**, and the parent
checks them then; nothing is measured during a run. So:

- **A single run is not bounded.** One run can grow past the heap
  budget; the worker is retired after it answers.
- **A worker is bounded by the budget plus its last run:** under its
  heap share when its last run started, plus that run's peak.
- **The total** is about N × (heap share + the largest run's peak), plus
  the parent's Reports: about a quarter of memory, plus peaks, by
  default. A retired worker exits as its replacement starts, so
  for a moment both exist.

**Hung workers.** A worker's `-test.timeout` is the test's remaining
time less a margin (a tenth, between 1 and 30 seconds). A run that
never answers is ended by its own worker's testing package, and fails as
`seed N hung: its worker gave no answer before the test's timeout`,
with the worker's goroutines ([hung-seed-says-so]). With no
`-test.timeout`, there is no limit, as for any test. (A goroutine
blocked outside the World for 10 seconds is the
[watchdog's](/internals/scheduler#what-the-scheduler-catches), sooner.)

**Races.** Under `-race`, a data race the detector reports in a worker
fails the seed that ran then, and no other, with a `RaceError`
([worker-races-reported]).

## Determinism across workers

A seed's Result is the same in any worker, and in the parent with
`-dst.inprocess` ([exec-same]): both go through the same encoding. The
[determinism check](/internals/determinism)'s second run is always in
another worker, so an input that differs per process (a key generated at
test start) shows as nondeterminism. A Result's `Err` keeps the kit's
error types (`errors.As` works, and `Result.Kind` names the kind:
`"always"`, `"final"`, `"stuck"`, `"deadlock"`, `"panic"`, `"ended"` and
the rest); an error of your own crosses as its text, so `errors.Is`
against your sentinel doesn't match it. A note (`h.Note`) crosses as
`gob`: a basic value, or one of a type `gob.Register` registered (time
values are); a value that can't cross fails its run, saying so
([notes-cross-processes]).

`-dst.inprocess` runs every seed in the test's own process, for a
debugger; so does every sweep where workers can't run (Windows). No
isolation, no recycling, no rerun in another process: not for
correctness.

## What it costs

Tutorial chapter 5's `TestStore` (a replicated store, every fault), on
a GitHub-hosted Linux runner (4 cores, 16 GB, otherwise idle), Go 1.27,
4 workers; the mean of two rounds. Before is the kit before the release
and the hot-path work; after is this version, on the same runner. Memory
is the peak of the summed resident memory of every process of the test
(the parent and its workers), sampled every 0.2s:

| Seeds | | Wall | CPU | Peak memory | Before: wall, CPU, memory |
|---|---|---|---|---|---|
| 100 | workers | 4.7s | 18.0s | 138 MB | 5.4s, 20.3s, 237 MB |
| 100 | one process | 4.9s | 18.1s | 77 MB | 5.6s, 20.5s, 177 MB |
| 2,000 | workers | 84.1s | 321s | 403 MB | 92.2s, 352s, 953 MB |
| 2,000 | one process | 87.3s | 332s | 1.3 GB | 97.5s, 368s, 3.5 GB |

Workers cost nothing in time; on long sweeps they are slightly faster,
since their heaps stay small. On short sweeps they cost more memory:
each worker is a process with its own baseline. One process grows with
every seed's halted goroutines, less what the release frees, and gives
nothing back. The release cut a long sweep's summed memory by more than
half, and with fewer allocations on the hot path the sweep runs about 9%
faster. To rerun (Linux):

```sh
tools/measure-workers.sh 2000 workers
tools/measure-workers.sh 2000 inprocess
```

## What the kit doesn't do, and why

- **Kill goroutines.** Go can't. Halting at the next World operation is
  as close as it gets; the process is the unit that can be freed.
- **Unwind killed goroutines.** Their defers would run code a real crash
  never runs, and leak state into later seeds (the pools above).
- **Free what only a parked frame holds.** A halted goroutine's stack
  is live to the garbage collector, and so is everything its locals
  point at. Only unwinding the goroutine would drop them, and unwinding
  is out (above). The kit empties what it owns in place, and
  `device.Releaser` and `h.OnRelease` let you empty yours; a buffer that
  only a parked frame holds (a `bufio.Reader` in a connection's read
  loop) stays until the worker is replaced.
- **Fork the process per seed.** Go can't fork safely with threads
  running, and a fresh process per seed costs a start and a rerun of the
  test function each time. Workers amortize both over up to 1,000 seeds.
- **Ship closures to workers.** Options and setups hold functions, which
  can't cross a process; re-running the test function rebuilds them as
  the test wrote them.
