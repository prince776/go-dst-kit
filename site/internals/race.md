# How race detection works

Go's race detector is ThreadSanitizer (TSan) built into the runtime. It
gives each goroutine a vector clock, and every synchronising operation
(a channel send, an unlock, a `WaitGroup.Done`) carries clocks from one
goroutine to another. Two accesses to one word, one a write, whose clocks
don't order them are a data race. It reports races Go's memory model
allows, not only the ones a run happened to hit.

A simulation hides them. The scheduler runs one goroutine at a time and
passes a **baton** between them through real channels and mutexes. TSan
sees each hand-off as synchronisation, so every access looks ordered
after every earlier one, and plain `-race` reports almost nothing. The
kit's own code (the scheduler, the devices, the harness) also touches
memory from many goroutines, which TSan would report as noise if the
hand-offs were simply hidden.

So race detection does three things. It hides the baton from TSan, adds
back exactly the edges Go itself would record, and sorts each report by
whose code made its two accesses. It changes nothing the program can see.
[Race detection](/guides/race) says how to use it.

## Hiding the baton, and Go's edges

With race detection on, each task's goroutine turns TSan's annotations
off around the baton's hand-offs, with a depth count so nested regions
nest. The scheduler's bookkeeping is `go:norace`. What is left is the
program's own synchronisation, which the World's primitives record where
Go's runtime does:

| Operation | Edge added |
|---|---|
| a goroutine started with `w.Go` | the start happens after the `go` statement |
| `Chan` send and receive, buffered and unbuffered | the send happens before the receive completes; a buffered slot orders the k-th receive before the (k+cap)-th send; a zero-size element keeps one sync object for all slots, as Go does |
| `Chan` close | the close happens before a receive that sees it; the close and a send both touch the channel's own word, so an unordered pair is a race |
| `Select` | the arm that runs gets its channel's edge |
| `Mutex`, `RWMutex` | the real `sync` lock inside is taken with TSan on, so its own edges are Go's |
| `WaitGroup` | `Done` before the `Wait` it releases; `Add` from 0 and a `Wait` touch the sema word, so an unordered pair is a race |
| `Once`, `OnceFunc`, `OnceValue` | `sync.Once`'s algorithm, with its lock and atomic seen |
| `Cond` | the user's lock is seen; the waiters' bookkeeping is hidden |
| `Pool` | `Put` release-merges and `Get` acquires on `sync.Pool`'s hashed address |
| typed atomics (`dst.Int64`, ...) | `sync/atomic`'s own edges |
| timers and `AfterFunc` | the arming (`NewTimer`, `Reset`, `AfterFunc`, `NewTicker`, `After`, `Tick`) happens before the callback, or before the receive of the value it sends; each arming has its own token |
| contexts | the cancel happens before `Done`, `Err` and `Cause` see it; a `dst.AfterDone` callback happens after every registration made before the cancel, and after the canceller up to the cancel, as Go's context mutex orders it: a registration takes the context's token and the cancel takes it before it starts the callback |
| I/O through the World | a write happens before a later successful read (one sync object per run, as `syscall.Write` and `syscall.Read` record) |

A dropped tick, a `Stop`'s drain, a stat and a datagram's send and receive
carry no edge, as in Go. `sync.Pool`'s habit of dropping one `Put` in four
under `-race` is not copied, because it would move seeds.

## The loop: rule L and fire goroutines

The scheduler's loop runs between steps. Its own sync stays visible, so a
real lock between two runs' loops in one process is seen, and two runs
racing on a global are caught. But the loop must never take a task's
clock: whatever clock the loop holds, it hands to every task it wakes.
That is **rule L**. The program-edge annotations return early on the
loop.

Rule L needs the loop to run nothing but the kit's own bookkeeping. Code
that might synchronise with a task runs on a **fire goroutine** instead:
a fresh goroutine the loop starts and waits for, with the hand-off hidden
on the loop's side.

| Callback | Runs on | Ordered after |
|---|---|---|
| a device's own timer (`sim.Env.After`) | a fire goroutine, as device code | its arming |
| a context's deadline cancel | a fire goroutine | its arming |
| the harness's grace kill after a termination | a fire goroutine | its arming |
| `Always`, `State` and `Progress` checks (the invariant pass) | a fire goroutine, chained | the check before it |
| a sleep's wake, a `dst` timer's send, `AfterFunc`'s spawn, a `Cond`'s timeout, a fork | the loop | (bookkeeping, annotated explicitly) |

This is Go's own shape. Go runs an `AfterFunc` callback on a new
goroutine, ordered after the timer's arming and before nothing. A fire
goroutine acquires its arming's token and then runs with its own sync
seen, so a device's lock taken in a timer orders the timer before the
device's later calls that take it. The checks are chained by one token,
so consecutive checks are one observer, as they were on the loop. A
program's `dst.Mutex` taken by the loop itself is a kit bug, and fails the
run with a `KitBugError`.

The stall watcher and the profile sampler run beside the baton, on their
own goroutines, with their sync seen.

## The device marker

A report has two stacks. The filter must tell, for each, whether the
access is the program's or a device's. It does so by position (a marker
frame below the access) and, where no marker can be, by the run's device
types, never by a list of packages or by which device it is, so the
built-in disk and a user's disk are judged the same.

A **marker** is a small function in the kit's `internal/devmark`, never
inlined, that calls a closure so that its frame shows in TSan's stack.
There are three:

- `devmark.Call` wraps every call into a device: the World layer's
  calls, the kit's own calls (fault injection, crashes and restarts,
  construction, `Release`, the harness's network calls), and a fake's
  operation inside `dst.Call`.
- `devmark.Go` wraps a goroutine a device starts: one on a device's own
  World, or one started inside a device call.
- `devmark.Prog` wraps the program's code that a device runs: a `WalkDir`
  visitor, the reader of an `io.Copy` fast path, and a fake's
  `dst.Callback`. Goroutines started there are the program's.

An access is **device code** when the first marker below it is `Call` or
`Go`. A task also counts its depth of device calls, so a goroutine
started inside a device call is a device goroutine, and `Prog` resets the
depth for the program's callback.

**Fakes are devices.** `dst.Call` enters the same marker around its
operation, on the caller's goroutine or on a service host's. A fake's
goroutines and timers are device goroutines and timers. The fault
decision and `dst.Call`'s own bookkeeping stay the kit's.

**A device type's methods are device code too.** A capability the
program reaches through `dst.As` (a socket setter, a disk's extra method,
a method of a file the disk handed out) runs with no marker. So the run
records its **device types**: its disks', its network's and its named
devices' (`dsttest.Device`) types; the type of every handle a device
hands out, which the World layer sees as it wraps it (files, connections,
listeners, packet connections, `DirFS`); the type of every resource a
fake behind `dst.Call` registers with `dst.Opened`; and, for each, the
types it wraps (its `Unwrap` chain and its embedded fields). An access
with no marker is device code when its first frame outside the standard
library and the kit is in a device type's package and is, or is called
from that package by, a method of a device type: a capability and the
helpers it calls. Other code in the same package (a function, another
type's method) is the program's, so a named device declared next to the
program, even in the package under test, changes nothing about the
program's own races.

## The World layer

Leak tracking already wraps every handle a simulated World hands out, in
generated types that keep each handle's exact method set
([How leak detection works](/internals/leaks#the-wrappers)). Race
detection uses the same layer. Under the switch every handle is wrapped,
even with tracking off, and each call does what a syscall does in Go:

- **Writes** (`Write`, `WriteAt`): release-merge the run's I/O object,
  call the device inside `devmark.Call`, then record a read of `p[:n]` on
  the caller's goroutine.
- **Reads** (`Read`, `ReadAt`): call the device, record a write of
  `p[:n]`, and acquire the I/O object when the read succeeded (no error,
  `io.EOF`, or bytes before an error).
- **No copy.** The device sees the program's own buffer, as without race
  detection. A device that keeps the buffer, or hands out a slice of its
  own state, races with the program's later use of it, and that is
  reported.
- **Shims.** A device's `ReadFrom` or `WriteTo` gets a reader or writer
  whose calls run in `devmark.Prog`, so the program's reader runs as the
  program's. The shim keeps the methods a device may look for
  (`*io.LimitedReader`, `io.WriterTo`, `io.ReaderFrom`,
  `io.StringWriter`).
- **Callbacks.** `WalkDir` and `Walk` visitors run in `devmark.Prog`.
- **Helpers.** The `dst` helpers that reach a capability through
  `dst.As` (`LockFile`, `Link`, the socket setters, `Fdatasync`, ...) run
  it in `devmark.Call`.

Datagram buffers are recorded too, where Go records nothing (the kernel's
copy is invisible to TSan). So a race on a UDP buffer against a
concurrent receive is reported here and not by plain `-race`. It is a
real race of the program's.

## The filter

After a seed's race pass, its worker reads the reports TSan wrote to its
log and judges each, in order:

| Rule | A report whose | Verdict | Why |
|---|---|---|---|
| 1 | two accesses are both device code | dropped | a device's internals, serialized by the baton |
| 2 | two accesses are on two different goroutines that the scheduler's `Run` made | kept | two runs' loops, truly concurrent in one process |
| 3 | one access is beside the baton (the stall watcher, the sampler) and the other under it | kept | truly concurrent |
| 4 | non-device access is on a kit goroutine, or its first frame outside the standard library is the kit's; or whose two accesses are both in `_test.go` files | dropped | the kit's own memory, or the harness's |
| 5 | none of the above | kept | the program's race |

- **A device side is never dropped by rule 4.** It is placed at the
  program's call (the first frame below its marker that is neither the
  kit's nor the standard library's) and named by its own top frame.
- **The standard library and the kit's adapters are passed over.** An
  access in `net/http` or in `dsthttp` is owned by the program frame
  below it, so a handler's late write to its `ResponseWriter` is kept, as
  Go keeps it.
- **A frame is the standard library's** only when its package is in no
  module of the binary's build information, its path has no dot, and its
  file is under the standard library's source directory (as the binary
  names it). With `-trimpath`, where files carry no directory, its first
  element decides. A module named without a dot stays the program's, and
  with full paths also one named like a standard package (`go/...`,
  `internal/...`).
- **A lost stack.** TSan can fail to restore a stack from its history. A
  report with one is dropped only when its restored side alone decides it
  (rule 4); otherwise it is kept and marked lost.
- **A report the parser can't read** is kept, never guessed at.

## Two passes, the workers, and why the run is unchanged

A check between steps reads program memory on another goroutine. TSan
keeps a few cells of history per word, so those reads can push out the
program's write, and the program's later race on the word goes
unreported. So each seed runs twice in its worker. The **race pass** runs
no `Always`, `State` or `Progress` callbacks and no heap check, and its
reports are judged. The **invariant pass** runs everything as without
race detection, and its reports are skipped. The seed's result is the
invariant pass's. A race finding joins it after any other detector's,
and a race pass that failed when the invariant pass didn't is reported
as such. `Final` checks run in both passes, after an edge that orders
every task before them. So a `Final` check racing with a goroutine that
is still running is not reported ([limits](/limits#race-detection)).

The workers run with a `GORACE` of their own:

- **`history_size=0`** by default, which costs least. A lost stack says
  to raise it.
- **`halt_on_error=0`**, because most reports are the simulation's own.
- **`suppress_equal_addresses=0`**, so a race on an address an earlier
  seed used is still reported.
- **`suppress_equal_stacks=1`.** TSan reports a pair of access stacks
  once per process, the creating `go` statement included. A dropped pair
  is dropped again, since its stacks decide its verdict. A kept one would
  hide the same race in a later seed. So a worker that kept a race
  **retires** after that seed. Reporting every repeat instead costs about
  4x, almost all of it device-against-device reports.

The worker also pins `GOMAXPROCS` to 1 and fires one timer at start-up
with its sync seen, so the runtime's per-P timer context is made from an
ordered goroutine. And it stops the testing package from failing the test
on reports the filter drops.

None of this moves the run. The hiding and the edges are TSan
annotations, which draw no randomness and take no step. The fire
goroutines are scheduled exactly where the loop ran their callbacks. A
seed takes the same steps, with the same trace, with race detection on or
off. Without `-race`, the switch is a constant false and the race code
compiles away, and the types it touches keep main's sizes.

## What it costs

| On real systems' seeds | Two passes vs a `-race` run without race detection |
|---|---|
| a consensus library, a membership seed | about 1.8x |
| a gossip library | about 9x |
| a small key-value system, eight seeds | about 6x |

Most of the cost is TSan building reports on device code between two
tasks' calls, which the filter then drops. A device-heavy or timer-heavy
program pays the most. Nothing measured orders those device reports
without also hiding the program's real races, so the cost stays, and is
paid only with race detection on.
