# Tools

`dst` and `dstbench` are in the core module. `dstmigrate` and `dstlint`
are in the `dstlint` module, which keeps `golang.org/x/tools` out of the
core.

## dst

`dst` reads a failing seed's bundle: its events, goroutine stacks and
fault timeline. [When a
seed fails](/guides/debugging#_2-ask-the-bundle) says what each command
is for.

```text
$ go install github.com/prince776/go-dst-kit/cmd/dst@latest
$ dst
usage:
  dst explain BUNDLE [MOMENT] [-json] [-window D] [-last N] [-dir DIR]
  dst trace BUNDLE [-host H] [-goroutine G] [-kind K] [-from D|MOMENT] [-to D|MOMENT] [-at MOMENT] [-around N] [-json]
  dst diff A B [-around N]
  dst replay BUNDLE [-dir DIR] [-n]
  dst debug BUNDLE [MOMENT] [-print] [-script] [-vscode] [-dir DIR]
  dst timeline BUNDLE [-serve] [-dir DIR]
  dst why BUNDLE [-k N] [-grid N] [-window N] [-budget N] [-when-only] [-needs N] [-trials N] [-same sig] [-json] [-dir DIR]
  dst help [COMMAND]
```

`dst help COMMAND` (or `dst COMMAND -h`) lists a command's flags. `dst`
exits 0 when it did what was asked, 1 when the command failed (for
`diff`: the bundles differ), and 2 for a usage error (an unknown command
or flag, the wrong arguments) or a `diff` that couldn't read a bundle.

| Flag | Of | Does |
|---|---|---|
| `-json` | explain, trace, why | machine-readable output: explain's and why's as one object, trace's as JSON lines like `events.jsonl`. A goroutine woken through the network or a disk has `waker.cause` (`kind`, `step`, `by`, `what`, `bytes`, `sure`, `why`, `text`; see [wakers across hosts](/guides/time-travel#who-woke-it-wakers-across-hosts)), and `no_links` is true for a bundle written before them |
| `-window D` | explain | how long before the failure a fault counts as active around it (default 1s) |
| `-last N` | explain | events shown per goroutine involved (default 5) |
| `-host H` | trace | only this host's (or process's) events |
| `-goroutine G` | trace | only goroutines whose name contains G |
| `-kind K` | trace | only these kinds, comma-separated: `sched`, `fault`, `disk`, `net`, `point`, `mark`, `watch`, `check`, `user` (also written `log`) |
| `-from D`, `-to D` | trace | only this window of simulated time, or from and until a [moment](/guides/time-travel#moments) |
| `-at M` | trace | all the events of the moment's step, with `-around N` more before and after (default 10); the filters pick the events first; not with `-from` or `-to` |
| `-around N` | trace, diff | trace: only the N events before and after the failure (or the `-at` moment's step; 0 is the step alone); diff: the events shown before and after the first divergence, and the steps shown before the first differing step (default 3) |
| `MOMENT` | explain, debug | a [moment](/guides/time-travel#moments): the cluster there (explain), or where the session stops (debug). Default: the failure |
| `-dir DIR` | replay, explain, debug, timeline -serve, why | run `go test` (or, for a moment, build the test binary) from here, in the module that has the test (default `.`) |
| `-serve` | timeline | serve the page on 127.0.0.1 (a free port, printed) with a step slider and `dst explain` at each step, until interrupted |
| `-n` | replay | print the command instead of running it |
| `-at STEP` | debug | the moment, as the second argument gives it (the same as the argument) |
| `-print` | debug | print the `dlv test` command that stops there, and start nothing |
| `-script` | debug | print the path of the Delve init file that has the kit's commands, and start nothing |
| `-vscode` | debug | print a VS Code `launch.json` configuration that stops at the moment |
| `-k N` | why | futures forked at each step (default 16) |
| `-grid N` | why | evenly spaced steps measured first (default 16), plus step 0 and the step before the failure |
| `-window N` | why | halve the rise's biggest jump down to this many steps (default 32) |
| `-budget N` | why | halvings at most (default 12) |
| `-when-only` | why | only when the failure became certain: not what it needs, nor what single change avoids it |
| `-needs N` | why | runs "what it needs" may make (default 100) |
| `-trials N` | why | single changes (swaps and fault drops) to try at most (default 64; 0: none) |
| `-same sig` | why | "the same way" compares Signatures, even of a check's failures |

`dst why` ([why did it fail?](/guides/time-travel#why-did-it-fail)) runs
the test binary `explain` keeps, once, with `-dst.why`: the forks of the
seed's run go through the test's worker processes. Its progress goes to
stderr, and the output says how many runs it made and how long they took.

A moment makes `explain` and `debug` run the seed again, on a test
binary they build once and keep in the bundle's `.dst-at` directory
([time-travel debugging](/guides/time-travel)). `debug` needs
[Delve](https://github.com/go-delve/delve) 1.27.2 or newer: `DST_DLV`
names the one to use. The bundle names the environment variables the test
read (never their values), and both commands stop when one that was set is
unset now, or the reverse: set it as it was, as the seed's `replay:` line
shows (`KV_PLANT="${KV_PLANT?}" go test ...`).

`dst diff` compares the runs' steps first. A bundle (from
`dst-bundle/2.1` on) holds every step, with the goroutine, the code it ran
between handoffs, the lock or channel it handed off at, the goroutines
it woke, and the hashes the fingerprint and the random streams are made
of. Two bundles whose fingerprints differ always differ at a step, and
`diff` names it, though every logged event may agree
([diff-shows-the-step]). An older bundle has no step log, and `diff`
says so.

The bundle's format and the command's output are experimental. That a
failing seed writes a bundle, and the bundle's replay command, are
stable.

## dstmigrate

Rewrites a package onto a World, in place. Build it with a Go at least
as new as the module it runs on (`GOTOOLCHAIN=auto go install`, or the
project's own toolchain): a tool older than the module fails the run
("go.mod requires go >= ...") and says so, and a run that loads nothing
(a pattern outside the module) exits non-zero rather than changing
nothing.

```sh
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest -world 'Server=$.w' ./pkg
```

Having written, it type-checks what it wrote: every package of the
module, tests included, for this platform and for those built by the files
that build constraints left out of the run. Each of those files is named as
not migrated: check it by hand. An error in a package that compiled for
that platform before the run is listed with its position, and the files
stay rewritten (`__w` leaves them unfinished anyway, and version control
has the originals):

| Exit status | The result |
|---|---|
| 0 | compiles |
| 3 | compiles except for the listed `__w` places |
| 1 | does not compile elsewhere (or the run failed) |

The module must require go-dst-kit first (`go get
github.com/prince776/go-dst-kit`), or the check can't get past the import.
With `-n` the same check runs and nothing is written. A cgo package
that cgo can't run on (a package it imports doesn't compile, or there is no
C compiler for that platform) is named as not checked; the exit status
doesn't count it.

`-world` gives each receiver type's World expression (`$` is the
receiver). Elsewhere it writes `__w`, which won't compile until you pass
a World in: the summary lists each `__w` by line and column, and counts
them. It marks each package it rewrites `//dst:simulated`, and says so.
A second run on the result changes nothing. `-map` rewrites calls to
your own wrappers (of the clock or anything else needing a World) into
calls of a function taking the World, then a method's receiver:

```
-map 'example.com/clock.Now=example.com/app/dstclock.Now,(example.com/clock.Mono).Elapsed=example.com/app/dstclock.Elapsed'
```

turns `clock.Now()` into `dstclock.Now(w)` and `m.Elapsed()` into
`dstclock.Elapsed(w, m)`, importing `dstclock`.

Other flags and rewrites:

- `-tests` also rewrites `_test.go` files. `-test-world` gives their
  World expression, written out at every use, usually the real one:
  `'realworld.Default()'` (one World, made once), or a helper by import
  path, `'example.com/app/internal/dstworld.Real()'`, imported where
  used. dstlint leaves test files that build the real World without
  importing `dsttest` unchecked: they are the package's ordinary tests.
- `-real-fs 'peersjson.go,*_test.go'` leaves os file I/O alone in the
  matching files (base-name patterns): tests' temporary directories and
  fixtures, operator tools. Tests that use files only to set up and
  clean up want `-real-fs '*_test.go'`, or every `os.RemoveAll` becomes
  a call on the test World's FS.
- `-world-param 'randomTimeout,Store.snapshotName'` gives the named
  functions (`Func` or `Type.Method`) a new first parameter `w`, passing
  the World at hand at each call: the caller's, its receiver's
  (`-world`) or the tests' (`-test-world`). Use it for helpers with no
  owner to hold a World. A function that declares `w` already is reported
  and left as it is, its calls too. In a method that sets up its receiver (an
  `init(opts)`) the receiver's World may be unset: pass the options'
  (an `m.init(opts)` that calls `newStopper()`). Names match in
  every migrated package, so do common ones (`Open`, `New`) by hand.
- `-world-field 'Config.World'` threads a library's options: each
  function given a `*Config` (or `Config`) that needs a World starts
  with

  <<< @/snippets/tools/tools.go#or

  and uses `w`, adding the field if the type lacks it. A config passed
  by pointer is read only where the function shows it isn't nil, so
  migration never adds a nil dereference: after an `if conf == nil`
  that returns, panics or sets a default (`Open(path, nil)` keeps
  working), or just before the first statement that reads through
  `conf` anyway. Where nothing before the World's first use shows that,
  the read is guarded (`w := dst.Or(nil); if conf != nil { w =
  dst.Or(conf.World) }`) and reported: check that a nil config should
  mean the World the code runs on.
- With `-world 'T=$.w'`, a receiverless function given a `T`
  (`newStream(session *Session)`) uses that parameter's World
  (`session.w`), and a literal of `T` that leaves `w` unset gets the
  World at hand (`&T{w: w, ...}`), through one embedded struct too. A
  type with a method taking a World (an `init(w)`) sets its own and is
  left alone.
- `-world-ctx` takes the World from the context instead of a new
  parameter: each function with a `context.Context` parameter and no
  World in reach starts with `w := dst.FromContext(ctx)` and uses `w`.
  Signatures do not change, so nothing cascades to callers in other
  packages: the flag for code that threads a context everywhere (most
  command-line tools). See
  [Migrating](/guides/migrating#code-that-passes-a-context-context-everywhere).
  A function that declares `w` for something else is reported and left.
- A select of one send or receive and a `default` becomes
  `ch.TrySend(v)` or `ch.TryRecv()` (`if v, ok, got := ch.TryRecv(); got
  { ... } else { ... }`), needing no World, unless a `break` in it would
  change meaning. `dst.Select` draws from the seed and TrySend doesn't,
  so this shifts what a seed does.
- `-gosched 'shard.evict,drain'` names the functions (`Type.Method` or
  `Func`) whose `runtime.Gosched` yields in a loop that makes its own
  progress: they keep `w.Gosched()`. Every other Gosched becomes
  `w.Yield()`, safe for spins ([Substitutions](/reference/substitutions)).
  A name matching no function is reported.
- Channels another package hands out stay raw: a variable set from one
  (`done := ctx.Done()`), and one handed to a function taking a raw
  channel (`signal.Notify(c, ...)`; use `dst.NotifyContext`), keep their
  type and `make`, and are reported. A select case receiving from one
  receives from `dst.RecvOnly(ch)`, which builds and waits on it in the
  real World; a simulated World can't, as reported. A select sending on
  one is reported and left, and the other channels in that select stay raw
  with it; so does a select sending on a named channel type with methods.
  A statement `<-ctx.Done()` becomes
  `dst.Done(ctx).Recv()`.
- A receive used as a value in any other assignment or expression
  (`x += <-ch`, `1 + <-ch`) becomes `dstRecv(ch)`, a helper written once
  per package to `dst_recv.go` (`dst_recv_x_test.go` for an external
  test package).
- With `-world 'T=$.w'`, a `T` with no field `w` gets one (`w
  *dst.World`). A positional literal of `T` no longer builds once the
  field is added, and is reported, as is a literal with no World at
  hand: set those by hand.
- A dot import of a package it rewrites (`. "time"`) is reported: its
  names are rewritten only when qualified, so import it by name first.
- A local variable or parameter named `dst` would hide package `dst`: it
  is renamed (`dest`), and reported.
- `-n` prints the rewritten files instead of writing them.

Any change to dstmigrate's output, including one from a newer version,
may renumber seeds. A seed replays only with the tool and library
version it was found with. After regenerating, find them again with a
sweep.

## dstlint

Reports escapes in simulated code (a package whose non-test files
import `dst`, or marked `//dst:simulated`; [the rule](/guides/escapes#dstlint)):
standard-library calls with a World substitute, raw `go` statements,
package-level primitives, pools whose `New` makes World-bound values,
the real World made outside `main` (`real-world`: a fallback to
`realworld.Default()` runs a simulation's code on the real OS; use
`dst.Or(w)` or leave the World nil), a fresh root context where the
context the code was given (or a World) is in reach (`root-context`),
a `dst.FromContext` where a World is already in reach
(`from-context`), and every `dst.Current`. `-scope` says which packages
it checked and why.

```sh
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
```

Every report ends with its rule's name in brackets. Two flags choose
rules by those names:

| Flag | Does |
|---|---|
| `-only rule[,rule]` | reports just these rules |
| `-disable rule[,rule]` | reports every rule but these |
| both | `-only` chooses, `-disable` takes away: a rule named by both is off |

An unknown name is an error that lists the rules, and so does
`dstlint -help`. A broken `//dst:ok` (no reason, an unknown rule) is
reported whatever the flags.

Excuse a line with `//dst:ok` and a reason. The `map-order` rule flags
World operations made in map iteration order (`maps.Keys`, `Values` and
`All` too, and a slice filled from a map, unless sorted). A call through
an interface counts when a type of the package implements it with one, or
when the package declares the interface and the call returns nothing or
only an error. The runner's determinism check catches the rest.

## dstbench

Measures how often sweeps find known bugs. `dstbench.json` lists
re-insertable bugs (behind `dstbugs` switches), each with the sweeps
that should catch it and, optionally, a coverage marker for its
precondition:

```json
{"package": ".", "tags": "dstbugs", "env": "DSTBUG",
 "baseline": ["TestDSTCrashes"],
 "bugs": [{"name": "close-without-fsync", "tests": ["TestDSTCrashes"], "reached": "clean close and reopen"}]}
```

```sh
go run github.com/prince776/go-dst-kit/cmd/dstbench -seeds 300
```

Per bug and sweep it reports the failure rate per seed (95% interval),
seeds and CPU time to first failure, and how often the precondition was
reached. Baseline sweeps run bug-free and must pass. `"held_out": true`
bugs run only with `-held-out`.
