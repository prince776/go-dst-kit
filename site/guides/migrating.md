# Migrating your code

To test an existing Go service or library in simulation, its code must
do everything that waits or is nondeterministic through a `*dst.World`.
Your goroutines and channels keep their shape. `dstmigrate` rewrites
your own packages. You handle the libraries that start goroutines or do
I/O on their own, and you write the test harness.

## How hard will it be?

There are four levels, depending on the shape of the code:

| Level | Shape | What you write beyond `dstmigrate` |
|---|---|---|
| **L1** | One self-contained package: own goroutines, files, timers; no network, few dependencies | A test harness: one host, a workload |
| **L2** | A library with I/O behind its own interfaces (transport, log store) or in its own files | Fakes or World-backed implementations of those interfaces, several hosts, checks for the protocol's guarantees |
| **L3** | A service calling services you don't run, or host hardware | Fakes wrapped in `dst.Call` in the test, service hosts, named devices; a model of how each external call fails (`examples/systems/payments`, `examples/systems/hsm`) |
| **L4** | Its own I/O layer, transport or runtime tricks: a VFS, UDP gossip, atomics on hot paths | I/O-layer adapters, escape and determinism work, many checks and planted bugs |

The hardest dependency sets the level. For example, a small service
that uses a UDP library with its own goroutines is L4 for that part.

## Step 1: give the code a World

Pass the World around like a logger: into constructors, and keep it in
a field. The World is the only change to production code, apart from
the deliberate, opt-in exceptions of `dst.Buggify` and `dstbugs`'
planted-bug switches (a no-op in production). Here is a server in your
production code:

<<< @/snippets/migrating/server.go#server

In `main`, you create the real World and pass it in:

<<< @/snippets/migrating/cmd/server/main.go#main

In tests, `dsttest` gives each simulated process its own World.

### If you're a library

A library usually can't change its constructors' signatures without
breaking its callers. Add a World field to its options instead:

<<< @/snippets/migrating/lib/lib.go#config

- **Callers that don't set the field keep working.** `dst.Or(nil)` is
  the real World outside a simulation.
- **A simulation sets the field.**
- **Read it once, in the constructor,** and keep it, because the World
  must not change under a running instance.

If a test forgets to set the field, `dst.Or(nil)` falls back to the
World of the simulated goroutine that called it, so the run stays
simulated. A field left unset, or wiped by a struct assignment, is
usually a mistake, so the sweep warns once for each place where this
happened:

```text
dsttest: warning: a nil World fell back to the simulated one at lib.go:14 (lib.(*Config).world) in 50 of 50 seeds (50 times): a World field left unset? (dst.Or)
```

::: warning Don't fall back to `realworld.Default()`
`if w == nil { w = realworld.Default() }` is fine in production. In a
simulation, though, it silently runs the *real* World, with real
sleeps, real files and nondeterminism, and nothing reports it. Fall back
with `dst.Or(w)` instead, or leave the World nil. dstlint reports the
real World made in simulated code as `real-world`: every
`realworld.Default` or `realworld.New` outside `main` of package `main`.
:::

::: tip The last resort: `dst.Current()`
A helper function that no World reaches can call `dst.Current()`. In a
goroutine that a simulated World started, it returns that process's
World. In any other goroutine, it silently returns the real World, even
in a simulation. Prefer passing a World. `dstlint` reports every use of
`dst.Current()`.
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
mechanically; measure it before choosing it. A dry run's summary counts the `__w` placeholders where no World is at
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

Commit first: dstmigrate rewrites files in place. Add the kit to your
module, then run it:

```sh
go get github.com/prince776/go-dst-kit

go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest \
  -world 'Server=$.w' ./pkg
```

`-world` says where each type keeps its World (`$` is the receiver). If
the type has no such field yet, dstmigrate adds it and reads it as
`dst.Or(s.w)`, so a value whose field nobody set still works. Set the
field in your constructors, or simulated code will run on whichever
World its goroutine belongs to.

dstmigrate rewrites the files in place:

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

Where it finds no World to use, it writes `__w`, which won't compile,
rather than leave a silent escape. Its summary lists each of these by
line and column. Every substitution it can make is in
[Substitutions](/reference/substitutions). Code it can't rewrite is
kept and reported, with the reason.

It then type-checks what it wrote, tests included, and names every place
that doesn't compile. It exits 3 if only `__w` places are left and 1 if
anything else is. Files that build constraints leave out on your machine
(`_linux.go`, `//go:build windows`) are **not** migrated: it names them,
and checks that the result still compiles for their platforms.

It also reports what it changes that callers see: an exported channel
(`<-chan int` becomes `dst.Chan[int]`, so a `Done()` method no longer
satisfies `context.Context`). A retyped `sync/atomic` value prints
differently with `%v`. A package-level variable such as
`var now = time.Now` has no World to use: move it into a type that does.

Migrate a package in the same run as the packages that use its channels
(`dstmigrate ./a ./b`, or `./...`). A channel it returns becomes a
`dst.Chan`, so code left out of the run stops compiling, and can't be
migrated afterwards.

Useful flags:

- `-tests` also migrates `_test.go` files, and `-test-world` names
  their World (often the real one).
- `-world-field 'Config.World'` writes the library pattern above.
- `-world-param 'helper'` adds the World as the first parameter of a
  helper function, and passes it at every call.
- `-world-ctx` takes the World from the context instead: for code that
  threads a `context.Context` everywhere (see the previous section).
- `-real-fs 'tools.go'` leaves a file's `os` calls alone, for example in
  operator tools or test fixtures.

### select

Each case of a `select` becomes a callback. A variable carries a
`return` or `break` out of the callback:

<<< @/snippets/migrating/server.go#select

Like Go's `select`, `dst.Select` picks at random among the ready cases
(in a simulation, the seed picks). If no case is ready, it runs
`dst.Default(fn)` when there is one, and otherwise waits. On the real
World, `Select` costs about 5 times a native `select`, because it uses
reflection. On hot paths with two or three cases and no default,
`dst.Select2` and `dst.Select3` compile to a native `select`.

## Step 3: find and fix what escaped

dstmigrate marks each package it rewrote as simulated, with a comment
in one of the package's files:

<<< @/snippets/migrating/store/store.go#directive

A package whose code imports `dst` is checked with or without this
comment ([what dstlint checks](/guides/escapes#dstlint)). Now run the
linter:

```text
$ go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
…/store/log.go:7:14: time.Now escapes the World; use w.Now() [escape]
```

Each report names the World replacement to use. Make the change, or
excuse the line with `//dst:ok` and a reason. On a large codebase,
adopt one rule at a time. Each report ends with its rule's name, and
`-only` runs just the rules you name:

```sh
dstlint -only escape ./...                # first the escapes
dstlint -only escape,real-clock ./...     # then add a rule, in CI too
```

Once the list covers most of the rules, turn it around: run plain
`dstlint`, with `-disable` for the few rules that are not clean yet.

Run dstlint in CI from the first migrated package on. An escape it would
have caught in seconds takes much longer to find in a review.

### Keep one code path

Don't write the simulated version of an operation beside the real one,
with an `if dst.Simulated(w)` or a "World is set" test choosing between
them. The simulation then tests a copy, and a bug in the production
branch stays invisible. The World already takes care of the difference: `w.FS()`
is the operating system in production. Write the operation once,
on the World. Where production needs a system call the World doesn't
have, put that one call behind a small function, and keep the ordering
around it (what is written, synced and renamed, and when) in the shared
code. dstlint reports the escapes in the production branch of such a
split.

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
of them, and it keeps its value across a simulated process's restart.

- **A package-level lock, WaitGroup, Once or Cond** (`dstlint`'s
  `global-primitive` rule) is shared by the seeds running at the same
  time. One simulation can't wake another's goroutines, so the World
  fails the run as misuse and names the primitive. Move it, with the
  state it guards, into the instance that owns that state:

  <<< @/snippets/migrating/globals.go#per-instance

- **A package-level `sync.Once` for a one-time setup,** such as parsing
  a table or compiling a regexp, that never waits on anything and
  computes a value no simulation changes. Use `dst.OnceFunc`,
  `dst.OnceValue` or `dst.OnceValues`, which work in a simulation even
  when they were made outside one.

  <<< @/snippets/migrating/globals.go#once-value

- **A package-level variable written after init** (`dstlint`'s
  `global-mutable` rule). A restarted process sees what its previous
  incarnation left, and every host sees every other host's writes. Make
  it per process instead: a field of a value built in the process's
  start function.
- **A primitive you can't move,** because it is in a dependency you
  don't control. Run the seeds one at a time (`Options.Parallel: 1`). A
  lock held by a killed process still never unlocks, so fake the
  dependency if that matters.

## Step 4: check production didn't change

Run the existing tests on the real World. They should pass unchanged.
A failure means the migration introduced a bug.

## Do it a package at a time

Simulated code can call unmigrated code that doesn't block or do I/O,
and the real World stays correct throughout, so you can merge each
package as you go.

::: info Seeds and regenerating
A newer dstmigrate can change the generated code, which changes what
each seed does. Recorded seeds replay only on their original code.
After regenerating, find the failures again with a sweep.
:::

Next: [Designing the workload](/guides/workload).
