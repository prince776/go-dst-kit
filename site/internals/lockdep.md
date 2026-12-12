# How lock-order detection works

Linux's lockdep learns the order in which locks are taken. It reports a
cycle of orders without waiting for the deadlock. This detector does the
same for the World's locks. The kernel groups locks by class. This one
tells locks apart per instance ([limits](/limits#lock-order-detection)).
[Lock-order detection](/guides/lockdep) says how to use it.

## What it records

Every acquisition of a `dst.Mutex` or `dst.RWMutex` by a simulated
goroutine is reported to the detector. The World's lock primitives call
`sched`'s lock observer after the take. While a task holds a lock and
takes another, the detector records the **order** held-lock to
acquired-lock. It keeps the first site where that order was taken: the
function and file:line of the first frame that is neither the kit's nor
the runtime's.

The orders live in a **graph per lock instance, per process
incarnation**. Nodes are the locks a run has seen, numbered L0, L1 and so
on in first-seen order. An edge is one recorded order.

- The observer knows a lock by its number (a `sched.LockID` kept in the
  lock), never by the lock object. The bookkeeping holds no lock, so a
  lock a request is done with can be freed while the run goes on
  ([lockdep-no-lock-retention]).
- Each host process, and each restart of one, has its own graph
  ([lockdep-per-process-graphs]). A cycle that runs through another
  process, such as a service that takes a program lock while it answers a
  `Call`, is not predicted. With a service host (`h.Service`), a fake's
  locks are the service's process's: the operation of a `dst.Call` runs on
  the service host's machine, so a fake's lock and a program lock never
  share a graph ([lockdep-service-host-separate]). A fake that runs in the
  caller's goroutine, with no service host, is the caller's: its locks are
  seen like the program's.

## Cycles and findings

After every new edge, the graph is searched for a cycle. Two orders that
close a loop mean some schedule between the run's steps deadlocks, even
though this run's schedule didn't.

- **Each cycle is reported once.** Its identity is its canonical site
  sequence. The same cycle taken by another process, or by a restarted
  incarnation, is the same finding. Two cycles through the same sites
  but other locks of one process stay separate.
- **Only a reported finding marks a cycle seen,** never an excused
  cycle. An excuse in one incarnation never silences an uncovered cycle
  elsewhere.
- **A search returns one cycle.** It does not enumerate every cycle
  through the edge that completed it. An excuse is judged over the whole
  region instead (below).

A seed with findings fails at its end with a `LockOrderError`, kind
`lockorder`. A seed that also failed on its own keeps its own failure's
kind, and the findings follow its text. The report has no header line
counting the findings, so the failure's first line stays the seed's own.
That line is its signature, which exploration, shrinking and dstbench
count ([lockdep-joins-seed-failure]). The shared join is described in
[leak detection](/internals/leaks#failing-a-seed).

A finding's first line, when it is the only failure, is the cycle's first
edge. That edge is the one whose site reads smallest, not the one with
the lowest lock number. Numbers follow the order a run first met its
locks. Two seeds that enter one cycle at different locks would otherwise
print it from different edges and give two signatures
([lockdep-cycle-canonical]).

## Excuses

`Options.LockdepExcuse` quiets the cycles an API contract keeps apart
([lockdep-excuse-passes]).

**Pairs.** Each edge records every distinct site **pair**: where the held
lock was taken, and where the new one was. The bound is 8. Past it, the
edge is marked "more pairs" and is never excusable, because an unchecked
pair could be one the entry doesn't name. The holder's function is
captured when its lock is acquired. Only excuses read the names, so a run
without them pays no stack capture for repeated orders.

**Judging at the end.** A cycle whose recorded pairs are all inside one
entry is held back when it forms. It is judged again at the report,
against the run's last pairs. An excuse covers a cycle only when both
functions of every recorded pair of every one of its orders match one of
the entry's names, and every name matches a function
([lockdep-excuse-every-site]). Judging at the end makes this rule real:

- A later acquisition can add a pair to one of the cycle's orders, and
  the excuse's coverage becomes false.
- A later run of the seed can reach a function the entry names, and the
  entry becomes complete.
- Pairs only accumulate outside an entry. A cycle with one is a finding
  the moment it forms.

**The region.** An entry that covers the cycle the search found does not
excuse the new order by itself. Another cycle through it, sharing even
its first hop, may take an order the entry doesn't name. So the entry
must cover the whole **region**: every order between locks that are
reachable from the new lock and can reach the lock it was taken under.
That takes two linear walks, forward and backward, and no enumeration.

- Every cycle through the new order lies inside the region, so one
  covered region covers them all.
- A pair that an order of the region gets later turns the held cycle
  into a finding at the report.
- This errs on the safe side. An uncovered order in the region that lies
  on no cycle through the new one still makes a finding.
- The reported cycle is then one through an order the entry doesn't
  name, when a cheap search finds one. Otherwise it is the found cycle.

The still-covered cycles are counted as excused in the sweep summary. The
rest fail the seed. An entry that excused nothing in the sweep is
reported once as stale ([lockdep-excuse-stale]). A malformed entry
(fewer than two names, or an empty one) fails the sweep once, before any
seed or worker process starts, naming the entry. A negative
`LockdepMaxOrders` does the same, naming the knob
([lockdep-excuse-malformed]).

## Try-locks and read locks

| Case | What the detector does |
|---|---|
| A successful `TryLock` | Adds no order **into** the lock it took: it could not have blocked, so no one was waiting for it, and an order closed only through a try is not a deadlock. Its **outgoing** orders are real and are recorded ([lockdep-tryleaves-no-edge]). |
| Two goroutines read-locking two locks in opposite orders | Reported, even if no writer ever comes. A writer queueing between the two read locks would deadlock, and the report doesn't watch for writers ([lockdep-reads-are-locks]). |
| A goroutine read-locking a lock it already read-locks | Reported on its own, once per lock per incarnation. A writer arriving between the two would wedge the goroutine against itself ([lockdep-recursive-read]). |
| A successful `TryRLock` | Not a recursive read: it could not have blocked, so no writer arriving in between wedges it. |
| Several readers of one lock | Each reader's hold is tracked separately. One reader's `RUnlock` removes its own hold only, so its later acquisitions add no orders from that lock. The other readers' holds are all recorded ([lockdep-shared-reads]). |

## Dying goroutines, crashes, kills

| Case | What the detector does |
|---|---|
| A crash or a kill | The machine's graph and held sets go with it. The edge count goes too, because the cap and the run's order count count the live bookkeeping. The restarted incarnation records its own fresh orders ([lockdep-kills-drop-state]). |
| The dead graph | It is freed in fact, not only in the count. Its held (excused-so-far) cycles are settled at the crash, since their pairs can grow no more. The notes of the cycles judged in it go with it. A process that restarts a thousand times with a recurring cycle retains no more than one that never restarts ([lockdep-report-caps]). |
| A lock call for an already-dead machine | Records nothing. Nothing resurrects a dead incarnation's graph, and no dead goroutine's waits are invented. |
| A goroutine that ends holding a lock | Leaves no held entries behind, so the later unlock adds no orders from it ([lockdep-holder-ends]). Another goroutine may release the lock later. |
| A goroutine unlocking a lock another holds | Clears the lock from the holder's bookkeeping, so the holder's next acquisition adds no stale order. |
| Several goroutines hold the lock and the releaser holds none (a read handoff) | The detector can't tell whose hold the release freed, so the lock leaves every holder's bookkeeping. A wrong holder's held set would invent orders the run never proved, while a missing one only misses edges ([lockdep-unlock-by-other]). |
| A check or timer callback between steps | If it takes and releases a lock of its own, it never touches the detector. A release reported for it would clear a goroutine's hold and hide real cycles ([lockdep-callback-releases]). A callback releasing what a goroutine took is recorded as above. |

## Why the run is unchanged

The observer is passive. It records, and the only thing it can do to a
run is fail the seed at its end. It draws no randomness, yields no step,
logs nothing mid-run and touches no schedule. The same seed gives the
same fingerprint, the same steps and the same simulated time with
detection on and off ([lockdep-no-schedule-change]).

In the real World the hook is never reached. The World's lock primitives
report to the scheduler only on the simulated path, and with no observer
set the call is a no-op, so production code pays nothing.

## What it costs

- **A new order** captures the acquisition's program counters: one
  `runtime.Callers` into a fixed slice, for the finding text.
- **A repeat of a known order** captures nothing without excuses. The
  pairs are an excuse's input, and with no excuse nothing reads them. So
  a repeat is a map lookup and the held-set bookkeeping.
- **With excuses,** every acquisition is captured and named, because an
  excuse must name every site of every order. One `runtime.CallersFrames`
  walk is done per distinct stack, and cached. The pairs grow per
  sighting, up to their cap.
- **The cycle search** runs only when an acquisition adds a new edge. A
  repeat of a known order walks nothing, however large the graph has
  grown ([lockdep-searches-new-edges]). The region walks run only when an
  excuse covers the cycle a search found.
- **Text** (`function (file.go:line)`) is made only when a finding is
  reported, so a run without excuses never pays for symbol lookup. The
  text carries no addresses or argument values, so the same seed's
  finding is byte-identical in every process that runs it
  ([lockdep-stable-text]).

Measured on one machine, with 20,000 nested acquisitions of one order
under one goroutine, a seed's wall time, three runs each:

| Detection | Wall time |
|---|---|
| off | 45 to 59 ms |
| on, no excuses | 55 to 73 ms |
| on, with excuses | 130 to 250 ms |

What a sweep costs overall depends on its share of steps that take locks.
Skipping the capture for repeats bounds the detector's own
per-acquisition work, and the cycle search is the rest.

## The cap

Each run's graphs are capped at 32768 recorded orders in total. The
sweep's `Options.LockdepMaxOrders` (`-dst.lockdepmax`, where 0 takes the
default) sets one cap for every run of the sweep.

| Per recorded order | Size |
|---|---|
| from a shallow stack | about 330 bytes |
| from a 40-frame stack | about 500 bytes |
| with excuses | about 30 more |

An order holds its map entries, the taking task's name and up to 32
program counters, and with excuses up to 8 site pairs. The bookkeeping
is 11 to 17 MB at the cap. Two measured workloads, at 100 seeds each,
landed near 18% of the cap.

- **The cap counts the run's live orders.** A crashed incarnation's edges
  go with its graph, freeing their places.
- **A run reports at most 100 findings,** and counts the rest ("... and N
  more") ([lockdep-report-caps]).
- **Past a graph's cap,** later orders go unrecorded, so a cycle through
  them would be missed. That must not be silent. A seed that reaches the
  cap says so whether it found anything or not: in its report when it has
  findings, and always in its record's stats.
- **The sweep then prints the note once,** beside the other warnings,
  however its seeds fared. The note names the knob to raise, and comes
  next to a one-line summary of the sweep:

```text
lockdep: 100 seeds: max 5575 locks, 6014 orders in a seed; 0 findings, 0 excused
```

The cap alone never fails a seed: reaching it means less was checked,
not that anything was found.
