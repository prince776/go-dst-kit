# Lock-order detection

This page explains what `-dst.lockdep` (`Options.Lockdep`) does while a
run goes: what the detector records, the rules it applies to try-locks,
read locks and dying goroutines, why the run itself is unchanged, and
what it costs. For how to turn it on and read a finding, see
[Lock-order detection](/guides/lockdep); for what it can and cannot see,
see [Limits](/limits).

## What it records

Every acquisition of a `dst.Mutex` or `dst.RWMutex` by a simulated
goroutine is reported to the detector (`sched`'s lock observer, called
by the World's lock primitives after the take). While a task holds at
least one lock and takes another, the detector records the **order**
held-lock → acquired-lock, with the first site it was taken at: the
function and file:line of the first frame that is neither the kit's own
nor the runtime's.

The orders live in a **graph per lock instance, per process
incarnation**: nodes are the locks a run has seen, numbered L0, L1, …
in first-seen order; an edge is one recorded order. The observer knows a
lock by that number (a `sched.LockID` kept in the lock), never by the
lock object: the detector's bookkeeping holds no lock, so a lock a
request is done with can be freed while the run goes on
([lockdep-no-lock-retention]). Each host process (and each restart of one) has its own graph:
orders never mix across processes, because a schedule cannot make one
process wait on another's lock ([lockdep-per-process-graphs]).

After every new edge, the graph is searched for a cycle: two orders that
close a loop mean some schedule between the run's steps deadlocks, even
though this run's schedule didn't. The search reports the cycles it
finds, each once, as a finding with every order's first site (a cycle's
identity is its canonical site sequence, so the same cycle taken by
another process or by a restarted incarnation is the same finding; only a
reported finding marks it seen, never an excused cycle, so an excuse in
one incarnation never silences an uncovered cycle elsewhere; two cycles
through the same sites but other locks of one process stay separate): a search
returns one cycle, and it does not enumerate every cycle through the
edge that completed it -- an excuse is judged over the whole region
instead (below). A seed with
findings fails at its end with a `LockOrderError` (kind `lockorder`); a
seed that also failed on its own keeps its own failure's kind, and the
findings travel with it after the seed's own failure's text -- the
report has no header line counting the findings, so the failure's first
line (its signature, which exploration, shrinking and dstbench count)
stays the seed's own
failure's ([lockdep-joins-seed-failure]).

A finding's first line, when it is the only failure, is the cycle's
first edge. That edge is the one whose site reads smallest, not the one
with the lowest lock number: numbers follow the order a run first met
its locks, so two seeds that enter the same cycle at different locks
would otherwise print it from different edges and give two signatures
([lockdep-cycle-canonical]).

## Excuses

`Options.LockdepExcuse` quiets the cycles an API contract keeps apart
([lockdep-excuse-passes]). Each edge records not just its first site but
every distinct site **pair** — where the held lock was taken, where the
new one was — up to a bound of 8; past the bound the edge is marked
"more pairs" and is never excusable, because an unchecked pair could be
one the entry doesn't name. The holder's function is captured when its
lock is acquired, and only excuses read the names: a run without them
pays no stack capture for repeated orders.

A cycle whose recorded pairs are all inside one entry is held back when
it forms and re-judged only at the report, against the run's last
pairs: an excuse covers a cycle only when both functions of every
recorded pair of every one of its orders match one of the entry's names
and every name matches a function ([lockdep-excuse-every-site]).
Judging at the end is what makes the every-site rule real — a cycle is
recorded the moment its last order forms, but a later acquisition can
still add a pair to one of its orders (and then the excuse's coverage
becomes false), and a later run of the seed can reach a function the
entry names (and then the entry becomes complete). Pairs only ever
accumulate outside an entry, so a cycle with one is a finding the
moment it forms. Nor does an entry that covers the cycle the search
found excuse the new order by itself: another cycle through it, sharing
even its first hop, may take an order the entry doesn't name. So the
entry must cover the whole **region**: every order between locks that
are reachable from the new lock and can reach the lock it was taken
under (two linear walks, forward and backward, no enumeration). Every
cycle through the new order lies inside the region, so one covered
region covers them all, and a pair an order of the region gets later
turns the held cycle into a finding at the report. This errs on the safe
side: an uncovered order in the region that lies on no cycle through the
new one makes it a finding too. Then the reported cycle is one through
an order the entry doesn't name when a cheap search finds one, the found
cycle otherwise. The still-covered cycles are counted excused in the
sweep's summary; the rest fail the seed. An entry that excused nothing
in the sweep is reported once as stale ([lockdep-excuse-stale]), and a
malformed entry (fewer than two names, or an empty one) fails the sweep
once, before any seed or worker process starts, naming the entry; a
negative `LockdepMaxOrders` does the same, naming the knob
([lockdep-excuse-malformed]).

## Try-locks and read locks

A successful `TryLock` adds no order **into** the lock it took: it could
not have blocked, so no one was waiting for it, and an order closed
only through a try is not a deadlock. The try-held lock's **outgoing**
orders are real — taking a second lock while holding a try-locked one
can still close a cycle — and are recorded
([lockdep-tryleaves-no-edge]).

Read locks take part, conservatively
([lockdep-reads-are-locks]):

- Two goroutines read-locking two locks in opposite orders are
  reported, even if no writer ever comes: a writer queueing between the
  two read locks would deadlock, and the report doesn't watch for
  writers.
- A goroutine that read-locks a lock it already read-locks is reported
  on its own, once per lock per incarnation: a writer arriving between
  the two read locks would wedge the goroutine against itself
  ([lockdep-recursive-read]). A successful `TryRLock` is not one: it
  could not have blocked, so no writer arriving in between wedges it.

Several goroutines can hold one lock's read lock at once, so each
reader's hold is tracked separately: one reader's `RUnlock` removes its
own hold only, so its later acquisitions add no orders from that lock,
and the other readers' holds under the shared read lock are all
recorded ([lockdep-shared-reads]).

## Dying goroutines, crashes, kills

Held sets and graphs are per process incarnation, so a crash or a kill
takes its own state with it: the machine's graph and held sets go, the
graph's edge count goes with it -- the cap and the run's order count
count the live bookkeeping -- and the restarted incarnation records its
own fresh orders, judged on their own
([lockdep-kills-drop-state]). The dead graph is freed in fact, not only
in the count: its held (excused-so-far) cycles are settled at the crash,
since its pairs can grow no more, and the notes of the cycles judged in
it go with it, so a process that restarts a thousand times with a
recurring cycle retains no more than one that never restarts
([lockdep-report-caps]). A lock call reported for an already-dead
machine records nothing: nothing resurrects a dead incarnation's graph.
No dead goroutine's waits are invented.

Go lets a goroutine end while holding a lock (another goroutine may
release it later): the ending holder leaves no held entries behind, so
the later unlock adds no orders from it ([lockdep-holder-ends]). And Go
lets a goroutine unlock a lock another goroutine holds: the unlock
clears the lock from the holder's bookkeeping, so the holder's next
acquisition adds no stale order. When several distinct goroutines hold
the lock and the releasing goroutine holds none of it -- a read handoff
a third goroutine released -- whose hold the release freed can't be
told, and the lock leaves every holder's bookkeeping: the wrong holder's
held set would invent orders the run never proved, while a missing one
only misses edges ([lockdep-unlock-by-other]). And a
check or timer callback between steps that takes and releases a lock of
its own never touches the detector -- it was never taken to it, and a
release reported for it would clear a goroutine's hold and hide the
goroutines' real cycles ([lockdep-callback-releases]); a callback
releasing what a goroutine took is recorded as above.

## Why the run is unchanged

The observer is passive. It records, and the only thing it can do to a
run is fail the seed at its end; it draws no randomness, yields no
step, logs nothing mid-run, and touches no schedule. The same seed gives
the same fingerprint, the same steps and the same simulated time with
detection on and off ([lockdep-no-schedule-change]). In the real World
the hook is never reached at all: the World's lock primitives report to
the scheduler only on the simulated path, and with no observer set the
call is a no-op, so production code pays nothing.

## Cost

Recording an order captures the acquisition's program counters — one
`runtime.Callers` into a fixed slice — once per new edge, for its
finding text. A repeat of a known order captures nothing without
excuses: the pairs are an excuse's input, and with no excuse nothing
reads them, so the repeat is a map lookup and the held-set
bookkeeping alone. With excuses every acquisition is captured and
named (one `runtime.CallersFrames` walk per distinct stack, cached),
because an excuse must name every site of every order, so the pairs
grow per sighting up to their cap. The cycle search runs only when an
acquisition adds a new edge: a repeat of a known order walks nothing,
however large the graph has grown ([lockdep-searches-new-edges]), and
the region walks run only when an excuse covers the cycle a search found.
Turning the counters into text (`function (file.go:line)`) happens only
when a finding is reported, so a run without excuses never pays for
symbol lookup, and the finding's text carries no addresses or argument
values: the same seed's finding is byte-identical in every process that
runs it ([lockdep-stable-text]).

Measured (one machine; 20,000 nested acquisitions of one order under
one goroutine, a seed's wall time, three runs each): detection off
45–59 ms, on with no excuses 55–73 ms. Before the gate, the same seed
took 248–269 ms with detection on, because every repeat captured and
named its stack. With excuses the run names each distinct stack once
(the name is cached by the capture) and takes 130–250 ms; before the
cache, with both ends of every order captured, it took 0.8–1.0 s. What
a sweep costs overall depends on its share of steps that take locks:
the gate bounds the detector's own per-acquisition work, and the cycle
search is the rest.

## The cap and the summary line

Each run's graphs are capped: 32768 recorded orders in total (about
330 bytes an edge from a shallow stack, 500 from a 40-frame one, 30
more with excuses -- its map entries, the taking task's name, up to 32
program counters and, with excuses, up to 8 site pairs -- so the
bookkeeping is 11 to 17 MB at the cap; the two measured workloads at 100 seeds each landed near
18% of it), and a run reports at most 100 findings, counting the rest
("... and N more") ([lockdep-report-caps]). The cap is the sweep's
`Options.LockdepMaxOrders` (`-dst.lockdepmax`; 0 takes the default),
one cap for every run of the sweep. The cap counts the run's
live orders: a crashed incarnation's edges go with its graph, freeing
their places. Past a graph's cap, later orders go unrecorded,
so a cycle through them would be missed — and that must not be silent.
A seed that reaches the cap says so whether it found anything or not:
in its report when it has findings, and always in its record's stats.
The sweep then prints the note once, beside the other warnings, however
its seeds fared, next to a one-line summary of the sweep -- the note
names the knob to raise:

```text
lockdep: 100 seeds: max 5575 locks, 6014 orders in a seed; 0 findings, 0 excused
```

The order cap alone never fails a seed: reaching it means less was
checked, not that anything was found.