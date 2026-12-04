# Designing the workload

A simulation finds bugs only in what the workload makes the system do.
The [tutorial](/tutorial/1-a-store-on-a-host) builds one test; this is
the advice behind it, for a three-node key-value service:

<<< @/snippets/writing/writing_test.go#test

## Where each piece lives

The setup function runs once per seed, and seeds run in parallel (in
worker processes, by default). Create everything a run uses inside it;
anything outside is shared between seeds.

- **Servers go on hosts.** `h.Host(name, start)` runs `start` as the
  host's `main`, again after every restart, on what the disk kept. Hold
  the current incarnation, as `servers[name]` does. `h.Process` adds a
  process that can die on its own.
- **Clients are the workload.** `h.Go` starts them on the test's own
  host, which never fails. One still blocked at the end of the run fails
  the seed as stuck, with what it waits on, and so does any goroutine it
  started. A loop meant to run forever (a background poller) goes on
  `h.World().Go` instead.
- **Fakes and the model go outside every host,** in the setup function,
  so they survive every crash ([Faking the services you
  call](/guides/fakes)).

## What the clients should do

- **Do what real clients do:** retry the same request after an error or
  timeout, expect the same answer to a resend, renew an expired
  credential. Doing less misses bugs; doing more reports false ones.
- **Call every writer of shared state,** often. Lost updates and double
  counting need two writers in the same window.
- **Run several clients per identity,** like one user on two devices,
  to slip past a per-user lock or cache.
- **Cover every kind of answer:** not found, refused, quota exceeded;
  sizes near chunk and page boundaries; misuse a real client can send (a
  replay, a stale version), checked to be refused.
- **Draw data from `w.Rand()`,** so seeds vary the data too.
- **Keep going for the whole fault phase.** Repetition reaches a crash
  during recovery from a crash.

Clients also record what each was told, and what it sent *before*
sending it, since a request with a lost reply may still take effect.
For linearizability, `check.History` records each call and outcome on
the World's clock:

<<< @/snippets/writing/writing_test.go#record

The `Abandon` case matters most: the checker lets a timed-out write
take effect later. [Checks that mean something](/guides/checks) covers
the rest of the model.

### A consensus library: put a service on it

To check a replicated log (Raft, Paxos) for linearizability, put a small
key-value service on it, as an application would, and record its
clients' history:

- **The state machine** applies commands `{ID, Key, Value, Get}` to a
  map. A command whose ID it has already applied (a client's retry,
  appended to the log again) is answered from its first application, as
  Raft's client sessions do, so a retry can't show as a write applied
  twice. It also checks the log: each index once, in increasing order
  (`h.Always`).
- **Writes** go through the log and wait for the result.
- **Reads** go through the log too, or by ReadIndex (Raft paper §6.4):
  once per term, commit an entry of that term (a barrier); then, per read, take the
  commit index, confirm leadership with a quorum, wait until the state
  machine has applied that far, and read locally. Record both read
  paths: ReadIndex is where stale reads hide.
- **Outcomes:** an operation that never entered the log (not the
  leader, an enqueue timeout) is `Fail`; a read with no answer is `Fail`
  too, since it changed nothing, which spares the checker an operation
  it would have to try at every point; a write with no answer is
  `Abandon`.

Beside the history, keep the checks that don't need one: acknowledged
writes survive, every member applied the same sequence, every member
catches up once faults stop. Plant a ReadIndex without the commit for
the linearizability check alone: the other checks don't see it.

## How long a run lasts

Each seed runs a fault phase (`FaultPhase`, default 10 simulated
seconds), a recovery phase (`RecoveryPhase`, default 10 seconds) with
every host up and no faults, then the final checks.

Liveness bugs show in recovery. A workload goroutine still running at
its end gets one more phase: **slow** if it finishes then (the phase is
too short), **stuck** if not (a deadlock, a leak, lost liveness). A
fixed amount of work should stop starting operations when faults end:

<<< @/snippets/writing/writing_test.go#phase

Keep seeds a few simulated seconds long so failures replay fast.
Coverage comes from seeds (hundreds per push, thousands at night), and
the runner varies the faults per seed, from one crash to many. For a
window too narrow for random crashes, such as between copying a file and
deleting its source, add a `dst.Buggify` or fault point.

## Faults: start with none

`Options.Faults` defaults to none: find concurrency bugs first, with
exact checks. Then add power loss and disk crash behaviour
(`fault.Enable("host.power-loss").Enable(faults.PowerLossEffects()...)`), then the
rest, relaxing checks only where the contract does.
`dsttest.DefaultFaults()` is a broad mix a typical system should
survive; [the fault model](/reference/fault-model) lists what it leaves
out.

## Leaving parts out: features

`h.Feature(name)` is on in half the seeds. Use it to drop an action, a
pace or a client type; the rest then run more often. Some bugs show only
without a behaviour that crowds them out: on go-diskqueue, lagging
consumers hide one bug and expose another.

`Options.Features` pins features: `{"*": true}` pins them all on,
`{"*": false, "x": true}` all off but x. A failing seed's report lists
its features, and `dstbench` shows features that change a bug's rate
threefold either way. Keep one
sweep of the original workload as a floor, since features trade the
easy bugs' rate for the hard ones'. Don't put a rare trigger behind a
feature: a bug needing two gets a quarter of the seeds.

## Sweeps that pass for the wrong reason

Each of these passed a real sweep with bugs in:

- **Crashes with nothing slow.** Instant fakes let crashes land only
  between requests. Pair `host.power-loss` with `points.latency`: one
  service passed 1,000 crash-only seeds and failed most once calls were
  slow.
- **A workload that skips writers.** A fix to two of three writers
  passes.
- **Coverage nobody checked.** `h.Sometimes` what must happen (a payment
  credited, a crash mid-request) and `h.Expect` it.
- **Assertions on what the setup wrote.** Seeds run in workers, so
  `runs++` on a test-function variable changes the worker's copy. Use
  `h.Note(key, value)` and read the report (`dsttest.NotesOf`,
  `dsttest.SumNotes`).
- **Runs in a map's order.** A worker finds its sweep by test name and
  the order of `Run`, `Sweep`, `Explore` and `Plants` calls, and gets
  the earlier calls' reports, so asserting between sweeps is fine.
  Don't order or choose the calls by what differs per process: a map's
  order, the time, randomness.
- **Inputs that change per process.** Keys generated at test start, or
  crypto drawing a key-dependent number of random bytes, break replay.
  Load fixed keys from testdata.
- **Dates.** Half the seeds start at a random instant in 2030, half just
  before a midnight, month or year end. `Options.Start` pins the start.

Next: [Checks that mean something](/guides/checks).
