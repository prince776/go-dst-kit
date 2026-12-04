# Migrating your code

You need this to test an existing Go service or library in simulation.
Everything that waits or is nondeterministic moves onto a `*dst.World`;
your goroutines and channels stay. A tool rewrites your own packages.
Libraries with their own goroutines or I/O, and the harness, are on you.

## How hard will it be?

Four levels, by the code's shape:

| Level | Shape | What you write beyond `dstmigrate` | Adoptions |
|---|---|---|---|
| **L1** | One self-contained package: own goroutines, files, timers; no network, few dependencies | A harness: one host, a workload | go-diskqueue |
| **L2** | A library with I/O behind its own interfaces (transport, log store) or in its own files | Fakes or World-backed implementations of them, several hosts, checks for the protocol's guarantees | rosedb, hashicorp/raft |
| **L3** | A service calling services you don't run, or host hardware | Fakes behind `dst.Call`, service hosts, named devices; a model of how each external call fails | `examples/systems/payments`, `examples/systems/hsm` |
| **L4** | Its own I/O layer, transport or runtime tricks: a VFS, UDP gossip, atomics on hot paths | I/O-layer adapters, escape and determinism work, many checks and planted bugs | cockroachdb/pebble, hashicorp/memberlist |

The hardest dependency sets the level: a small service using a UDP
library with its own goroutines is L4 for that part. See the
[case studies](/case-studies/), [Substitutions](/reference/substitutions)
and [Tools](/reference/tools).

## Step 1: give the code a World

Pass the World like a logger: into constructors, kept in a field.

<<< @/snippets/migrating/server.go#server

In `main`, the World is real:

<<< @/snippets/migrating/server.go#main

In tests, `dsttest` gives each simulated process its own World.

### If you're a library

Signatures like `yamux.Server(conn, cfg)` or `raft.NewRaft(conf, ...)`
can't change. Add a World field to the options, with `dst.Or` for nil:

<<< @/snippets/migrating/lib/lib.go#config

Existing callers keep working unchanged; a simulation sets the field.
Read the World once, in the constructor: it mustn't change under a
running instance.

`dst.Or(nil)` is the real World in production and the calling process's
in a simulation. There, a nil World is a field left unset or wiped by a
struct assignment, so the sweep warns once per place:

```text
dsttest: warning: a nil World fell back to the simulated one at lib.go:14 (lib.(*Config).world) in 50 of 50 seeds (50 times): a World field left unset? (dst.Or)
```

::: warning Don't fall back to `realworld.Default()`
`if w == nil { w = realworld.Default() }` is fine in production, but in a
simulation it silently runs the *real* World: real sleeps, real files,
nondeterminism, no report.
:::

::: tip The last resort: `dst.Current()`
An owner-less helper no World reaches can call `dst.Current()`. A
goroutine a simulated World started gets its process's World; any other
silently gets the real one, even in a simulation. Prefer passing a
World. `dstlint` reports every use.
:::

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
- `-real-fs 'tools.go'` leaves a file's `os` calls alone (operator tools,
  test fixtures).

### select

Each case becomes a callback; a variable carries a `return` or `break`:

<<< @/snippets/migrating/server.go#select

Like Go's, `Select` picks at random among the ready cases (in a
simulation, by the seed), runs `dst.Default(fn)` if none is ready and
there is one, and otherwise waits. On the real World `Select` costs about 4× a native `select`
(reflection). On hot paths with two or three cases and no default,
`dst.Select2` and `dst.Select3` compile to a native one.

## Step 3: find what escaped

dstmigrate marked each package it rewrote as simulated, with a comment
in one of its files:

<<< @/snippets/migrating/store/store.go#directive

A package whose code imports `dst` is checked with or without it ([what
dstlint checks](/guides/escapes#dstlint)). Run the linter:


```text
$ go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
…/store/log.go:7:14: time.Now escapes the World; use w.Now() [escape]
```

Fix what it reports, or excuse a line with `//dst:ok` and a reason.

On a large codebase, adopt one rule at a time. Each report ends with its
rule's name, and `-only` runs just the rules you name:

```sh
dstlint -only escape ./...                # first the escapes
dstlint -only escape,real-clock ./...     # then add a rule, in CI too
```

Once the list is most of the rules, turn it around: plain `dstlint` with
`-disable` for the few not yet clean.
These escape the linter:

- **Map iteration order** is random per process. Sort keys before acting
  in order (sending to peers, picking "the first"). The determinism check
  reports diverging seeds and the step.
- **Libraries that wait on their own.** Use a World-based implementation
  behind an interface, an adapter (`dsthttp`, `dstgrpc`), or a fake
  ([Faking the services you call](/guides/fakes)).
- **Raw blocking** (a plain channel, a `sync.Mutex` someone waits on, real I/O)
  stalls the simulator, which reports the stack after ten seconds of
  wall time.
- **Package-level primitives.** A global `dst.Mutex` or `Once` is shared
  by a sweep's parallel seeds, so the World fails the run, naming it.
  Make them per instance.
- **Pools holding World objects** can hand a channel or timer to another
  World. Keep the World in the object; remake the channel when it changes
  hands.
- **Finalizers** run when the collector decides. Keep outcomes off them.
- **Spin loops on atomics** must call `w.Yield()`: the scheduler switches
  only at World operations.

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
