# The fault model

::: info
This is the precise contract: what the simulator can do to your code, and what it promises not to do. For the ideas behind it, read [the simulated disk](/internals/disk), [the simulated network](/internals/network) and [faults and the swarm](/internals/faults) first.
:::

What the simulator can do to your code, and what it promises not to do.
A fault the model allows is one real systems can produce. A test that
fails under it is a real bug, not a simulator artifact. Each rule here is
a law in the package that implements it, with a test.

## Scheduling (`dst`, `internal/sched`)

- Every simulated goroutine is a real goroutine, but only one runs at a
  time. Each World operation (channel op, lock, sleep, I/O, `Select`) is a
  point where the scheduler may switch to another runnable goroutine,
  chosen by the seed. That includes `Lock` and `RLock`, so races between
  separate critical sections are explored, and every operation of dst's
  typed atomics (`dst.Int64`, `dst.Pointer[T]`, ...), so lock-free races
  between them are too; one that finds no other goroutine runnable takes
  no step. Plain memory and `sync/atomic` accesses between World
  operations are not interleaved, and `-race` can't
  find those races: the hand-off between goroutines orders every step
  before the next, so the race detector sees no two simulated goroutines
  run concurrently. Run the code's ordinary tests, in the real World,
  under `-race` for data races. A loop that waits on a sync/atomic must call `w.Yield()`
  (runtime.Gosched in the real World): it returns once another goroutine
  has taken a step or time has advanced, so the goroutine waited for runs
  and its timers fire, and a spin no one can end is reported as a
  deadlock. A loop on a dst atomic needs no Yield: after 4 reads of it
  with nothing else happening the goroutine waits the same way, and a
  spin no one can end fails the run as a livelock.
- Half the seeds choose uniformly among runnable goroutines; the other
  half use PCT (probabilistic concurrency testing): random priorities,
  the highest runnable goroutine runs, and at 0 to 2 random steps the
  running one drops to the bottom. PCT reaches orderings where one
  goroutine is starved for a long stretch, which uniform choice almost
  never does. A goroutine picked 100 times in a row while others wait is
  demoted, so a polling loop can't starve the one it waits for.
- Channels, `select`, locks, wait groups and contexts behave as Go
  specifies. The channel and select model is checked against a
  brute-force enumeration of Go's semantics, in both directions: every
  outcome the simulator produces is legal, and every legal outcome is
  produced by some seed.
- Time is virtual. One true timeline drives the simulation and advances
  only when no goroutine can run, straight to the next timer. Each machine
  reads its own clock: an offset from true time plus a drift in rate
  (`Options.Clock`, default up to 10ms and 100ppm, a quarter of the draws
  at the bounds), kept across restarts. Its `Now`, sleeps, timers,
  context deadlines and connection deadlines all follow that clock;
  network latency and disk speed are in true time. Invariants, and the
  test machine, use true time.
- Wall-clock steps are opt-in faults (neither is in `DefaultFaults()`):
  `clock.step` steps a running host's wall clock, forward or back (an
  NTP step), and `clock.boot-step` steps it as the host boots, mostly
  forward, before its code runs (NTP's first sync, a VM restored from a
  snapshot). A step moves `w.Now` only. Timers, sleeps, context and
  connection deadlines, `w.Since` and `w.Until` stay on the machine's
  local clock, as Go's monotonic reading does. So does a deadline built
  as `w.Now().Add(d)`: each `w.Now` time carries its era, in its
  Location (named "UTC", offset 0). A time without its era is measured
  on the wall clock, as Go does for a time without a monotonic reading:
  one from `t.UTC()` or `t.In`, a parsed or stored time, or another
  machine's.

  Which fault reaches which bug depends on the bug's precondition. A
  restarted node that trusts a wall-clock expiry it persisted before
  the crash needs the step between that write and its boot, so only
  `clock.boot-step` reaches it: in the coordination example's plant,
  `clock.step` caught 0 of 1000 seeds. A server that compares the wall
  clock with an expiry while it runs is reached by `clock.step`.

  **The false positive.** Two `w.Now()` values compared with `Sub`,
  `Before`, `After`, `Compare` or `Equal` see a step, where production's
  monotonic readings wouldn't. Such code passes in production and fails
  under clock steps. The same holds for `w.Now()` values kept in your
  own fields or types and compared later, as in `until :=
  w.Now().Add(lease)`, then `w.Now().Before(until)`. Measure elapsed
  and remaining time with `w.Since` and `w.Until`, which stay
  monotonic. `dstlint` reports such a comparison when one operand is a
  World's `Now` (the call, `Now().Add(d)`, or a local only ever set from
  one) and the other may carry a monotonic reading.

  It can't see a comparison made through an interface, or one between
  two stored values. An app-level clock such as `type Clock interface{ Mono()
  time.Time; Wall() time.Time }`, implemented in production by `w.Now()`
  for both, is the common case. In a test, give that clock an adapter
  that takes Mono through `w.Since` and Wall from `w.Now()`:

  <<< @/snippets/faultmodel/clock.go#testclock

  Mono then follows the local clock across steps, as in production.
  Wall steps, so the faults reach exactly the code that reads it. With
  production's clock (both from `w.Now()`), the correct coordination
  example failed 2 of 300 seeds under `clock.step`.

- Reported as failures: every goroutine blocked (deadlock); workload
  goroutines, or goroutines they started, never finishing (deadlock, leak,
  or lost liveness); a panic in any goroutine (with your stack); a
  goroutine blocked outside the World for 10s of wall time (watchdog),
  or for `StallWarn` (250ms) under `StrictEscapes`; a goroutine started
  outside the World calling `Done`, `Err` or `Deadline` on a simulated
  context; a dead process's file, socket or listener used; a
  run exceeding its step or time limit; a World operation from a goroutine
  the World didn't start, or from an `Always` invariant (checked on every
  World operation on amd64 and arm64, where reading the goroutine's
  identity costs a few nanoseconds; on every 256th elsewhere).
- Reported as warnings (the run passes; `Report.Escapes`, logged once per
  site): a goroutine blocked outside the World for `StallWarn`, with what
  it waits in and where (an escape: `-dst.strict` fails it); one busy
  computing for `BusyAfter` (a slow step: never a failure, since it
  depends on the machine's speed).

- `w.GOMAXPROCS()` and `w.NumCPU()` report the seed's draw: GOMAXPROCS
  1, 2, 4 or 8, NumCPU the same or twice it, on every machine (in the
  seed's swarm line). Only what code computes from them is explored
  (shard counts, pool sizes); goroutines still run one at a time.

## Hosts and processes (`internal/simworld`)

- A host (`h.Host`) has a clock, disks,
  named devices and a network address, and runs processes: its main one
  and any added with `h.Process(host, name, start)` ("db1/sidecar").
  They share the clock, disks and address, and talk over loopback, which
  no link fault cuts. They fail apart: a kill or a termination ends one
  process (its disks release its files and locks, its sockets close as
  the kernel closes them), `process.pause` freezes one, while a power
  loss ends them all and `host.pause` freezes them all. For `MaxDown`
  a host is down when its main process isn't running, or the host is
  frozen or lost.
- Named devices (`dsttest.Device(name, mk)`, reached with
  `dst.Device[T](w, name)`, in production `realworld.Options.Devices`)
  are a host's: an HSM, a second disk (`Mount` with `Named`), a sensor. Each hears
  of power losses, process deaths and power-ons (package `sim`), and a
  fault can target one by name (`fault.Devices[T]("hsm-a")`).
- A wrapper of a disk or device that has an `Unwrap` keeps what it wraps
  can do: `dst.As` finds a capability through it, for the dst helpers
  (`LockFile`, `Fdatasync`, `Preallocate`, `FreeSpace`, `MmapRead`) and
  the faults (`disk.full`, `disk.stall`, `disk.corrupt`).
- Below, "machine" means a host with its main process.
- **Crash** stops every goroutine on the machine at once, wherever it is.
  Deferred functions don't run (as with `kill -9` or power loss). Its
  timers and tickers never fire again, and its open connections go
  silent.
- **At the end of the run** every goroutine that hasn't returned, a
  crashed machine's included, stays parked for good: it never runs
  again, and none of its deferred functions run, as with a killed
  process. Its memory is reclaimed only when the test process ends
  (`sched.Parked` counts such goroutines, for a runner's worker budget).
- **Kill** (`process.kill`, `Host.Kill`) is a crash of the process
  alone (kill -9, a panic, the OOM killer): its goroutines stop the same
  way, but the host stays up, so the disk keeps everything written,
  synced or not, and a later power loss may still lose what wasn't
  synced. `host.crash` is the two mixed on one schedule: each turn a kill
  or a power loss, by a share drawn per run (a quarter of runs all kills,
  a quarter none). Enable it rather than both `process.kill` and
  `host.power-loss`, which run two schedules and take machines down
  twice as often. On the network the host
  stays up and its kernel closes the process's sockets: peers read what
  it had sent, then EOF, at once; their next write is reset; dials to its
  ports are refused until it listens again. (A power loss stays silent.)
- **Termination** (`process.terminate`, opt-in) is a graceful stop: a
  rolling deploy, a scale-in, `systemctl stop`. The process is sent
  SIGTERM, which code sees through `dst.NotifyContext(w, ctx,
  syscall.SIGTERM)` (in the real World, `signal.NotifyContext`). It has
  a grace period, fixed per run between 100ms and 5s. It exits when its
  last goroutine returns, or is killed when the grace period ends,
  whichever comes first, and goes down as after a kill. A process with
  no SIGTERM registration dies at once, as a Go process does. It
  restarts a downtime after the grace period. While it terminates, it
  counts as down for `MaxDown`.

  Termination reaches the shutdown path, which kills and power loss
  never run: a consumer committing its batch on SIGTERM before
  processing it (`examples/consumer`) passes 300 seeds of `host.crash`
  and is caught by `process.terminate`.
- **Restart** runs the machine's start function again on what its disk
  kept. It's a new incarnation: nothing in memory survives, and it has a
  new pid (`w.Getpid`) and its host's starting environment again
  (`w.Getenv`, set with `dsttest.Env`).
- **Exit.** A start function is an init, not `main`: a process doesn't
  end when it returns, only by `w.Exit(code)` (`os.Exit`'s substitute),
  a kill or a power loss. `w.Exit` ends the process as a kill does (no
  deferred function runs), and its supervisor restarts it after a
  downtime; the code is logged, counted (markers "process exited (code
  0)" and "process exited (non-zero code)") and `Process.LastExit`'s. An
  exit from the test's own goroutines fails the run.
- **Mass restarts** (`host.mass-restart`) take most machines down at
  once, now and then: in two thirds of the seeds, every 2 to 8s on
  average, each taking half to all of the machines that may crash (a
  quarter of those seeds all of them), within a window from an instant (a
  power event: a quarter of the seeds) up to 10s (a fast rolling deploy),
  each machine back after its own downtime (10ms to 3s on average). An
  event is kills or power loss, kills in a share of events drawn per run
  as `host.crash`'s (`Set` a `fault.Level` to fix it). Ordinary
  crashes pick as though the machines a mass restart took were up, so
  turning mass restarts on moves no ordinary crash; the draws come from
  streams of their own. That covers when crashes and partitions happen
  and which machine a crash takes, not the other classes' picks: pauses
  (and slow machines' stalls) pick among the machines that are up, so a
  mass restart changes which machine a pause takes, as ordinary crashes
  already do. It isn't in `DefaultFaults()`. A machine already down when its turn comes counts as taken.
- A machine can also lose power inside an I/O call (below). During the
  fault phase it is restarted after a downtime drawn like a crash's, as
  a supervisor would; it used to stay down until the phase ended.
- **Pause** stops a machine without crashing it, like SIGSTOP, a long GC
  pause or a VM stall: its goroutines don't run, so its sleeps and timers
  return late, while its clock keeps going and data sent to it waits in
  its socket buffers. On resume it carries on as if nothing happened,
  except that time has jumped. Pause lengths are drawn per seed from 10ms
  to 2s.

## Disk (`device/simdisk`)

Live operations behave exactly like `os` (the same contract suite runs
against both). What survives a crash is anything POSIX and real
journaling filesystems allow, chosen by the seed:

- File data is durable only after the file's `Sync`. A file opened with
  `O_SYNC` or `O_DSYNC` syncs after every write: once the write returns
  it is durable, and a power loss can land inside it. If that sync fails,
  the write fails with EIO, though its bytes are in the file and the
  offset moved past them (as on Linux), and they are lost for good as
  below.
- Directory changes (create, mkdir, link, rename, remove) form one ordered
  journal: a crash keeps a prefix of the unsynced ones, and `Sync` on a
  directory (`dst.SyncDir`) makes it durable up to that directory's last
  change. A rename is atomic: the old file or the new, never neither.
  A hard link (`dst.Link`) is a second name for the same data, made
  durable like a create.
- On a harsh disk, in half the seeds with disk faults
  (`disk.dirs-unordered`, on unordered disks only), directory
  changes are not one journal: a crash keeps each unsynced change on its
  own, but per name the survivors are a prefix of its changes, a rename
  survives on both names or neither, and a directory `Sync` makes only
  that directory's changes durable (with the earlier changes to the
  names they touch). A file whose name is dropped is gone with its data,
  even if the data was synced. This is harsher than a filesystem with a
  metadata journal, which commits directory changes in order; it is what
  one without a journal (ext2, ext4 with its journal off) may leave, and
  code that is safe here doesn't depend on the journal's ordering.
- Per seed, one of two modes:
  - **harsh** (like ext4 `data=writeback`, XFS): each file's unsynced writes
    survive independently of other files', and a file's `Sync` covers only
    its own data;
  - **ordered** (like ext4's default `data=ordered`): writes reach the disk
    in issue order, and any `Sync` commits everything before it.
- The first lost write of a file may survive in part (torn).
- In either mode, a crash may instead write a file's unsynced data back
  out of order, page by page (4KB): each page the lost writes touched
  holds either its last written content or what was durable, and the
  file's size is either the durable one or the last written one. So a
  file can end in zeros past what reached the disk, and a page that
  didn't reach it shows the file's older content (in a reused or
  recycled file, the old records). Files with an unsynced truncate keep
  the prefix rule. Two thirds of the seeds with disk faults draw a chance
  per crash and file (`disk.holes`).
- Power can fail inside a `Write`, `Sync` or directory operation.
- A machine can have **several disks** (`dsttest.Mount("wal")`), like a
  server with its WAL on a disk of its own: every name at or under the
  directory is on that disk, which has the machine's fault settings but
  its own random streams, so it loses, tears, fills and stalls on its
  own. A crash or kill reaches every disk. A rename or link between disks
  fails with EXDEV, and removing or renaming a mount point with EBUSY, as
  on Linux.
- With gray failure on (`faults.Gray()`), half the seeds have **stalling
  disks**: a share of the machines (all of them in a third of those
  seeds) has a disk that now and then stops answering, every quarter to
  whole fault phase on average, for up to the fault phase (at most 30s;
  log-uniform from a tenth of that, at most 100ms). Every operation that reaches
  it (open, read, write, sync, directory operations) blocks until the
  stall ends, then goes on as usual. A power loss ends a stall, a kill
  doesn't, and every stall ends by the end of the fault phase. This is
  the failure disk-stall detectors and WAL failover exist for. Mild seeds
  don't turn stalls off (they come from a stream of their own).
- Files opened before a crash return `ESTALE`.
- After a kill, nothing is lost: the page cache survives, so every
  completed write and directory change is still visible, and still
  unsynced.
- Advisory locks (`dst.LockFile`) are exclusive, even within one process,
  and a crash or a kill releases them, as the death of the process
  holding a `flock(2)` does.
- `ReadDir` on an open directory returns entries in a seeded order, like
  real filesystems; `FS.ReadDir` sorts, like `os.ReadDir`.

Disk errors (`disk.full` and the `disk.errors` family), as Linux reports them:

- **A full disk stays full.** At a time drawn per seed a machine's disk
  fills: from then until the faults stop it holds no more bytes than it
  did. A write that doesn't fit writes what does and fails with ENOSPC
  (as `os.File` reports a short write); creating a file or directory
  fails with ENOSPC while no byte is free; removing or truncating files
  frees space under the cap, so compaction can make room. Nothing already
  written is lost. When the faults stop the cap lifts (an operator added
  space), so a correct system can recover. Space is freed at `Remove`,
  even while the file is open.
- **A failed fsync loses the data for good.** A `Sync` of a file with
  unsynced writes may fail with EIO; those writes then never become
  durable (they stay readable until a crash, which loses them), and the
  next `Sync` succeeds: Linux marks the pages clean after a writeback
  error and reports it once (PostgreSQL's "fsyncgate", 2018). Retrying the
  fsync is the bug this catches. The safe responses are to write the data
  again from a copy you still hold, or, for data a log can rebuild, to
  crash and replay the log (PostgreSQL's fix). Crashing doesn't save the
  log itself: after a process restart the page cache still holds the
  failed pages, so the restarted process reads records that may never
  reach the disk (a kill keeps them readable here too), and a power loss
  later drops them.
- **Writes and reads may fail with EIO**, doing nothing (no bytes, the
  offset unmoved).
- **Directory operations fail too, doing nothing.** A create (file or
  directory), link, rename, remove, `Stat` or `ReadDir` may fail with
  EIO, and a create or link with ENOSPC while bytes are free (an inode
  table full). A directory `Sync` with changes to make durable may fail
  with EIO and make none of them durable (they stay pending; a later
  `Sync` may succeed). A `Close` may fail with EIO, and the file is closed
  anyway, as `close(2)` releases the descriptor whatever it returns.
  These draw from a stream of their own, so a seed's other draws are
  what they were.
- **Failing takes time.** An injected EIO returns after a latency drawn
  per seed, 1ms to 1s (log-uniform: a disk retrying before it gives up);
  an ENOSPC after 10µs. A retry loop without backoff on an EIO is then
  slow rather than free, and on a full disk it spins.
- Rates are drawn per seed (none in a third of seeds per kind): a disk
  fills every 1 to 6s on average, fsyncs with data to write fail up to 5%
  of the time, writes and reads up to 0.5%; directory operations, creates
  finding no space and closes up to 0.5%, directory fsyncs up to 5%.
  Machines marked `NeverCrash`
  are spared. Errors are `*fs.PathError`s wrapping `syscall.ENOSPC` or
  `syscall.EIO`, as `os` returns them.

What a correct system owes: an error may fail a request or stop a
process, but acknowledged data must stay durable and nothing
unacknowledged may appear half-written. Startup steps that hit the disk
should retry: the errors pass.

**Silent corruption** (`disk.corrupt`, not in `DefaultFaults()`): now and
then during the fault phase (every quarter to whole fault phase on
average, per seed), a crashable machine's disk corrupts one file with
no error. Either a byte flips (bit rot) or one page takes another page's
content (a write that landed at the wrong offset). Reads see it, and it
survives crashes. `Harness.OnCorrupt` is told of each one (file, kind,
offset), so a test can tell a write the system lost and reported (an
error, a fail-stop) from one it let pass as good data. Turn it on only
for systems that checksum their data.

Not modelled yet: a failed fsync's pages being evicted (reads returning
the old data). `OpenFile` fails with an error wrapping
`simdisk.ErrUnsupportedFlag`, naming the bits, for any flag the disk
doesn't model (`O_DIRECT`, `O_NOFOLLOW`, `O_DIRECTORY`, `O_NONBLOCK`,
`O_NOATIME`, ...) rather than ignoring it. It models the access mode,
`O_APPEND`, `O_CREATE`, `O_EXCL`, `O_TRUNC`, `O_SYNC` and `O_DSYNC`, and
accepts `O_CLOEXEC` (and `O_LARGEFILE` on Linux), which `os` sets itself.

## Network (`device/simnet`)

Connections are TCP-like streams (`net.Conn`), between hosts named after
their machines. UDP is below.

- Bytes arrive in order, exactly once, after a latency of a floor plus an
  exponential tail (drawn per seed, occasionally spiking 20×).
- A **partition** (symmetric, or one way) stalls traffic: nothing is lost,
  and healing delivers what was held. Dials into a partition wait until
  healed or until their context expires.
- A crashed host is **silent**: dials and writes to it hang until their
  deadline. A restarted host answers old connections with a **reset**.
- A **reset** arrives in order and discards data the receiver hadn't read
  (like TCP RST). Closing a connection with unread input sends one, as
  Linux does. With network faults on, a seed may also reset connections at
  random.
- Deadlines (`SetDeadline`, `DialContext`) follow the virtual clock.

**UDP** (`w.Net().ListenPacket("udp", ...)`, or `Dial("udp", ...)` for a
connected socket that sends to and receives from one peer):

- Each datagram arrives whole or not at all, after its own latency, so
  datagrams reorder. With network faults on, a seed loses up to 20% of
  them and duplicates up to 5%.
- With gray failure on (`faults.Gray()`), datagrams take their link's
  behaviour: a slow link delays them, a lossy link loses them (UDP has no
  retransmission, so a loss is a loss), and in a quarter of the seeds up
  to 30% of links **block UDP** while TCP on them still flows (a firewall
  or security group). Losses and blocks stop in the recovery phase; slow
  links stay slow.
- About a third of the runs are **mild** (`faults.GrayMild()`, a
  `fault.Group` with `Subset`): of the gray kinds on in the run (slow
  links, lossy links, resets at heal, slow hosts, slow disks, UDP
  blocks), only one or two stay on. That makes runs with survivable gray
  failure common, for checks that hold only inside an envelope of it. The
  group draws from a stream of its own. A test can group its own faults
  the same way (`Mix.Group`).
- A partition, a crashed host, or a port nobody listens on **drops**
  datagrams: UDP never holds them. A paused host's socket keeps up to 256
  for when it resumes, and drops the rest.
- A crash closes the machine's sockets; the restarted machine can bind
  the same ports.
- Differences from a real kernel: a datagram to an unbound port draws no
  ICMP error (a connected socket's next read doesn't fail with
  ECONNREFUSED), and addresses are `host:port` names, not `*net.UDPAddr`:
  compare them with `String()`. A machine named by an IP literal
  (`h.Host("10.0.0.1", ...)`) has `*net.TCPAddr` and `*net.UDPAddr`
  addresses instead, for code that stores IPs or type-asserts addresses.

Not modelled yet: bandwidth limits.

## Fault points (`dst.Inject`, `dst.Call`, `dst.Buggify`, `internal/points`)

A service the test runs as a fake on a host of its own (`h.Service`,
named as its points' service: "bank" for "bank.transfer") is reached
over the network: each `dst.Call` to it crosses to it and back. A cut
holds the request (nothing happened yet) or the reply (it happened)
until the path clears or the caller's context ends; a request arriving
while the service is off (`service.outage` powers it off) or its process
is dead is refused (`Errors.Before`); a slow link slows both ways. Host
and process faults leave service hosts alone. The point's own decision,
below, applies too.

A fault point stands for one call to a service the simulation doesn't run
(cloud storage, a managed database, a third-party API), placed in its fake
or in a wrapper around the fake; see [writing a
test](writing-a-test.md#faults-in-your-own-fakes). Each call gets one
decision, after an injected latency (often zero) during which other
goroutines run:

| Decision | The operation | The caller | Models |
|---|---|---|---|
| None | happens | gets the real result | normal |
| Fail | does not happen | gets an error (`Errors.Before`) | refused (503, throttled), connection refused, request lost on the way |
| FailAfter | happens; its effects stay | gets an error instead of the result (`Errors.After`) | timeout or reset after the service acted, lost reply |

With `dst.Call`, injected latency ends early when the caller's context
does: the caller gets the context's error, and the operation still
happens unless the decision was Fail (a slow request the service received
takes effect, though the caller gave up). A context already done when the
call starts means the request is never sent.

- Decisions are a pure function of the seed. Each point's rates are drawn
  per seed from a stream named after it: quiet in a third of seeds, else
  failing 0.1% to 20% of calls (a random share of them after acting), and
  in some seeds slowed by 1ms to 1s. Adding a point leaves the others'
  decisions as they were; a quiet point changes nothing in the schedule.
- A **service outage** fails every point of a service (`svc` in
  `svc.op`) for a window, lengths log-uniform from 10ms to 3s.
- Nothing fires outside the fault phase, or in the real World.
- `dst.Buggify(w, name)` is a point in your own code: true now and then (about
  a quarter of seeds, then a quarter of calls), so the code takes a legal
  but rare path.

## Faults (`fault`, `faults`)

- A test enables faults by name in a `fault.Mix` (`Options.Faults`):
  `fault.Enable("host.crash", "link.cut").Enable(faults.Gray()...)`. A name
  enables its family ("disk.errors" is every `disk.errors.*`).
  `Options.Faults` defaults to none; `dsttest.DefaultFaults()` is a broad Mix
  to start from. The faults it leaves out (opt-ins) are
  `process.kill`, `process.terminate`, `process.pause`, `host.crash`,
  `host.mass-restart`, `host.lose`, `disk.corrupt`, `clock.step`,
  `clock.boot-step`, `link.cut-one-way` (`link.cut`'s own cuts are one
  way in half the runs) and `points.latency` (for a Mix without
  `points`).
- `Set(name, params...)` overrides a fault's settings (`fault.Every`,
  `Lasting`, `Size`, `Level`, `Chance`, `OffShare`), `Off(names...)`
  turns faults off, and `Limit(fault.MaxDown(n), fault.MaxCut(n),
  fault.Cap(name, d))` bounds how bad things get at once. A refused
  injection is logged as skipped.
- **Kinds.** Scheduled faults are injected from outside at times the
  runner draws (power loss, kills, cuts, pauses, clock steps). Per-call
  faults are asked by a device inside its own calls (an fsync error, a
  lost datagram). Properties are fixed per run and target (a slow link,
  a slow disk). Every built-in is declared with package `fault`'s public
  API alone, so a test's own fault gets the same machinery:
  `fault.Scheduled(name, when, where, act, params...)`, `fault.PerCall`,
  `fault.Property`.
- **Composition:** `Together` (parts at once), `Then` (a part, a delay,
  another on the same targets) and `Either` (one schedule, each turn one
  of two parts by a per-run share, as `host.crash` does).
  `fault.Group(...).Subset` correlates on/off draws across faults, as
  `faults.GrayMild()` does.
- **The swarm.** Each enabled fault is off in a share of runs (a third
  by default, `OffShare`). Its settings are drawn per run from its own
  stream ("fault/NAME"), so enabling one more fault moves no other
  fault's draws.
- **Heals are per injection.** Each injection's Undo runs on its own
  timer (a cut heals after its own length), and every Undo still pending
  runs at the fault phase's end. Before stage 1, a class's faults healed
  together.
- `h.Timeline()` lists every down, paused, cut, stalled, full, slow and
  lossy period with the fault that began it, and `h.Quiet(...)` the
  stretches where none touched the given hosts. Settings are readable
  with `h.On`, `h.Rate`, `h.Settings` and `h.FaultSettings`.

## The runner (`dsttest`)

- Fault rates are drawn per run (swarm testing): some runs turn whole
  faults off, so bugs that need a quiet system, or one fault alone, are
  reached too.
- During the recovery phase every machine is up, the network is whole,
  and no faults happen. A system that can't recover then fails the seed.
- A run is decided by its seed alone. The runner checks this by running
  seeds twice and comparing a fingerprint of every scheduling decision.
