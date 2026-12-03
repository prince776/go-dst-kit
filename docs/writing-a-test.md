# Writing a simulation test

A `dsttest` test describes a system (machines running your code),
traffic (workload goroutines) and what must hold (invariants), and the
runner does the rest: it runs many seeds, injects faults, checks, and
prints a replay command for any failure.

```go
func TestKV(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 300, Faults: dsttest.DefaultFaults()}, func(h *dsttest.Harness) {
		servers := map[string]*kv.Server{} // the current incarnation of each
		for _, name := range []string{"kv1", "kv2", "kv3"} {
			h.Host(name, func(w *dst.World) {
				s := kv.Start(w, name, peers(name)) // recovers from w.FS()
				servers[name] = s
				s.Serve()
			})
		}
		hist := check.NewHistory[check.KVInput, check.KVOutput](h.World())
		for c := range 3 {
			h.Go(func(w *dst.World) { clientLoop(w, h, hist, c) })
		}
		h.Always("at most one leader per term", func() error { return oneLeader(servers) })
		h.Final("linearizable", func(*dst.World) error {
			return check.Linearizable(check.KVModel(), hist.Ops(), check.Options{}).Err()
		})
		h.Expect("leader changed")
	})
}
```

## The setup function

It runs **once per seed**, possibly in parallel with other seeds, so all
state the run uses must be created inside it.

- `h.Host(name, start)` adds a host and boots it. `start` runs on every boot, again after each restart, with
  a World whose disk keeps what was durable and whose network host is
  `name`. Other hosts reach it at `name:port`. Pass `dsttest.NeverCrash()` to keep the runner from crashing
  it (it can still be partitioned).
- `h.Go(fn)` starts a **workload** goroutine on the `test` machine, which
  never crashes. Workload goroutines, and any goroutines they start, must
  finish by the end of the run: one still blocked is reported as a
  deadlock or leak, with what it waits for. Loops meant to run forever go
  on `h.World().Go`.
- `h.Always(name, fn)` checks an invariant after **every** scheduling step.
  It runs between steps, so it may read your servers' fields without
  locks, but it must not use the World: no sleeps, channels, or methods
  that take a `dst.Mutex`. Keep it cheap.
- `h.Final(name, fn)` runs once, after the workload has finished. It may
  use the World: query the servers, crash them to judge their durable
  state (`m.PowerOff()` then read `m.World().FS()`).
- `h.Sometimes(name)` counts a behaviour; `h.Expect(names...)` fails the
  sweep if one never happened in any seed, so a test can't quietly stop
  exercising what it's for.
- `h.Fail(err)` or `h.Failf` from anywhere fails the seed (for checks the
  workload makes as it goes).
- What the faults did, for checks that depend on it ("X was up and
  reachable throughout", "this seed's links stayed fast"):
  `h.Timeline()` (every power loss, kill, pause, cut, stall, full disk and
  slow or lossy link, each with its target, the fault that began it, and
  its true times, `To` zero while it lasts; filter it with `For`, `Of`,
  `Without` and `By`), `h.Quiet(ms...)` (when nothing on the timeline
  touched those machines or the links between them: what a bounded check
  runs over), `m.Faulted("host.slow")` and `h.Link(from, to)` (the link's
  added latency, loss and UDP block for this run). The timeline records
  what happened, whoever caused it.
- The timeline is in true time. A check that windows it takes its times
  from `h.Now()`, never from a host's `w.Now()` (each host's clock has its
  own offset and rate). `Intervals.Covered(from, to)` is how long the
  intervals cover of a window, overlaps counted once (a bound that allows
  for the time a host was paused or its disk stalled), and
  `Intervals.Overlaps(from, to)` whether any meets it:

  ```go
  start := h.Now()
  // ... the operation ...
  held := m.Timeline().Of(dsttest.Paused, dsttest.Stalled).Intervals().Covered(start, h.Now())
  if h.Now().Sub(start)-held > bound { ... }
  ```

## Phases

Each seed runs:

1. **Faults** (`FaultPhase`, default 10s of simulated time): the runner
   crashes and restarts machines, pauses them, partitions the network
   (symmetric or one way), and lets disks tear writes or lose power
   mid-I/O, at rates drawn per seed. `Options.Faults` chooses the classes.
   Every machine also has its own clock, skewed within `Options.Clock`.
2. **Recovery** (`RecoveryPhase`, default 10s): every machine is up, the
   network is whole, and no more faults happen. A correct system must
   make progress here; this is where liveness bugs show up as stuck
   workload.
3. **Final checks**, if the workload finished.

If workload goroutines are still running when recovery ends, the runner
gives the fault-free system one more recovery phase to tell two cases
apart. Goroutines that finish then are reported as **slow**, with how
late they were: the phase is too short, or progress is too slow. Those
still blocked are **stuck**: a deadlock, a leak or lost liveness.

A workload with a fixed amount of work and long timeouts may not fit in
the run. Stop starting operations once the fault phase is over:

```go
for range 100 {
	if h.Phase() != dsttest.Faulty {
		return
	}
	doOneOperation(w)
}
```

Phase is Faulty from the moment setup starts (the faults themselves
start when it returns), so a goroutine setup starts never finds another
phase first, however soon it runs.

## Turning an end-to-end test into a simulation test

An existing scenario (ingest data, run GC, check the result) makes a good
simulation test. Run it repeatedly while faults happen, once more after
they stop, then check the end state, with invariants checked throughout:

```go
func TestIngestAndGC(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Faults: dsttest.DefaultFaults(), FaultPhase: 10 * time.Second, RecoveryPhase: 30 * time.Second},
		func(h *dsttest.Harness) {
			store := fakestore.NewService() // a service you don't run: survives crashes
			model := newModel()             // what should exist: survives crashes
			quietRunDone := false
			h.Host("client", func(w *dst.World) { // runs again after every restart
				db := Open(w, store.Bucket(w)) // recover from durable state
				for h.Phase() == dsttest.Faulty {
					RunIngestAndGC(w, db, model)
				}
				RunIngestAndGC(w, db, model) // faults have stopped: every check applies
				quietRunDone = true
			})
			h.Always("no live data lost, no dangling references", func() error { return checkSafety(store, model) })
			h.Final("the end state matches the model", func(w *dst.World) error {
				if !quietRunDone {
					return errors.New("the run after recovery never finished")
				}
				return checkEndState(w, store, model)
			})
			h.Expect("gc cycle completed", "gc cycle interrupted")
		})
}
```

**Let the runner turn faults on and off.** It draws fault rates per seed
(some seeds have one crash, some many, some none), times the phases and
makes every failure replayable. The scenario reads `h.Phase()`; it
doesn't inject faults itself.

**Put each piece where it lives in production.** Code that dies with the
process (the database library, its GC) runs in a machine's start
function, which runs again after each restart and must recover from
durable state; anything holding a handle to it must use the current
incarnation's. Services you don't run (fakes, with fault points) and the
model are created in the setup function, outside every machine, so they
survive crashes.

**Write checks that stay true under faults.** A step-by-step check like
"after GC, the deleted items are gone" holds only if the GC finished, and
under faults it may not have. Split checks in two:

- *Always true*, even mid-operation or right after a crash: no live data
  lost, no dangling reference, nothing deleted while still referenced.
  These go in `h.Always`, or run unconditionally in the scenario.
- *True once an operation completes*: reclaimed items are gone, packs are
  consolidated, counts match. Run these only when the **system's durable
  record** says the operation completed (a completed-cycle number in the
  GC's metadata, say), not when the call returned nil: a call can fail
  after completing (a lost reply, a crash after the commit) or return
  before its result is durable. Mind what the operation could see: a GC
  cycle reclaims what was garbage when it started, so check only the
  deletions made before that.

In the quiet run after recovery everything completes, so every check
applies; checking that the quiet run finished (as `quietRunDone` above)
makes sure it did.

**Compare against the model, not absolute numbers.** The quiet run
starts from whatever the faulty runs left (half-finished cycles, extra
packs). "Exactly N packs" breaks; "nothing live lost, nothing
reclaimable left, counts match the model" holds.

**Start with faults off.** `Faults` left zero runs the scenario with exact
checks across hundreds of interleavings: concurrency bugs first. Then
turn on crashes and disk faults, then fault points, adjusting checks as
each class goes on.

**Many seeds, a few runs each.**

- Loop the scenario for the whole fault phase: repeated runs reach states
  one run never does (GC over an earlier GC's output, a crash while
  recovering from a crash).
- Most coverage comes from seeds: hundreds in CI, tens of thousands
  nightly from fresh seeds. Keep each seed to seconds of simulated time,
  so failures replay and debug fast.
- Don't limit a seed to one failure: the swarm already gives some seeds a
  single fault, and many bugs need two.
- Draw sizes, orders and ratios from `w.Rand()`, so seeds vary the data,
  not just the timing.
- For a narrow window (between copying a pack and deleting its source),
  put a fault point or `dst.Buggify` there: random crashes rarely land in
  it.
- `h.Expect` both outcomes (completed and interrupted) so a sweep where
  every cycle was interrupted, or none was, doesn't pass quietly.

**Phases are timed, not driven by the scenario.** Set `FaultPhase` to a
few runs' worth of simulated time, and `RecoveryPhase` to comfortably
more than one clean run.

## Recording client histories

For linearizability, record each operation's call and outcome with the
World's clock:

```go
call := hist.Invoke(client, check.KVInput{Op: check.KVPut, Key: k, Value: v})
switch err := put(w, k, v); {
case err == nil:
	call.Return(check.KVOutput{})
case errors.Is(err, errNotApplied): // the server said it definitely didn't happen
	call.Fail()
default: // timeout: it may or may not have happened
	call.Abandon()
}
```

Getting the third case right matters: a timed-out write may still take
effect later, and the checker allows exactly that.

### A key-value service on a consensus library

To check a replicated log (Raft, Paxos) for linearizability, put a small
key-value service on it, as an application would, and record its
clients' history. The service:

- **The state machine** applies commands `{ID, Key, Value, Get}` to a
  map. A command whose ID it has already applied (a client's retry,
  appended to the log again) is answered from its first application and
  not applied again, as Raft's client sessions do. So retries can't show
  as a write applied twice, and the state machine checks the log itself:
  it must see each log index once, in increasing order (`h.Always`).
- **Writes** go through the log (Apply) and wait for the result.
- **Reads** go through the log too, or by ReadIndex (Raft paper §6.4):
  once per term commit an entry of the term (a barrier), so the commit
  index is current; then per read take the commit index, confirm
  leadership with a quorum, wait until the state machine has applied
  that far, and read locally. Both read paths are worth recording:
  ReadIndex is where stale reads hide.

Each operation ends one of three ways, and the history must say which:

```go
call := hist.Invoke(client, in)
res, err := apply(cmd) // through the log, with a timeout
switch {
case err == nil:
	call.Return(check.KVOutput{Value: res.Value, Found: res.Found})
case errors.Is(err, raft.ErrNotLeader), errors.Is(err, raft.ErrEnqueueTimeout):
	call.Fail() // never entered the log: no effect
case in.Op == check.KVGet:
	call.Fail() // a read with no answer changes nothing
default:
	call.Abandon() // a write that may still commit
}
```

Failing a read that got no answer instead of abandoning it keeps the
verdict and spares the checker an operation it must try at every point,
which matters when leadership changes make such reads common. Then:

```go
h.Final("the clients' history is linearizable", func(w *dst.World) error {
	return check.Linearizable(check.KVModel(), hist.Ops(), check.Options{}).Err()
})
```

with the checks that don't need a history beside it: acknowledged writes
survive, every member applied the same sequence, and every member
catches up once faults stop. Plant a bug for the linearizability check
on its own (a ReadIndex without the barrier): the others don't see it.

## Checking recovery: a prefix of the writes

A store with a write-ahead log (or any ordered commit log) promises that
after a crash its state is the state after some first writes, and at
least the durable ones. `check.Prefix` checks that from outside: record
each write as the workload makes it, and after each restart ask which
prefix the recovered state is.

```go
m := check.NewPrefix(make([]uint32, keys), applyBatch, slices.Equal[[]uint32])
id := m.Invoke("put k07", batch) // in the order the store commits; the id stays the write's
switch err := db.Apply(batch, sync); {
case err == nil:
	m.Ack(id, sync) // a synced write makes every write up to it durable
case refusedBeforeTheLog(err):
	m.Refused(id)
}
// ... a crash, a restart:
floor := m.Durable() // a power loss; after a kill, m.Acknowledged()
s, err := m.Recover(readAll(db), floor)
if err != nil {
	h.Failf("recovery: %v", err) // *check.LostDurableError or *check.NotPrefixError
}
m.Truncate(s, kill)
```

The order is yours to supply: writes that commit concurrently must be
invoked in the order the store gave them (by their sequence numbers).
`m.Now()` stamps a read's start, and `m.Window(since)` is the prefixes it
may have seen. Make values identify their writes with `check.Value(key,
id, size)`, and read them back with `check.DecodeValue`: a value from
another key, cut short, or with a changed byte is an error, not a wrong
id.

## Designing the workload

The simulation explores timing: interleavings, crashes, lost replies. It
can only find bugs in what the workload does and what the fakes can say.
Most of a sweep's power comes from these choices.

- **Do what the real clients do.** Retry the same request (same request
  ID, same body) after an error or a timeout. Renew a credential the
  server reports expired. Resend after a lost reply and expect the same
  answer. Go away and come back later. A client that does less misses
  bugs; one that does things the real one never does reports bugs that
  aren't.
- **Several clients per identity.** One user on two devices at once
  sends concurrent requests that a per-user lock, a per-session cache or a
  "re-fetch before write" may not cover.
- **Every writer of shared state.** List what writes each record (an
  account, a balance, a document) and make the workload call all of them,
  often. Bugs between writers (lost updates, double counting) need two of
  them in the same window.
- **Every kind of answer.** Not only success: the outcomes the code
  branches on (not found, refused, blocked, quota exceeded), and inputs
  near limits (long prompts, many items, sizes near chunk or page
  boundaries).
- **Misuse a real client can send.** Replays, a spent token on a new
  request, a stale version. Check they're refused.
- **A model outside the machines.** Record what each client was told and
  what it sent before it sent it (a request whose reply is lost may still
  have taken effect), and check the system's final state against it.
- **Coverage.** `h.Sometimes` each kind of operation and outcome, and
  `h.Expect` the ones a sweep must reach.
- **Check only what is observable.** A goroutine records what it received
  after its receive returns, and the scheduler may run others in between:
  with two consumers, the order the model records is not the order of the
  handoffs. Check what each consumer saw (its own order), what all of them
  saw together (no duplicates, nothing missing), and keep exact ordering
  checks for a run with one consumer. Most false failures while writing a
  model come from checking an order nothing could observe.
- **Rare inputs need many seeds or a swarm over inputs.** A bug that
  needs a value in a narrow range (a word straddling a 9,000-byte chunk
  boundary) shows up in a fraction of a percent of seeds: run long sweeps,
  and draw sizes near the boundaries the code has.

### What a fake should answer

Model the service's documented failure modes, not only its happy path:

| Service | Model at least |
|---|---|
| A database (Cosmos, DynamoDB, Postgres) | throttling (429 or its equivalent: the request didn't run), timeouts that may have committed (`FailAfter`), not found, precondition failed on a conditional write, latency |
| An object store | not found, precondition failed, throttling (503 slow down), a write that committed but whose reply was lost |
| A key service (KMS, Key Vault) | throttling, unavailable, a key that is disabled |
| An HTTP API (LLM provider, payments) | error answers: 4xx for bad requests, 429 with retry-after, 500/503 overloaded; slow answers; answers that are errors in a 200 |
| A webhook sender | at-least-once delivery, duplicates, any order, retries after a non-2xx or a timeout |

## Faults in your own fakes

### Which tool for which fault

| What goes wrong | Enable | You write |
|---|---|---|
| Your host loses power | `host.power-loss` (or `host.crash`: kills and power loss on one schedule) | nothing: the code must recover on restart |
| Your process dies (SIGKILL, a panic, OOM), the host stays up | `process.kill`: the disk keeps unsynced writes | nothing: the code must recover on restart |
| It's stopped gracefully (a deploy) | `process.terminate`: SIGTERM, then a grace period | a SIGTERM handler, if it needs one |
| Most of your hosts restart at once (a power event, a fast rolling deploy) | `host.mass-restart` (not in `DefaultFaults()`) | nothing: the code must recover when few or none of its peers kept their state |
| Your disk loses or tears unsynced writes | `faults.PowerLossEffects()...` | nothing |
| Your disk fills, or its calls fail | `disk.full`, `disk.errors` (every `disk.errors.*`): ENOSPC and EIO, a failed fsync losing the data | nothing: the code must handle the errors |
| The network between your hosts | `link.cut`, `link.cut-one-way`, `faults.Network()...` | nothing |
| Your process or host stalls (GC pause, VM freeze) | `process.pause`, `host.pause` | nothing |
| A service you don't run fails, times out or is slow | `points`: the fault points in a wrapper around its fake | one `dst.Call` per method |
| That whole service goes down | `service.outage`, with a service host (`h.Service`) | nothing beyond naming points `service.op` |
| A service answers, with an error (503 overloaded, 429, a 5xx) | `dst.Inject` in the fake, returning that response | the error response |
| Your own code should sometimes take a rare legal path | `dst.Buggify` | the other path |

Enable them with `fault.Enable(...)` in `Options.Faults` (which defaults
to none); the full list, and which are in `DefaultFaults()`, is in [the fault
model](fault-model.md#faults-fault-faults).

`dst.Call` models the request failing or its reply being lost; it can't
make the service *answer* with an error. Real services do both, and code
often handles them differently (an error response is easy to mistake for
an answer and save), so model the answers too.

Put fault points at the boundary, one per remote round trip. Don't use
them to fake crashes or network faults in your own system: the runner
does those, more realistically.

### A fake, and a wrapper that adds faults

Keep the fake plain: a correct, in-memory implementation of the client
interface, usable in any test. Add faults in a wrapper with the same
interface, one `dst.Call` per method:

```go
// Faulty wraps any Store with fault points.
func Faulty(w *dst.World, s Store) Store { return faulty{w, s} }

var (
	readErrs  = dst.Errors{Before: unavailable, After: unavailable} // a lost read reply changes nothing
	writeErrs = dst.Errors{Before: unavailable, After: timedOut}    // a lost write reply is ambiguous
)

func (f faulty) Put(ctx context.Context, key string, data []byte, ifMatch string) (string, error) {
	return dst.Call(f.w, ctx, "objstore.put", writeErrs, func() (string, error) {
		return f.s.Put(ctx, key, data, ifMatch)
	})
}
```

`dst.Call` decides, per call: **None** runs the operation and returns its
result; **Fail** returns `Errors.Before()` without running it (refused:
nothing happened); **FailAfter** runs it and returns `Errors.After()`
instead of its result (it happened, the reply was lost). Injected
latency waits on the caller's context: if that ends first, Call returns
the context's error and the operation still happens unless the decision
was Fail. So the fake must act like a server that has the request: it
shouldn't give up because the caller's context is done. A context
already done when the call starts isn't sent at all. In the real World,
Call just calls through. [`examples/objstore`](../examples/objstore) is
this pattern in full.

If you write wrappers with pre- and post-call error hooks today, Fail is
the pre-call error and FailAfter the post-call one; the difference is
that the runner chooses them from the seed, so a failure replays, rates
vary per seed, whole services go down, and each firing is counted.

### Choosing the errors

Return what your real client returns in that situation. If the real
service distinguishes "definitely not done" (a 503 before processing, a
failed precondition) from "don't know" (a timeout), map Fail to the
first and FailAfter to the second. If the real client can't tell them
apart, use the same error for both: that forces your code to treat every
error as possibly applied, which is what production demands. Then the
code under test should treat only errors that are certainly refusals as
"didn't happen"; everything else, including a context deadline, is
ambiguous.

### Kinds of operation

- **A read** has no side effects, so a lost reply looks exactly like a
  refused request: map both faults to the same error.
- **A write** is where FailAfter matters: the write is applied and the
  caller sees an error (the lost acknowledgement).
- **A read with side effects** (a queue receive that consumes a message,
  a read that renews a lease) is like a write: FailAfter means the effect
  happened but the caller never heard.
- **A multi-step operation** (a multipart upload, a paginated list) gets
  one point per step: each is its own round trip.

### Names, rates and coverage

- **Names** are `service.operation`. With `service.outage` on and a
  service host (`h.Service`), the runner takes a whole service down for a
  while (every point of it fails), as a real outage would.
- **Rates** are drawn per seed from a stream named after the point: quiet
  in a third of seeds, else failing 0.1% to 20% of calls (a random share
  of them after acting), sometimes slowed by 1ms to 1s. Adding a point
  doesn't change the other points' draws.
- **Overrides**: `Options.Points` sets points by name prefix, the longest
  prefix winning: `{"table.": {}}` silences the table,
  `{"table.insert": {FailAfter: 0.1}}` loses 10% of insert replies.
- **Coverage**: each firing counts as `point NAME: fail`, `: fail-after`,
  `: slow` or `: outage`, so `h.Expect("point table.insert: fail-after")`
  makes sure the ambiguous case was reached.
- Points fire only in the fault phase.

`dst.Inject(w, name)` is the lower-level form, returning the decision
(after sleeping its latency, without watching a context) for a fake that
handles faults itself; `dst.Do` is Call for an operation that returns
only an error.

### Buggify

`dst.Buggify(w, name)` (after FoundationDB's BUGGIFY) is a point in your own
code: it returns true now and then in a simulation, so code can take a
legal but rare path (a tiny buffer, an early flush, a spurious retry) to
shake out bugs that path hides. Each point is active in about a quarter
of seeds and then fires on about a quarter of calls; it is always false
in the real World.

## Running

```sh
go test -run TestKV                          # the sweep (10 seeds with -short)
go test -run TestKV -dst.seeds=20000 -dst.first=random   # a long sweep from fresh seeds (nightly)
go test -run TestKV -dst.seed=2891 -dst.v    # replay one seed with its event log
```

The flags shape `dsttest.Run`, the test's sweep, alone: a `Sweep`,
`Explore` or `Plants` call runs the options it was given, a planted bug
or a measurement meaning the numbers it set.

The first 5 seeds, and every failing seed, run twice, the second time in
another process, to check that the system is deterministic
(`Options.DeterminismChecks`).

### Where the seeds run: worker processes

A sweep's seeds run in worker processes of the test binary, not in the
test's own: `-dst.parallel` of them (default GOMAXPROCS), each running
one seed at a time. The test's process keeps everything across seeds
(which seeds to run, exploring's state, the report); a worker keeps
nothing between seeds. Results are the same as in one process. What
workers add:

- **A seed that ends the process fails alone.** `os.Exit` (`os.Exit(0)`
  too), `log.Fatal`, or a fatal runtime error (stack overflow, out of
  memory, concurrent map writes, a signal) ends its worker: the seed
  fails as "seed N ended the process (exit status 1)", with what it
  printed and its replay line, and the sweep goes on in a new worker.
- **Goroutines a run leaves behind are freed.** A goroutine that hasn't
  returned at the end of a run stays parked for good, in the process it
  ran in. A worker is replaced once its runs have left 4000 such
  goroutines, or its heap reaches 1 GiB, or after 1000 seeds
  (`-dst.budget=parked:4000,heap:1g,runs:1000`).

A worker gets there by running the test function again from the start,
up to the `Run` call it serves, and exits there: the test's code after
it never runs in a worker. So:

- **Code before the call runs once per worker.** Keep expensive setup
  in the setup function (it runs per seed, where the seed runs) or
  behind a `sync.Once`.
- **Earlier calls in the same test return their reports.** In a worker
  serving a later call, each earlier `Run`, `Sweep`, `Explore` and
  `Plants` call runs nothing and returns the report it returned in the
  test's process, so asserting between sweeps works: a planted bug's
  sweep must fail, then the fix's must pass. A test that takes another
  path in the worker (a run the test's process didn't make, or one it
  made skipped) fails, the worker saying which run differed; one that
  stops before the call says where. Reports past 64 MiB in all aren't
  handed over: those calls return an empty report there, and the
  worker says so if the test then stops.
- **The setup function runs in the worker**: state it writes outside the
  simulation (a variable of the test's, counting seeds) stays there.
  Report through the harness (`h.Sometimes`, `h.Count`, checks), whose
  results come back.
- **A Result's `Err` keeps the kit's error types** (`InvariantError`,
  `FinalError`, ...: `errors.As` works, and `Result.Kind` names the
  kind), but an error of your own comes back as its text: `errors.Is`
  against your sentinel doesn't match it.

`-dst.seed`, `-dst.path`, `RunSeed` and `RunPath` run one seed in the
test's own process (that is what a debugger attaches to).
`-dst.inprocess` runs a sweep's seeds there too: for debugging only (a
debugger on a sweep), not for correctness. It drops the isolation, the
recycling and the determinism rerun in another process, and a test that
passes only with it is reading state the workers keep (use `h.Note`).

**Report what the runs saw with `h.Note`.** `h.Note(key, value)` records
an observation of the run; after the sweep, `rep.Notes(key)`,
`dsttest.NotesOf[T](rep, key)` and `dsttest.SumNotes[N](rep, key)` read
every run's, in seed order. A value must cross processes (gob): a basic
value, `time.Duration` or `time.Time`, or a type you `gob.Register`.

```go
rep := dsttest.Run(t, opts, func(h *dsttest.Harness) {
	boots := 0
	h.Host("a", func(w *dst.World) { boots++; serve(w) })
	h.Final("restarts", func(*dst.World) error { h.Note("restarts", boots-1); return nil })
})
if dsttest.SumNotes[int](rep, "restarts") == 0 {
	t.Fatal("no seed restarted a")
}
```

**Make the `Run`, `Sweep`, `Explore` and `Plants` calls in an order
that doesn't change between processes**: not inside a range over a
map. Asserting on one report before the next call is fine: a worker
numbers the calls as the test did, and each earlier call returns there
the report it returned in the test's process. One that takes another
path, or reaches a call with other options, fails the sweep, saying
so. A worker runs with its share of the cores (GOMAXPROCS max(1, P/n),
unless you set GOMAXPROCS or -test.cpu): don't derive a call's options,
or whether the test runs, from `runtime.GOMAXPROCS` or `runtime.NumCPU`.

## Workload features

`h.Feature(name)` is on in half the seeds. Use it to leave whole parts
of the workload out (an action, a pace, a second model): a seed without
some actions does the others more often, and some bugs only show when a
behaviour that crowds them out is absent. On go-diskqueue, consumers that
lag hide one bug entirely and expose another.

`Options.Features` pins features: `{"*": true}` pins every feature on,
`{"*": false, "x": true}` all off but x. Keep one sweep of your original,
fixed workload (whichever way that pins) as a floor: features trade the
easy bugs' rate for the hard ones'.

Don't make a feature of a rare trigger on a failure path (giving up,
then trying something else): a bug needing two such features is left
for a quarter of the seeds. A failing seed's report lists its features,
and `dstbench` shows features that change a bug's rate 3x either way.

## Proving the checks: planted bugs

A check that never fails proves nothing. Plant the bug each check is
for, behind a `dstbugs` switch (see below), and show the check catches
it, and only it:

```go
//go:build dstbugs

func TestChecksCatchTheirBugs(t *testing.T) {
	dsttest.Plants(t, dsttest.Options{Seeds: 50, KeepGoing: true, Faults: dsttest.DefaultFaults()}, cluster, []dsttest.Plant{
		{Bug: "vote-twice", Checks: []string{"one vote per term"}, Why: "a node votes twice in a term"},
		{Bug: "ack-before-fsync", Checks: []string{"acknowledged writes survive"}, Seeds: 300},
	})
}
```

`go test -tags dstbugs` sweeps once with no plant, which must pass, then
once per plant with `$DSTBUG` set to it. A plant's sweep must fail, and
every failing seed must fail one of its `Checks`: the names given to
`h.Always` and `h.Final`, which every failure carries. A seed failing
any other way (another check, a deadlock, a panic) is reported: a
plant caught by the wrong check says the right one is weaker than it
looks. So are a plant whose switch the sweep never reached (the workload
can't trigger it) and one naming a check the setup doesn't register.
Name your checks for what they guarantee; a check written as a
`h.Failf` inside the workload has no name to match, so make it an
`Always` or a `Final`. A bug whose symptom is a stall fails the runner's
own liveness check (workload goroutines stuck or too slow when the
recovery phase ends, or every goroutine blocked): name it
`dsttest.WorkloadFinishes`.

## Guided exploration

Once a sweep has gone quiet, `-dst.explore=N` (or `dsttest.Explore`)
spends runs continuing rare runs instead of fresh seeds; it pays for bugs
a sweep almost never reaches. What to give it to steer by, and how to
measure it: [guided-exploration.md](guided-exploration.md).

## Measuring exploration: dstbench

Each bug a sweep finds and you fix is ground truth: a known way the code
was wrong. Keep them re-insertable, and you can measure whether a change
to the sweep, the workload or the library finds bugs more often.

1. Re-insert each fixed bug behind a `dstbugs` switch. Only a build with
   the `dstbugs` tag can turn one on; every other build compiles it to
   the constant false, so production keeps the fixed path and pays
   nothing:

   ```go
   if !dstbugs.Bug("close-without-fsync") {
       f.Sync()
   }
   ```

   `go test -tags dstbugs` with `DSTBUG=close-without-fsync` (a
   comma-separated list; read at each call, so a test can `t.Setenv` it)
   turns it on. `dstbugs.Fix(name)`, listed in `DSTFIX`, is the same
   switch for a candidate fix you are trying before it replaces the code.
   `dstbugs.Hits(name)` says how often a switch was reached in the
   process: one a workload never reaches can't matter to it.

   Re-insert the bug as it was, not a stronger version: an easier bug
   flatters the sweep. A check: with the bug re-inserted, the sweep should
   first fail at the seed that originally found it.
2. List the bugs in `dstbench.json`, each with the sweeps that should
   catch it and, optionally, a `Sometimes` marker for its precondition:

   ```json
   {"package": ".", "tags": "dstbugs", "env": "DSTBUG",
    "baseline": ["TestDSTCrashes"],
    "bugs": [{"name": "close-without-fsync", "tests": ["TestDSTCrashes"], "reached": "clean close and reopen"}]}
   ```
3. Run `go run github.com/prince776/go-dst-kit/cmd/dstbench -seeds 300`.
   It reports, per bug and sweep, the failure rate per seed (with a 95%
   interval), the seeds and CPU time to the first failure, and how often
   the precondition was reached; and runs the baseline sweeps with no bug,
   which must pass.

A bug whose precondition is reached often but which fails rarely needs
better timing or inputs, not more of the same; one never reached needs
the workload to do something new.

Use it as a floor, not a target. Mark a few bugs `"held_out": true`
(skipped unless `-held-out`) and look at them only to check a change at
the end; the measure that matters is new bugs found in code not yet
explored.

## When a seed fails

The report says which check failed and the seed's fault mix. Replay it
with `-dst.v` to get every scheduling decision, message, crash and
partition, with simulated timestamps; add `dst.Logf` calls to your code to
see your own state in the same log. The seed fails the same way every
time, so a debugger or extra logging doesn't make it go away.

The first failing seed also gets a **bundle**, named under its replay
line (`bundle: DIR`). The runner reruns that seed once with a recorder
(nothing is recorded while seeds pass) and writes, in a directory under
the temp dir (`-dst.bundle=DIR` elsewhere, `-dst.bundle=off` for none):

- `manifest.json`: the path, seed and fingerprint, the failure (the
  check, its kind, the step, the goroutine that took the failing step,
  and for a stuck run each stuck goroutine and what it waits on),
  the faults, settings, coverage, and the Go, kit and platform;
- `events.jsonl`: every logged event with its step, time, host, process
  and goroutine;
- `timeline.json`, `stacks.txt` (every goroutine when it failed, with
  what it waits on, each stack headed by its goroutine's name), and `index.html`, the timeline as a page that opens
  from disk.

The `dst` command reads it (`go install
github.com/prince776/go-dst-kit/cmd/dst@latest`):

| Command | What it does |
|---|---|
| `dst explain DIR` (`-json` for an agent) | the check that failed, the faults active around it, the goroutines involved and their last events, and the places in your code to look first |
| `dst trace DIR -host db1 -kind fault,net -around 50` | the events, filtered |
| `dst diff A B` | two bundles (a fix and no fix, two seeds of a bug): how their runs differ, then the first event where they diverge |
| `dst replay DIR` | reruns it with `go test` and checks it replays the same run (the same fingerprint) |
| `dst debug DIR -at STEP` | the `dlv` command that stops at that step |
| `dst timeline DIR` | writes the timeline page and prints its URL |

The bundle's format and the command's output are experimental in v1.

A seed is entropy, not an input: once the code or the workload changes,
the same seed explores a different run. So a pinned seed (`dsttest.RunSeed`)
only reproduces its bug until the next change, the fix included. To keep
a fixed bug fixed, write a small ordinary test of the exact scenario the
trace showed (it should fail when the fix is reverted), and keep the sweep
that found it.

## Paths and the corpus

A failing run is reported as a *path*: its seed, plus any forks
(`17/"leader elected"#2:99`: after the second `Sometimes("leader
elected")`, continue with seed 99). `-dst.path='...'` replays it; a path
without forks is just `-dst.seed`.

`go test -dst.save` saves the sweep's failing paths to
`testdata/dst/<Test>/`; commit them. `Run` replays them before every
sweep, the way `go test` runs `testdata/fuzz`. Each entry stores the run's
trace, so a replay is one of:

- **exact**: the same run as when it was saved. A failure is the same
  failure.
- **drifted**: the code changed, so the same path is now a different run
  (with the same faults and features). A drifted failure is still a real
  failure of the current code. A drifted entry that passes says nothing
  about whether its bug is fixed; `-dst.save` refreshes its trace.

So a saved path is a head start, not a regression test: when a sweep finds
a bug, also write a test that targets it (as for a parser, a plain unit
test of the function that was wrong). `-dst.corpus=false` skips the
corpus.

The trace hashes scheduling decisions and events, not the values your
code draws: a run whose schedule doesn't depend on its data can change
without its trace changing. In practice data feeds back into scheduling
(a retry, a branch that sends) and drift shows.

## Sweeps that pass for the wrong reason

A passing sweep only means something if the faults could reach the code
that matters. Each of these made a real sweep pass while bugs were there.

- **Crashes with nothing slow.** If your fakes answer instantly, a request
  takes no simulated time: crashes can only land between requests, never
  between a request's steps. Pair `host.power-loss` with latency on your
  fault points (`points.latency`, or `Options.Points` with `Slow`), so
  crashes land mid-request.
  One service passed 1,000 crash-only seeds and failed most seeds once its
  calls were slow.
- **Clients that don't behave like the real ones.** A test client that
  gives up, changes its request on a retry, or ignores a response flag the
  real client acts on makes failures that aren't bugs, and hides the ones
  that are. Write it to do what the real client does: retry the same
  request, renew credentials it's told have expired, resend after a lost
  reply.
- **A workload that skips writers.** When a sweep finds a bug in how some
  state is written (a lost update, say), find every other writer of that
  state and make the workload call them too. Fixing two writers and not
  the third passes the sweep.
- **Assertions on what the setup wrote.** A sweep runs its seeds in
  worker processes, so a setup that writes a variable of the test
  function (`runs++`, `seen = append(seen, ...)`) writes the worker's
  copy, and an assertion on it after the sweep checks the value it
  started with. Report per-run observations with `h.Note(key, value)`
  and read them from the report (`rep.Notes(key)`,
  `dsttest.NotesOf[T](rep, key)`, `dsttest.SumNotes[N](rep, key)`), or
  use `h.Count`, or check inside the run. dstlint reports such writes
  when the test reads the variable after the run, including writes a
  helper makes through a pointer the setup hands it, and setups a
  factory returns (`[setup-state]`).
- **Runs decided by what differs per process.** A worker finds its run
  by the test's full name (subtest included) and the order of its
  `Run`, `Sweep`, `Explore` and `Plants` calls. Deciding a run from an
  earlier report is fine (the worker gets the same report), but not
  from a map's order, the time, randomness or the environment. A
  subtest per map entry is fine: each subtest counts its calls on its
  own. dstlint reports a run inside a range over a map
  (`[run-order]`); the rest fails loudly, the worker saying which run
  differed (`[worker-same-path]`, `[worker-same-call]`).
- **Coverage you didn't check.** `h.Sometimes` the things that must happen
  (a payment credited, a token redeemed, a crash mid-request) and
  `h.Expect` them, so a workload that quietly stops doing them fails.
- **Inputs that change per process.** Anything the simulation uses that
  varies from one process to the next breaks replay across processes, and
  the determinism check can't see it (it reruns a seed in the same
  process). Keys generated at test start are the usual culprit: crypto
  that rejection-samples from `dst.CryptoReader` takes a key-dependent
  number of bytes from the World's stream, shifting every later draw. Load
  fixed test keys from testdata.
- **Dates.** Each seed draws when its clocks start (`Swarm.Start`): in
  half the seeds a random instant in 2030; in the other half just before a
  midnight, the first of a month or the new year 2031, close enough that
  the boundary falls inside the run. Machine clocks are up to
  `Clock.MaxOffset` apart. So a sweep covers both ordinary days and the
  boundaries code that buckets by day, month or year gets wrong.
  `Options.Start` pins one start for every seed (a test of a date-specific
  behaviour, say).

## Reading many failures

With `Options.KeepGoing`, a sweep reports every failing seed. Group them
by which guarantee failed, and by direction where there is one (credited
more or less than paid, charged more or less than delivered): each group
is usually one bug, and its first seed is the one to trace. Replay it with
`-dst.v` and enough `dst.Logf` in your fakes (the writes to the state the
check is about) to see the interleaving.
