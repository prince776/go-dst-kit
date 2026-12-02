# Designing the workload

You need this when you're writing the simulation test for a real
system: which hosts, which clients, how long each run lasts, and what
the clients do. The [tutorial](/tutorial/1-a-store-on-a-host) builds one
test step by step; this page is the design advice behind it.

The simulation explores timing: interleavings, crashes, lost replies. It
can only find bugs in what the workload makes the system do, so most of
a sweep's power comes from the workload. Here is the shape of a test of
a three-node key-value service:

<<< @/snippets/writing/writing_test.go#test

## Where each piece lives

The setup function runs once per seed, and seeds run in parallel (in
worker processes, by default), so everything a run uses is created
inside it. A variable declared outside would be shared between seeds.
Inside, each piece goes where it lives in production:

- **Your servers go on hosts.** `h.Host(name, start)` boots a host whose
  `start` is the server's `main`; it runs again after every restart, on
  what the disk kept. Anything that holds a handle to a server must use
  the current incarnation's, which is why the test above keeps
  `servers[name]` up to date. `h.Process` adds a second process to a
  host, which can die apart from the main one.
- **Your clients are the workload.** `h.Go` starts a goroutine on the
  test's own host, which never fails. Every workload goroutine must
  return by the end of the run; one still blocked fails the seed as
  stuck, with what it waits on.
- **Services you don't run, and the model, go outside every host.** A
  fake object store or payments API, and the record of what the system
  promised, are created in the setup function, so they survive every
  crash. See [Faking the services you call](/guides/fakes).

## What the clients should do

The workload's clients should behave like the real ones, as often and
as variously as a run allows:

- **Do what real clients do.** Retry the same request (same id, same
  body) after an error or a timeout. Resend after a lost reply and
  expect the same answer. Renew a credential the server says has
  expired. A client that does less misses bugs; one that does things no
  real client does reports bugs that aren't there.
- **Call every writer of shared state.** List what writes each record
  (an account, a balance, a document) and call all of them, often. Lost
  updates and double counting need two writers in the same window.
- **Several clients per identity.** One user on two devices sends
  concurrent requests that a per-user lock or cache may not cover.
- **Every kind of answer.** Not only success: the outcomes the code
  branches on (not found, refused, quota exceeded), inputs near limits
  (sizes near chunk and page boundaries), and misuse a real client can
  send (a replayed request, a stale version), checked to be refused.
- **Draw data from the World.** Sizes, keys and ratios from `w.Rand()`,
  so seeds vary the data, not only the timing.
- **Keep going for the whole fault phase.** Repeated operations reach
  states one never does: a merge over an earlier merge's output, a crash
  during recovery from a crash.

The clients also keep the test's record of what the system promised:
what each was told, and what it sent *before* it sent it, because a
request whose reply was lost may still have taken effect. For
linearizability, `check.History` records each operation's call and
outcome on the World's clock:

<<< @/snippets/writing/writing_test.go#record

The third case matters most: a timed-out write may still happen later,
and the checker allows exactly that. [Checks that mean
something](/guides/checks) covers the rest of the model.

## How long a run lasts

Each seed runs a fault phase (`FaultPhase`, default 10 seconds of
simulated time), then a recovery phase (`RecoveryPhase`, default 10
seconds) with every host up and no faults, then the final checks. A
correct system makes progress in recovery, which is where liveness bugs
show: a workload goroutine still running when recovery ends gets one
more recovery phase, and is reported **slow** if it finishes then (the
phase is too short) or **stuck** if it doesn't (a deadlock, a leak, lost
liveness). A workload with a fixed amount of work should stop starting
operations once the faults are over:

<<< @/snippets/writing/writing_test.go#phase

Keep each seed short: a few seconds of simulated time, so failures
replay and debug fast. Coverage comes from seeds, hundreds on every push
and many thousands at night, not from long runs. The runner already
varies the faults per seed, some seeds with one crash and some with
many. For a window too narrow for random crashes to hit (between copying
a file and deleting its source), put a `dst.Buggify` or fault point
there.

## Faults: start with none

`Options.Faults` defaults to no faults. Start there: the scenario runs
across hundreds of interleavings with exact checks, and concurrency bugs
come first. Then turn on power loss and the disk's crash behaviour
(`fault.Enable("host.power-loss").Enable(faults.Disk()...)`), then the
rest, relaxing the checks only where the system's contract does.
`dsttest.DefaultFaults()` is a broad mix a typical system should
survive; [the fault model](/reference/fault-model) lists the faults it
leaves out.

## Leaving parts out: features

`h.Feature(name)` is on in half the seeds. Use it to drop whole parts of
the workload, such as an action, a pace or a second client type. A seed
without some actions does the others more often, and some bugs show only
when a behaviour that crowds them out is absent: on go-diskqueue,
consumers that lag hide one bug entirely and expose another.
`Options.Features` pins features, and `{"*": true}` pins them all: keep
one sweep of the fixed, original workload as a floor, since features
trade the easy bugs' rate for the hard ones'. Don't make a feature of a
rare trigger: a bug needing two such features is left for a quarter of
the seeds.

## Sweeps that pass for the wrong reason

A pass means something only if the faults could reach the code that
matters. Each of these made a real sweep pass with bugs in:

- **Crashes with nothing slow.** If fakes answer instantly, a request
  takes no simulated time, and crashes land only between requests. Pair
  `host.power-loss` with `points.latency` so crashes land mid-request:
  one service passed 1,000 crash-only seeds and failed most seeds once
  its calls were slow.
- **A workload that skips writers.** Fixing two writers of some state
  and not the third passes the sweep.
- **Coverage nobody checked.** `h.Sometimes` the things that must happen
  (a payment credited, a crash mid-request) and `h.Expect` them, so a
  workload that quietly stops doing them fails.
- **Assertions on what the setup wrote.** Seeds run in worker processes,
  so a setup that writes a variable of the test function (`runs++`)
  writes the worker's copy, and the test function never sees it. Report
  per-run observations with `h.Note(key, value)` and read them from the
  report (`dsttest.NotesOf`, `dsttest.SumNotes`).
- **Runs that depend on earlier runs.** A worker finds its sweep by the
  test's name and the order of its `Run`, `Sweep` and `Explore` calls.
  Make every call first, unconditionally and in a fixed order, then
  assert on the reports.
- **Inputs that change per process.** Keys generated at test start, or
  crypto that draws a key-dependent number of random bytes, break replay
  across processes. Load fixed test keys from testdata.
- **Dates.** Each seed draws when its clocks start: in half the seeds a
  random instant in 2030, in the other half just before a midnight, a
  month or a new year, so day and month boundaries fall inside runs.
  `Options.Start` pins one start when a test needs it.

Next: [Checks that mean something](/guides/checks).
