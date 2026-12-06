# Migrating your code

To test an existing Go service or library in simulation, its code must
do everything that waits or is nondeterministic through a `*dst.World`.
Your goroutines and channels keep their shape. `dstmigrate` rewrites
your own packages; you handle the libraries that start goroutines or do
I/O on their own, and you write the test harness.

## How hard will it be?

Four levels, by the code's shape:

| Level | Shape | What you write beyond `dstmigrate` |
|---|---|---|
| **L1** | One self-contained package: own goroutines, files, timers; no network, few dependencies | A test harness: one host, a workload |
| **L2** | A library with I/O behind its own interfaces (transport, log store) or in its own files | Fakes or World-backed implementations of those interfaces, several hosts, checks for the protocol's guarantees |
| **L3** | A service calling services you don't run, or host hardware | Fakes behind `dst.Call`, service hosts, named devices; a model of how each external call fails (`examples/systems/payments`, `examples/systems/hsm`) |
| **L4** | Its own I/O layer, transport or runtime tricks: a VFS, UDP gossip, atomics on hot paths | I/O-layer adapters, escape and determinism work, many checks and planted bugs |

The hardest dependency sets the level: a small service using a UDP
library with its own goroutines is L4 for that part.

## Step 1: give the code a World

Pass the World like a logger: into constructors, kept in a field.

<<< @/snippets/migrating/server.go#server

In `main`, the World is real:

<<< @/snippets/migrating/cmd/server/main.go#main

In tests, `dsttest` gives each simulated process its own World.

### If you're a library

A library's constructors usually can't change signature without
breaking its callers. Add a World field to its options instead:

<<< @/snippets/migrating/lib/lib.go#config

- **Callers that don't set the field keep working.** `dst.Or(nil)` is
  the real World outside a simulation.
- **A simulation sets the field.**
- **Read it once, in the constructor,** and keep it: the World must not
  change under a running instance.

If a test forgets to set the field, `dst.Or(nil)` falls back to the
World of the simulated goroutine that called it, so the run stays
simulated. The sweep then warns once per place, since a field left unset
(or wiped by a struct assignment) is usually a mistake:

```text
dsttest: warning: a nil World fell back to the simulated one at lib.go:14 (lib.(*Config).world) in 50 of 50 seeds (50 times): a World field left unset? (dst.Or)
```

::: warning Don't fall back to `realworld.Default()`
`if w == nil { w = realworld.Default() }` is fine in production, but in a
simulation it silently runs the *real* World: real sleeps, real files,
nondeterminism, no report. Fall back with `dst.Or(w)` instead, or leave
the World nil. dstlint reports it as `real-world`: every
`realworld.Default` or `realworld.New` in simulated code outside `main`
of package `main`.
:::

::: tip The last resort: `dst.Current()`
An owner-less helper no World reaches can call `dst.Current()`. A
goroutine a simulated World started gets its process's World; any other
silently gets the real one, even in a simulation. Prefer passing a
World. `dstlint` reports every use.
:::

## Code that passes a context.Context everywhere

Step 1's pattern, a World field on each type and a World parameter on
each constructor, assumes the code has types to hold it. Much Go code is
free functions instead, each handed a `context.Context` first: most
command-line tools look like this. Threading a World parameter through
such code works, but it cascades: a function that gains `w *dst.World`
passes it to every function it calls, which passes it on, across
packages, to functions the test never simulates and sometimes to
signatures another team owns. `dstmigrate -world-param` does the cascade
mechanically, and it is worth measuring the cascade before choosing it:
a dry run's summary counts the `__w` placeholders where no World is at
hand, and each one is a function that must gain a parameter or a field.

```sh
dstmigrate -n ./... 2>&1 | tail -1
```

On one real command-line tool of about forty packages, that count was
about 250 sites; finishing the thread by hand meant 54 types gaining a
World field and 139 functions gaining a parameter, and about 200 call
sites in packages the test never simulates broke in the process. The
alternative the context already provides is one inserted line per
function, and no signature changes: the World rides the context the
code already threads, and each function takes it out where it is used.

<<< @/snippets/migrating/cli/cli.go#upload
`dstmigrate -world-ctx` makes exactly this change: in a function with a
`context.Context` parameter and no World in reach, it inserts the line
once at the top and rewrites the function's World operations to use it,
leaving every signature as it was. The entry point puts the World in the
context once, where it starts:

<<< @/snippets/migrating/cli/cli.go#main
`dst.FromContext` of a context carrying no World falls back to the World
the code runs on (the default real one in production), so unmigrated
callers keep working while the migration moves down the call graph. A
context the kit makes with a World (`dst.WithCancel`, `dst.WithTimeout`
and the rest, and through them the request contexts of `dsthttp` and
`dstgrpc` and `errgroup.WithContext`) carries it, so code handed one
of those needs no `dst.WithWorld` of its own.

In production the same `dst.WithWorld` call puts the World in the root
context. It is needed there only when `main` builds its own real World
(`realworld.New`, with custom devices): a World put in a context rides
it to every child context, and without it code using `dst.FromContext`
silently gets the default real World instead. With the default real
World, production needs no `dst.WithWorld` at all: the fallback above
is already it.

Choose the carrier by who owns the call sites. The constructor and
field pattern is right when the code has types that own their
concurrency: the World is explicit, the linter can see where it lives,
and a library's options struct takes it without breaking anyone. The
context is right when the code already threads one through every call
and the far ends are not yours to re-sign: the World reaches leaves
without touching the packages between. `dst.Current()` is neither: it is
the last resort for leaf code no World can reach at all, with no
parameter and no context to carry one, and dstlint reports every use.

::: warning Fresh root contexts carry nothing
A `context.Background()` or `context.TODO()` deep in the call tree
undoes the carrier: the context the code was given, with its World and
its deadline, stops there. `dst.FromContext` of the fresh one falls
back, and the simulation warns where. Derive new contexts from the one
you were given, or make one with `dst.WithWorld(context.Background(), w)`
when the World is what you have. dstlint reports these as `root-context`,
and a `dst.FromContext` where a World is already in reach as
`from-context`.
:::

One practical note before the first run: dstmigrate type-checks the
whole dependency closure of the packages it is given, so on a large
module the first run downloads modules and can take minutes. Run it per
package with `-n` first; the full-module run is for later, when the
shape is known.
## Step 2: let dstmigrate do the substitutions

```sh
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest \
  -world 'Server=$.w' ./pkg
```

`-world` says where each type keeps its World (`$` is the receiver).
The rewrite is in place:

| Before | After |
|---|---|
| `go f()` | `w.Go(f)` |
| `make(chan T, n)`, `c <- v`, `<-c` | `dst.MakeChan[T](w, n)`, `c.Send(v)`, `c.Recv()` |
| `select { ... }` | `dst.Select(w, dst.OnRecv(...), dst.OnSend(...), ...)` |
| `time.Now()`, `time.Sleep(d)`, `time.After(d)` | `w.Now()`, `w.Sleep(d)`, `w.After(d)` |
| `sync.Mutex`, `WaitGroup`, `Once`, ... | `dst.Mutex`, `dst.WaitGroup`, `dst.Once`, ... |
| `context.WithTimeout(ctx, d)` | `dst.WithTimeout(w, ctx, d)` |
| `os.OpenFile(...)`, `os.Rename(...)` | `w.FS().OpenFile(...)`, `w.FS().Rename(...)` |
| `net.Listen`, `net.Dial` | `w.Net().Listen`, `w.Net().Dial` |
| `rand.IntN(n)` | `w.Rand().IntN(n)` |
| `atomic.AddInt64(&s.n, 1)` on a field only atomics touch | `s.n.Add(1)`, with `n dst.Int64` |

Where it finds no World it writes `__w`, which won't compile, rather than
escape silently: its summary lists each by line and column. Every row it
can make is in [Substitutions](/reference/substitutions); what it
can't, it keeps and reports, with why.

Useful flags:

- `-tests` also migrates `_test.go` files; `-test-world` names their
  World (often the real one).
- `-world-field 'Config.World'` writes the library pattern above.
- `-world-param 'helper'` adds the World as an owner-less helper's first
  parameter, at every call too.
- `-world-ctx` takes the World from the context instead: for code that
  threads a `context.Context` everywhere (see the previous section).
- `-real-fs 'tools.go'` leaves a file's `os` calls alone (operator tools,
  test fixtures).

### select

Each case becomes a callback; a variable carries a `return` or `break`:

<<< @/snippets/migrating/server.go#select

Like Go's, `Select` picks at random among the ready cases (in a
simulation, by the seed), runs `dst.Default(fn)` if none is ready and
there is one, and otherwise waits. On the real World `Select` costs
about 4× a native `select` (reflection). On hot paths with two or three
cases and no default, `dst.Select2` and `dst.Select3` compile to a
native one.

## Step 3: find and fix what escaped

dstmigrate marked each package it rewrote as simulated, with a comment
in one of its files:

<<< @/snippets/migrating/store/store.go#directive

A package whose code imports `dst` is checked with or without it ([what
dstlint checks](/guides/escapes#dstlint)). Run the linter:

```text
$ go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
…/store/log.go:7:14: time.Now escapes the World; use w.Now() [escape]
```

Each report names its World replacement: make it, or excuse the line
with `//dst:ok` and a reason. On a large codebase, adopt one rule at a
time. Each report ends with its rule's name, and `-only` runs just the
rules you name:

```sh
dstlint -only escape ./...                # first the escapes
dstlint -only escape,real-clock ./...     # then add a rule, in CI too
```

Once the list is most of the rules, turn it around: plain `dstlint` with
`-disable` for the few not yet clean.

### What the linter can't fix for you

| Problem | How it shows | Fix |
|---|---|---|
| **Map iteration order** decides something (which peer first, the order of sends) | the determinism check reports the seed and the first differing step; `dstlint`'s `map-order` rule flags World operations in map order | sort the keys first |
| **A library that waits on its own** (its own goroutines, sleeps or I/O) | a stall warning naming where it blocks, then the watchdog | a World option in the library, a World-backed implementation of its interface, an adapter (`dsthttp`, `dstgrpc`, `integration/x`), or a [fake](/guides/fakes) |
| **Raw blocking** in code dstmigrate didn't reach (a plain channel, a `sync.Mutex` someone waits on, real I/O) | a stall warning after 250ms of wall time, the watchdog after 10s | the World's version: `dst.Chan`, `dst.Mutex`, `w.FS()`, `w.Net()` |
| **Package-level primitives and state** | see below | see below |
| **A pool holding World objects** (a `*dst.Timer` in a `dst.Pool`) | `dstlint`'s `pooled-world-value`; the run fails using another World's object | where the World is known, `if dst.Simulated(w)` make a fresh one in `w`, otherwise take one from the pool |
| **Finalizers and cleanups** that decide outcomes | `dstlint`'s `gc-timing` | keep outcomes off them; don't register them for objects made in a simulated World (`dst.Simulated(w)`) |
| **A spin loop on an atomic** (waiting for another goroutine to set it) | the watchdog fails the run: the scheduler switches only at World operations, so the goroutine it waits for never runs | call `w.Yield()` in the loop ([Substitutions](/reference/substitutions)) |

[Escapes](/guides/escapes) has more on each warning and failure.

### Package-level primitives and state

Every simulated host and process runs in one Go process, and a sweep
runs several seeds at once. A package-level variable is shared by all
of them, and kept across a process's restart.

- **A package-level lock, WaitGroup, Once or Cond** (`dstlint`'s
  `global-primitive`) is shared by the seeds running at once. One
  simulation can't wake another's goroutines, so the World fails the
  run as misuse, naming the primitive. Move it, with the state it
  guards, into the instance that owns that state:

  <<< @/snippets/migrating/globals.go#per-instance

- **A package-level `sync.Once` for a one-time setup** that never waits
  on anything and computes a value no simulation changes (a parsed
  table, a compiled regexp): use `dst.OnceFunc`, `OnceValue` or
  `OnceValues`, which work in a simulation even when made outside one.

  <<< @/snippets/migrating/globals.go#once-value

- **A package-level variable written after init** (`dstlint`'s
  `global-mutable`): a restarted process sees what its dead incarnation
  left, and every host sees every other's writes. Make it per process:
  a field of a value built in the process's start function.
- **A primitive you can't move** (in a dependency you don't control):
  run the seeds one at a time (`Options.Parallel: 1`). A lock a killed
  process held still never unlocks; fake the dependency if that
  matters.

## Step 4: check production didn't change

Run the existing tests on the real World. They should pass unchanged; a
failure is a migration bug.

## Do it a package at a time

Simulated code can call unmigrated code that doesn't block or do I/O,
and the real World stays correct, so merge as you go.

::: info Seeds and regenerating
A newer dstmigrate can change the generated code and renumber seeds.
Recorded seeds replay on their original code; after regenerating, find
them again with a sweep.
:::

Next: [Designing the workload](/guides/workload).
