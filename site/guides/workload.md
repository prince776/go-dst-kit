# Designing the workload

The **workload** is the code in your test that plays the system's
clients. A simulation finds bugs only in what the workload makes the
system do. The [tutorial](/tutorial/1-a-store-on-a-host) builds one test
step by step. This page gives the advice behind it, using a test of a
three-node key-value service as the example:

<<< @/snippets/writing/writing_test.go#test

## Where each piece lives

The setup function (the function you pass to `dsttest.Run`) runs once
per seed. Seeds run in parallel, in worker processes by default. Create
everything a run uses inside the setup function, because anything
outside it is shared between seeds.

- **Servers go on hosts.** `h.Host(name, start)` runs `start` as the
  host's main function, and runs it again after every restart, on what
  the disk kept. Keep a pointer to the current incarnation, as
  `servers[name]` does above. `h.Process` adds a process that can die on
  its own.
- **Clients are the workload.** `h.Go` starts them on the test's own
  host, which never fails. A client goroutine that is still blocked at
  the end of the run fails the seed as stuck, and so does any goroutine
  it started. The report says what each one was waiting on. A loop
  meant to run forever, such as a background poller, should be started
  with `h.World().Go` instead.
- **Fakes and the model go outside every host,** in the setup function,
  so they survive every crash ([Faking the services you
  call](/guides/fakes)).

## What the clients should do

- **Do what real clients do.** Retry the same request after an error
  or a timeout, expect the same answer to a resent request, and renew
  an expired credential. A workload that does less misses bugs, and one
  that does more reports bugs that can't happen.
- **Call every writer of shared state, often.** Lost updates and double
  counting need two writers active at the same time.
- **Run several clients per identity,** like one user on two devices,
  to get past a per-user lock or cache.
- **Cover every kind of answer.** For example:
  - not found, refused, or quota exceeded;
  - sizes near chunk and page boundaries;
  - misuse that a real client can send, such as a replayed request or a
    stale version, checked to be refused.
- **Draw data from `w.Rand()`,** so that seeds vary the data too.
- **Keep going for the whole fault phase.** Repetition is what reaches
  a crash during recovery from an earlier crash.

Clients also record what each of them was told. They record what they
send *before* sending it, because a request whose reply was lost may
still take effect. To check linearizability, `check.History` records
each call and its outcome on the World's clock. The client code in the
test looks like this:

<<< @/snippets/writing/writing_test.go#record

The `Abandon` case matters most. It tells the checker that a write
which timed out may still take effect later. [Checks that mean
something](/guides/checks) covers the rest of the model.

### A consensus library: put a service on it

To check a replicated log (Raft, Paxos) for linearizability, build a
small key-value service on it in the test, as an application would, and
record its clients' history:

- **The state machine** applies commands `{ID, Key, Value, Get}` to a
  map. A client's retry can be appended to the log again, so a command
  whose ID was already applied is answered from its first application,
  as Raft's client sessions do. A retry then can't show up as a write
  applied twice. The state machine also checks the log with `h.Always`:
  each index is applied once, in increasing order.
- **Writes** go through the log and wait for the result.
- **Reads** also go through the log, or use ReadIndex (Raft paper §6.4).
  With ReadIndex, the leader first commits an entry of its current term
  (a barrier), once per term. Then, for each read, it takes the commit
  index, confirms its leadership with a quorum, waits until the state
  machine has applied that far, and reads locally. Record both read
  paths, because ReadIndex is where stale reads hide.
- **Outcomes:**
  - An operation that never entered the log (the node was not the
    leader, or the enqueue timed out) is `Fail`.
  - A read with no answer is `Fail` too, since it changed nothing. This
    spares the checker an operation it would have to try at every
    point.
  - A write with no answer is `Abandon`.

Next to the history, keep the checks that don't need one: acknowledged
writes survive, every member applied the same sequence, and every member
catches up once faults stop. To prove the linearizability check, plant
a bug in a read path, such as a ReadIndex that skips the barrier commit.
A stale read like that breaks no other check, so only the history shows
it. (The examples in this repository don't include such a plant.)

## How long a run lasts

Each seed runs in three parts:

1. A fault phase (`FaultPhase`, 10 simulated seconds by default).
2. A recovery phase (`RecoveryPhase`, 10 seconds by default), with every
   host up and no faults.
3. The final checks.

Liveness bugs show in the recovery phase. A workload goroutine that is
still running at the end of it gets one more phase. If it finishes
then, the run reports it as **slow**, which means the phase is too
short. If it doesn't finish, the run reports it as **stuck**, which
points to a deadlock, a leak or lost liveness. A workload that does a
fixed amount of work should stop starting operations when the faults
end:

<<< @/snippets/writing/writing_test.go#phase

Keep each seed a few simulated seconds long, so that failures replay
fast. Coverage comes from the number of seeds (hundreds on each push,
thousands at night), and the runner varies the faults per seed, from one
crash to many. Some windows are too narrow for random crashes to hit,
such as the moment between copying a file and deleting its source. For
those, add a [`dst.Buggify`](/guides/buggify) or a fault point.

## Faults: start with none

`Options.Faults` is empty by default. Find the concurrency bugs first,
with exact checks. Then add power loss and its effects on the disk
(`fault.With(faults.HostPowerLoss()).Enable(faults.PowerLossEffects()...)`),
and then the other faults. Relax a check only where the system's
contract allows it. `dsttest.DefaultFaults()` is a broad mix that a
typical system should survive, and [the fault
model](/reference/fault-model) lists what it leaves out.

## Leaving parts out: features

`h.Feature(name)` returns true in half the seeds. Use it to leave out an
action, a pace or a type of client, so that the rest of the workload
runs more often. Some bugs show only without a behaviour that crowds
them out. In a queue, for example, consumers that lag can hide one bug
and expose another.

`Options.Features` pins features. `{"*": true}` turns them all on, and
`{"*": false, "x": true}` turns them all off except `x`. A failing
seed's report lists its features, and `dstbench` shows the features
that change a bug's rate threefold either way.

Features make easy bugs rarer in exchange for making hard ones more
common, so keep one sweep of the original workload as a baseline. Don't
put a rare trigger behind a feature: a bug that needs two features gets
only a quarter of the seeds.

## Sweeps that pass for the wrong reason

Each of these lets a sweep pass while a bug is present:

- **Crashes with nothing slow.** With instant fakes, crashes land only
  between requests. Pair `host.power-loss` with `points.latency`, so
  that crashes also land while a request is in flight.
- **A workload that skips some writers.** A fix that covers two of
  three writers then passes.
- **Coverage nobody checked.** Declare what must happen, such as a
  payment credited or a crash in the middle of a request, with
  `h.Sometimes`, and call the function it returns where it happens. The
  sweep then fails if no seed got there. `h.Mark` only counts, so a
  marker nobody reached fails nothing.
- **Every operation fails, and the test ignores it.** A request that is
  always refused, for example because a fixture is invalid, leaves the
  checks nothing to look at. Require one success with `h.Sometimes`.
- **Faults that never fire.** With `-v`, a passing sweep lists the
  enabled faults that fired in no seed, and says so when nothing is
  required to happen. `h.Sometimes("fault: disk.errors.fsync")` turns
  one into a requirement.
- **Assertions on variables the setup function writes.** Seeds run in
  worker processes, so `runs++` on a variable of the test function
  changes only the worker's copy. Use `h.Note(key, value)` and read the
  report (`dsttest.NotesOf`, `dsttest.SumNotes`).
- **Sweeps started in a map's order.** A worker finds its sweep by the
  test's name and the order of its `Run`, `Sweep`, `Explore` and
  `Plants` calls, and gets the reports of the earlier calls. Asserting
  between sweeps is fine. Don't order or choose the calls by anything
  that differs between processes, such as a map's order, the time or
  randomness.
- **Inputs that change per process.** Keys generated when the test
  starts, or crypto code that draws a key-dependent number of random
  bytes, break replay. Load fixed keys from `testdata`.
- **Dates.** Half the seeds start at a random instant in 2030, and half
  start just before the end of a day, a month or a year.
  `Options.Start` pins the start time.

Next: [Checks that mean something](/guides/checks).
