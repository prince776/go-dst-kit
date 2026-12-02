# Tools

Four command-line tools come with the library. `dst`, which reads a
failing seed's bundle, and `dstbench` are in the core module;
`dstmigrate` and `dstlint` live in the `dstlint` module (it depends on
`golang.org/x/tools`, which the core module doesn't).

## dst

Reads the bundle a failing seed writes: its events, stacks and fault
timeline. [When a seed fails](/guides/debugging#_2-ask-the-bundle) says
what each command is for; this is their syntax.

```text
$ go install github.com/prince776/go-dst-kit/cmd/dst@latest
$ dst
usage:
  dst explain BUNDLE [-json] [-window D] [-last N]
  dst trace BUNDLE [-host H] [-goroutine G] [-kind K] [-from D] [-to D] [-around N] [-json]
  dst diff A B
  dst replay BUNDLE [-dir DIR] [-n]
  dst debug BUNDLE -at STEP
  dst open BUNDLE
```

| Flag | Of | Does |
|---|---|---|
| `-json` | explain, trace | machine-readable output: explain's as one object, trace's as JSON lines like `events.jsonl` |
| `-window D` | explain | how long before the failure a fault counts as active around it (default 1s) |
| `-last N` | explain | events shown per goroutine involved (default 5) |
| `-host H` | trace | only this host's (or process's) events |
| `-goroutine G` | trace | only goroutines whose name contains G |
| `-kind K` | trace | only these kinds, comma-separated: `sched`, `fault`, `disk`, `net`, `point`, `check`, `user` |
| `-from D`, `-to D` | trace | only this window of simulated time |
| `-around N` | trace | only the N events before and after the failure |
| `-dir DIR` | replay | run `go test` from here, in the module that has the test (default `.`) |
| `-n` | replay | print the command instead of running it |
| `-at STEP` | debug | the step the printed `dlv` command stops at |

The bundle's format and the command's output are experimental in v1:
that a bundle is written, and its replay command, are stable.

## dstmigrate

Rewrites a package onto a World, in place.

```sh
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate -world 'Server=$.w' ./pkg
```

`-world` names the World expression for each receiver type (`$` is the receiver);
elsewhere it writes `__w`, which won't compile until a person passes a
World in. A project's own wrappers around the clock (or anything else
that needs a World) are rewritten with `-map`: each call becomes a call
of a function taking the World first, then the receiver for a method:

```
-map 'example.com/clock.Now=example.com/app/dstclock.Now,(example.com/clock.Mono).Elapsed=example.com/app/dstclock.Elapsed'
```

turns `clock.Now()` into `dstclock.Now(w)` and `m.Elapsed()` into
`dstclock.Elapsed(w, m)`, importing `dstclock`.

The other flags:

- `-tests` rewrites the packages' `_test.go` files too, in the same
  pass. Tests usually run on the real World: `-test-world` gives their
  World expression (`'realworld.New(realworld.Options{})'`, or a
  helper of yours named by import path,
  `'example.com/app/internal/dstworld.Real()'`, which is then imported
  in each test file that uses it).
- `-real-fs 'peersjson.go,*_test.go'` leaves the os file I/O of the
  files it names (base-name patterns) as it is: tests' temporary
  directories, operator tools.
- `-world-param 'randomTimeout,Store.snapshotName'` gives the functions
  it names (`Func` or `Type.Method`) the World as a new first parameter,
  `w`, and passes the World at hand at every call: the caller's, its
  receiver's (`-world`), or the tests' (`-test-world`). Use it for
  helpers with no owner to hold a World. Check the calls in a method
  that sets up its receiver (an `init(opts)`): there the receiver's
  World may not be set yet, and the World to pass is the options'
  (pebble's `failoverManager.init` calling `newStopper`). Names are
  matched in every migrated package, so give a common one (`Open`,
  `New`) by hand.
- `-world-field 'Config.World'` threads a library's options: each
  function given a `*Config` (or `Config`) that needs a World starts
  with

  <<< @/snippets/tools/tools.go#or

  and uses `w`. The field is added to the type if it hasn't one.
- With `-world 'T=$.w'`, a function without a receiver given a `T`
  (`newStream(session *Session)`) takes that parameter's World
  (`session.w`).
- A select of one send or receive and a `default` needs no World: it
  becomes `ch.TrySend(v)` or `ch.TryRecv()` (`if v, ok, got :=
  ch.TryRecv(); got { ... } else { ... }`), unless a `break` in it would
  change meaning. (A `dst.Select` draws from the seed's randomness and
  TrySend doesn't, so this, like any change to the tool's output,
  shifts what a seed does.)

Regenerating with a newer dstmigrate may renumber seeds: what a seed
does depends on the exact code it runs. Recorded seeds replay with the
tool (and library) version they were found with; after regenerating,
find them again with a sweep.
- With `-world 'T=$.w'`, a literal of `T` that leaves `w` unset gets
  the World at hand (`&T{w: w, ...}`), through one embedded struct
  too; a type with a method taking a World (an `init(w)`) sets its own,
  and is left alone.
- `-gosched 'shard.evict,drain'` names the functions (`Type.Method` or
  `Func`) whose `runtime.Gosched` is a turn for others in a loop that
  makes its own progress: they keep `w.Gosched()`. Every other Gosched
  becomes `w.Yield()`, the safe choice for a spin that waits for another
  goroutine (see [Substitutions](/reference/substitutions)). A name that matches no function is
  reported.
- `-n` prints the rewritten files instead of writing them.


## dstlint

An analyzer for packages marked `//dst:simulated`. It reports anything
that escapes the World: standard-library calls with a World substitute,
raw `go` statements, package-level primitives, pools whose `New` makes
World-bound values, and every use of `dst.Current`.

```sh
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint ./...
```

Excuse a line with `//dst:ok` followed by the reason. It doesn't check map
iteration order yet; the runner's determinism check catches that at run
time.

## dstbench

Measures how often sweeps find known bugs. List re-insertable bugs
(behind `dstbugs` switches) in `dstbench.json`, each with the sweeps that
should catch it and, optionally, a coverage marker for its precondition:

```json
{"package": ".", "tags": "dstbugs", "env": "DSTBUG",
 "baseline": ["TestDSTCrashes"],
 "bugs": [{"name": "close-without-fsync", "tests": ["TestDSTCrashes"], "reached": "clean close and reopen"}]}
```

```sh
go run github.com/prince776/go-dst-kit/cmd/dstbench -seeds 300
```

It reports, per bug and sweep: the failure rate per seed with a 95%
interval, seeds and CPU time to the first failure, and how often the
precondition was reached. It also runs the baseline sweeps with no bug,
which must pass. Mark bugs `"held_out": true` to skip them unless
`-held-out` is given.
