# Migrating your code

You need this when you have existing Go code, a service or a library,
and want to test it in simulation.

Migrating means one thing: everything that waits or is nondeterministic
goes through a `*dst.World` instead of the language and standard
library. The structure of your code, its goroutines and its channels all
stay. The substitutions in your own packages are mechanical, and a tool
makes them. What isn't mechanical is everything the tool can't see:
libraries that start goroutines or do I/O of their own, and the harness
your tests need. How much of that there is depends on the code.

## How hard will it be?

Four levels, by the shape of the code, each with the adoptions that
showed it:

| Level | Shape | What you write beyond `dstmigrate` | Adoptions |
|---|---|---|---|
| **L1** | One self-contained package: its own goroutines, files and timers, no network, few dependencies | A harness with one host and a workload | go-diskqueue |
| **L2** | A library whose I/O sits behind its own interfaces (a transport, a log store) or in files it owns | Fakes or World-backed implementations of those interfaces, several hosts, checks for the protocol's guarantees | rosedb, hashicorp/raft |
| **L3** | A service that calls services you don't run, or hardware the host has | Fakes behind `dst.Call`, service hosts, named devices; a model of what each external call can do when it fails | the `examples/payments` and `examples/hsm` shapes |
| **L4** | A system with its own I/O layer, transport or runtime tricks: a VFS, a UDP gossip transport, atomics on hot paths | Adapters for the I/O layer, work on escapes and determinism, many checks and planted bugs | cockroachdb/pebble, hashicorp/memberlist |

Find your level by the hardest dependency, not the average one: a small
service that talks UDP through a library that starts its own goroutines
is L4 for that part. The [case studies](/case-studies/) show what each
adoption found.

This page walks through a migration in the order you'd do it. The full
table of substitutions is in [Substitutions](/reference/substitutions),
and every tool flag in [Tools](/reference/tools).

## Step 1: give the code a World

Pass the World the way you'd pass a logger: into constructors, kept in a
field.

<<< @/snippets/migrating/server.go#server

In `main`, the World is real:

<<< @/snippets/migrating/server.go#main

In tests, `dsttest` gives each simulated process its own World.

### If you're a library

A library often can't change its constructors' signatures: callers you
don't control call `yamux.Server(conn, cfg)` or `raft.NewRaft(conf, ...)`.
Add a World field to the options the library already takes, and fall
back with `dst.Or` when it's nil:

<<< @/snippets/migrating/lib/lib.go#config

Every existing caller keeps working unchanged, and a simulation sets the
field. Read the World once, in the constructor, and keep it: a World
mustn't change under a running instance.

In production, `dst.Or(nil)` is the real World. Inside a simulation it's
the calling process's World, so the code still runs simulated. But a nil
World there usually means a field someone forgot to set, or one a later
struct assignment wiped, so the sweep reports each place it happened
once, as a warning:

```text
dsttest: warning: a nil World fell back to the simulated one at lib.go:14 (lib.(*Config).world) in 50 of 50 seeds (50 times): a World field left unset? (dst.Or)
```

::: warning Don't fall back to `realworld.Default()`
`if w == nil { w = realworld.Default() }` looks equivalent, and in
production it is. Inside a simulation it silently runs the *real* World
under simulated code: real sleeps, real files, nondeterminism, and no
report.
:::

::: tip The last resort: `dst.Current()`
Leaf code that no World can reach (a package-level helper with no owner)
can ask for the calling goroutine's World with `dst.Current()`. A
goroutine a simulated World started gets its process's World; any other
goroutine silently gets the real one, even during a simulation. That
silence is the danger, so pass a World wherever one is reachable.
`dstlint` reports every use of `dst.Current`.
:::

## Step 2: let dstmigrate do the substitutions

```sh
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate \
  -world 'Server=$.w' ./pkg
```

`-world` tells the tool where each type keeps its World (`$` is the
receiver). The tool rewrites the package in place:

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

Where it can't find a World, it writes `__w`, which won't compile until
you pass one in. That's deliberate: a compile error is better than a
silent escape. Useful flags for real projects:

- `-tests` migrates the `_test.go` files too, with `-test-world` naming
  their World (usually the real one).
- `-world-field 'Config.World'` writes the library pattern above.
- `-world-param 'helper'` gives an owner-less helper the World as its first
  parameter, and passes it at every call.
- `-real-fs 'tools.go'` leaves a file's `os` calls alone (operator tools,
  test fixtures).

### select

`select` becomes a function call where each case is a callback. Use a
variable for what a `return` or `break` would have done:

<<< @/snippets/migrating/server.go#select

In the real World `Select` uses reflection, about four times a native
`select`. On hot paths with two or three cases and no default,
`dst.Select2` and `dst.Select3` compile to a native `select`.

## Step 3: find what escaped

Mark the package as simulated, in any file:

<<< @/snippets/migrating/store/store.go#directive

and run the linter:

```text
$ go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint ./...
…/store/log.go:7:14: time.Now escapes the World; use w.Now() [escape]
```

Fix what it reports, or excuse a line with `//dst:ok` and a reason. The
linter knows the substitutions. It can't know everything, so here's what
else escapes:

- **Map iteration order.** If you act on map entries in order (send to
  peers, write records, pick "the first"), the order decides behaviour,
  and Go randomizes it per process. Sort the keys. The runner's
  determinism check reports seeds whose runs differ, with the step where
  they first diverged.
- **Libraries that wait on their own.** Anything that starts goroutines,
  sleeps or does I/O inside. Put it behind an interface and give the
  simulation a World-based implementation, use an adapter (`dsthttp`,
  `dstgrpc`), or, for a service you don't run, a fake with fault points.
  See [Faking the services you call](/guides/fakes).
- **Raw blocking.** A plain channel, a `sync.Mutex` held while someone
  waits, real I/O. It stalls the simulator, which reports it after ten
  seconds of wall time with the goroutine's stack rather than hanging.
- **Package-level primitives.** A global `dst.Mutex` or `Once` would be
  shared by every simulation in the process. A sweep runs seeds in
  parallel, so they'd depend on each other. The World fails such a run,
  naming the primitive. Make them per instance.
- **Pools holding World objects.** A pooled object that holds a channel or
  timer can be taken by code in another World. Keep the World in the
  object, and remake the channel when it changes hands.
- **Finalizers.** They run on the runtime's own goroutine, when the
  collector decides. Keep them out of anything a run's outcome depends on.
- **Spin loops on atomics.** The scheduler only switches goroutines at
  World operations, so a loop waiting on an atomic must call `w.Yield()`.

## Step 4: check production didn't change

Run the package's existing tests on the real World. The real World is the
standard library behind one branch, so they should pass unchanged. If
they don't, the migration changed behaviour, and that's a bug in the
migration.

## Do it a package at a time

Code that isn't migrated yet can still be called from simulated code, as
long as it doesn't block or do I/O. Everything stays correct on the real
World throughout, so a migration can be merged as it goes, one package at
a time.

::: info Seeds and regenerating
What a seed does depends on the exact code it runs. Regenerating with a
newer dstmigrate can change the code slightly and so renumber seeds.
Recorded seeds replay with the code they were found on; after
regenerating, find them again with a sweep.
:::

Next: [Designing the workload](/guides/workload).
