# The fault model

::: info
This is the precise contract: what the simulator can do to your code, and what it promises not to do. For the ideas behind it, read [the simulated disk](/internals/disk), [the simulated network](/internals/network) and [faults and the swarm](/internals/faults) first.
:::

Every fault the model allows is one real systems produce, so a failure
under it is a real bug, not a simulator artifact. Each rule is a tested
law of the package named in its heading.

## Scheduling (`dst`, `internal/sched`)

Simulated goroutines are real goroutines, but only one runs at a time. At
each World operation (channel op, lock, sleep, I/O, `Select`) the seed may
switch to another runnable goroutine. That includes `Lock` and `RLock`, so
races between critical sections are explored, and every operation on
dst's typed atomics (`dst.Int64`, `dst.Pointer[T]`, ...), so lock-free
races between them are too. An atomic operation that finds no other
goroutine runnable takes no step.

Plain memory and `sync/atomic` accesses between World operations aren't
interleaved. `-race` can't find those races either: each hand-off orders
the steps, so it never sees two simulated goroutines run concurrently. For
data races, run the ordinary tests under `-race` in the real World.

A loop that waits on a `sync/atomic` must call `w.Yield()`
(`runtime.Gosched` in the real World). Yield returns once another
goroutine has stepped or time has advanced, so the awaited goroutine and
its timers run; a spin no one can end is a deadlock. A loop on a dst
atomic needs no Yield: after 4 reads of it with nothing else happening it
waits the same way, and a spin no one can end fails as a livelock.

Half the seeds pick uniformly among runnable goroutines. The other half
use PCT (probabilistic concurrency testing): random priorities, the
highest runnable goroutine runs, and at 0 to 2 random steps the running
one drops to the bottom, so one goroutine can starve for long stretches.
A goroutine picked 100 times in a row while others wait
is demoted, so a polling loop can't starve the one it waits for.

Channels, `select`, locks, wait groups and contexts behave as Go
specifies. The channel and select model is checked both ways against a
brute-force enumeration of Go's semantics: every simulated outcome is
legal, and some seed produces each legal one.

**Time** is virtual. One true timeline advances only when no goroutine
can run, straight to the next timer. Each host's clock is true time plus
an offset and a rate drift (`Options.Clock`: default up to 10ms and 100ppm, a quarter
of draws at the bounds), kept across restarts. The host's `Now`, sleeps,
timers, and context and connection deadlines follow it. Network latency,
disk speed, invariants and the test's own host use true time.

**Clock steps** are opt-in (neither is in `DefaultFaults()`):

- `clock.step` steps a running host's wall clock, forward or back (an NTP
  step).
- `clock.boot-step` steps it at boot, mostly forward, before its code runs
  (NTP's first sync, a VM restored from a snapshot).

A step moves `w.Now` only. Timers, sleeps, context and connection
deadlines, `w.Since` and `w.Until` stay on the local clock, as Go's
monotonic reading does. So do deadlines built as `w.Now().Add(d)`: each
`w.Now` time carries its era in its Location (named "UTC", offset 0). A
time without its era is measured on the wall clock, as Go does without a
monotonic reading: one from `t.UTC()` or `t.In`, a parsed or stored time,
or another host's.

Only `clock.boot-step` reaches a restarted node that trusts a wall-clock
expiry it persisted before the crash: on the coordination example's
plant, `clock.step` caught 0 of 1000 seeds. `clock.step` reaches a server
that checks an expiry against the wall clock while it runs.

**The false positive.** Comparing two `w.Now()` values (`Sub`, `Before`,
`After`, `Compare`, `Equal`) sees a step that production's monotonic
readings hide, so the code passes in production and fails here. Stored
values count too: `until := w.Now().Add(lease)`, later
`w.Now().Before(until)`. Use `w.Since` and `w.Until`, which stay
monotonic. `dstlint` reports a comparison when one side is a World's
`Now` (the call, `Now().Add(d)`, or a local only ever set from one) and
the other may carry a monotonic reading. It misses comparisons through an
interface or between two stored values.

The common miss is an app-level clock such as `type Clock interface{
Mono() time.Time; Wall() time.Time }`, with both from `w.Now()` in
production. With it, the correct coordination example failed 2 of 300
seeds under `clock.step`. In tests, give it an adapter with Mono through
`w.Since` and Wall from `w.Now()`:

<<< @/snippets/faultmodel/clock.go#testclock

Mono then follows the local clock across steps, as in production, and
only Wall's readers see the steps.

**Failures.** The run fails on:

- every goroutine blocked (deadlock);
- workload goroutines, or ones they started, never finishing (deadlock,
  leak, or lost liveness);
- a panic in any goroutine (with your stack);
- a goroutine blocked outside the World, or computing on the CPU, for
  10s of wall time (the watchdog; 50s under `-race`),
  or for `StallWarn` (250ms) under `StrictEscapes`;
- a goroutine started outside the World calling `Done`, `Err` or
  `Deadline` on a simulated context;
- use of a dead process's file, socket or listener;
- a run exceeding its step or time limit;
- a World operation from a goroutine the World didn't start, or from an
  `Always` invariant (checked on every operation: a few nanoseconds on
  amd64 and arm64, about 2µs elsewhere).

**Warnings** pass the run, logged once per site in `Report.Stalls`:

- a goroutine blocked outside the World for `StallWarn`, with what it
  waits in and where (an escape: `-dst.strict` fails it);
- a goroutine busy computing for `BusyAfter` (a slow step: never a
  failure, since it depends on the machine's speed).

`w.GOMAXPROCS()` and `w.NumCPU()` return the seed's draw on every host
(in its swarm line): GOMAXPROCS 1, 2, 4 or 8, NumCPU the same or double.
This explores what code computes from them (shard counts, pool sizes);
goroutines still run one at a time.

## Hosts and processes (`internal/simworld`)

A host (`h.Host`) has a clock, disks, named devices and a network
address, and runs processes: its main one and any added with
`h.Process(host, name, start)` ("db1/sidecar"). Processes share the
clock, disks and address, and talk over loopback, which no link fault
cuts. They fail apart: a kill or termination ends one (its disks release
its files and locks; its sockets close as the kernel closes them) and
`process.pause` freezes one, while a power loss ends them all and
`host.pause` freezes them all, and the host's kernel with them: a frozen
host answers nothing on the network (dials to it wait, what is sent to
it arrives when it runs again, its peers' keep-alive probes go
unanswered), where a host with one process paused answers as ever.

A host is **down** while its main process isn't running or the host is
frozen or lost. `MaxDown` and the rules below use this.

Named devices (`dsttest.Device(name, mk)`, reached with
`dst.Device[T](w, name)`; `realworld.Options.Devices` in production)
belong to a host: an HSM, a second disk (`Mount` with `Named`), a sensor.
Each hears of power losses, process deaths and power-ons (package `sim`),
and a fault can target one by name (`fault.Devices[T]("hsm-a")`). The
root disk and the network are devices too: `dst.Device[T](w, "root")`
and `dst.Device[T](w, "net")` in any World of the run, and for a fault
`HOST/disk` and `HOST/net`.

A disk or device wrapper with an `Unwrap` keeps the wrapped one's
capabilities: `dst.As` finds them through it, for the dst helpers
(`LockFile`, `Fdatasync`, `Preallocate`, `FreeSpace`, `MmapRead`) and the
faults (`disk.full`, `disk.stall`, `disk.corrupt`).

**Crash** stops every goroutine on the host at once, wherever it is,
without running deferred functions (as with `kill -9` or power loss). Its
timers and tickers never fire again, and its open connections go silent.

**At the end of the run** every goroutine that hasn't returned, crashed
hosts' included, stays parked for good: it never runs again, nor do its
deferred functions, as with a killed process. Its memory is reclaimed only
when the test process ends (`sched.Parked` counts these, for a runner's
worker budget).

**Kill** (`process.kill`, `Host.Kill`) crashes one process (kill -9, a
panic, the OOM killer) and leaves the host up. The disk keeps everything
written, synced or not, though a later power loss may lose the unsynced
part. The kernel closes the process's sockets: peers read what it had
sent, then EOF, at once; their next write is reset; dials to its ports
are refused until it listens again. (A power loss stays silent.)

`host.crash` is one schedule of kills and power losses, mixed by a
per-run share (a quarter of runs all kills, a quarter none). Enable it
rather than `process.kill` and `host.power-loss`, whose two schedules
take hosts down twice as often.

**Termination** (`process.terminate`, opt-in) is a graceful stop: a
rolling deploy, a scale-in, `systemctl stop`. The process gets SIGTERM,
which code sees through `dst.NotifyContext(w, ctx, syscall.SIGTERM)`
(`signal.NotifyContext` in the real World). It exits when its last
goroutine returns or is killed when its grace period (fixed per run,
100ms to 5s) ends, whichever is first, then goes down as after a kill.
With no SIGTERM registration it dies at once, as a Go process does. It
restarts a downtime after the grace period, and counts as down for
`MaxDown` while it terminates.

Termination reaches shutdown paths that kills and power loss never run: a
consumer that commits its batch on SIGTERM before processing it
(`examples/systems/consumer`) passes 300 seeds of `host.crash` and is caught by
`process.terminate`.

**Restart** reruns the main process's start function on what the disk
kept: a new incarnation with nothing in memory, a new pid (`w.Getpid`)
and the host's starting environment again (`w.Getenv`, set with
`dsttest.Env`).

**Exit.** A start function is an init, not `main`: returning doesn't end
the process. Only `w.Exit(code)` (`os.Exit`'s substitute), a kill or a
power loss does. `w.Exit` ends it as a kill does (no deferred function
runs), and its supervisor restarts it after a downtime. The code is
logged, counted (markers "process exited (code 0)" and "process exited
(non-zero code)") and kept in `Process.LastExit`. An exit from the test's
own goroutines fails the run.

**Mass restarts** (`host.mass-restart`, not in `DefaultFaults()`) take
most hosts down at once. In two thirds of the seeds they come every 2 to
8s on average, each taking half to all of the crashable hosts (all in a
quarter of those seeds) within a window from an instant (a power event: a
quarter of the seeds) to 10s (a fast rolling deploy). Each host returns
after its own downtime (10ms to 3s on average). An event is kills or
power loss, kills by a per-run share drawn as for `host.crash` (`Set` a
`fault.Level` to fix it). A host already down when its turn comes counts
as taken.

Mass restarts draw from their own streams, and ordinary crashes pick as
though the hosts a mass restart took were up. So enabling them moves
neither when crashes and partitions happen nor which host a crash takes.
Pauses (and slow hosts' stalls) pick among the hosts that are up, so a
mass restart does change which host a pause takes, as ordinary crashes
already do.

A host can also lose power inside an I/O call (below). During the fault
phase it restarts after a downtime drawn like a crash's, as a supervisor
would.

**Pause** stops a host without crashing it, like SIGSTOP, a long GC pause
or a VM stall. Its sleeps and timers return late, its clock keeps going,
and data sent to it waits in its socket buffers. It resumes as if nothing
happened, except that time has jumped. Pause lengths are drawn per seed,
10ms to 2s.

## Disk (`device/simdisk`)

Live operations behave exactly like `os` (one contract suite runs against
both). After a crash, the seed picks any outcome POSIX and real
journaling filesystems allow:

- File data is durable only after the file's `Sync`. A file opened with
  `O_SYNC` or `O_DSYNC` syncs on every write: durable once the write
  returns, and power can fail inside it. If that sync fails, the write
  returns EIO, yet its bytes are in the file and the offset is past them
  (as on Linux); they are lost for good, as below.
- Directory changes (create, mkdir, link, rename, remove) form one
  ordered journal. A crash keeps a prefix of the unsynced ones, and a
  directory `Sync` (`dst.SyncDir`) makes it durable up to that
  directory's last change. A rename is atomic: the old file or the new,
  never neither. A hard link (`dst.Link`) is a second name for the same
  data, durable like a create.
- Each seed picks a mode:
  - **harsh** (like ext4 `data=writeback`, XFS): each file's unsynced
    writes survive independently of other files', and a file's `Sync`
    covers only its own data;
  - **ordered** (like ext4's default `data=ordered`): writes reach the
    disk in issue order, and any `Sync` commits everything before it.
- In half the seeds with disk faults, a harsh (unordered) disk also drops
  directory ordering (`disk.dirs-unordered`). A crash keeps each unsynced
  change on its own, except that per name the survivors are a prefix of
  its changes, a rename survives on both names or neither, and a
  directory `Sync` makes only that directory's changes durable (with the
  earlier changes to the names they touch). A file whose name is dropped
  is gone with its data, even synced data. This is what a filesystem
  without a metadata journal (ext2, ext4 with its journal off) may leave;
  code safe here doesn't depend on journal ordering.
- A file's first lost write may survive in part (torn).
- In either mode, a crash may instead write a file's unsynced data back
  out of order, by 4KB page (`disk.holes`: two thirds of the seeds with
  disk faults draw a chance per crash and file), as ext4's default mode
  and XFS do. Each page of what was durable holds its durable content or
  its last written one, independently: a later overwrite can be there and
  an earlier one not, and a page that didn't reach the disk shows older
  content (in a reused or recycled file, old records). What the writes
  appended is there up to a page boundary: never a later page without
  the earlier ones, never zeros the program didn't write. Files with an
  unsynced truncate keep the prefix rule.
- `disk.data-writeback` (not in the default mix; enable it by name) is
  the same crash on a file system that doesn't write data before the
  size that covers it (ext4 mounted `data=writeback`, ext2): the file is
  its durable or its written size, and a page the writes added can read
  as zeros inside the size, before or after one that holds its data.
- Power can fail inside a `Write`, `Sync` or directory operation.
- A host can have **several disks** (`dsttest.Mount("wal")`), like a
  server with its WAL on its own disk. Every name at or under the
  directory is on that disk, which has the host's fault settings but its
  own random streams, so it loses, tears, fills and stalls on its own. A
  crash or kill reaches every disk. A rename or link across disks fails
  with EXDEV, and removing or renaming a mount point with EBUSY, as on
  Linux.
- With gray failure on (`faults.Gray()`), half the seeds have **stalling
  disks**: on a share of the hosts (all in a third of those seeds) a disk
  stops answering every quarter to whole fault phase on average, for up
  to the fault phase (at most 30s; log-uniform from a tenth of that, at
  most 100ms). Every operation that reaches it (open, read, write, sync,
  directory operations) blocks until the stall ends, then proceeds. A
  power loss ends a stall, a kill doesn't, and every stall ends by the end
  of the fault phase. Disk-stall detectors and WAL failover exist for
  this. Mild seeds keep stalls on (they draw from their own stream).
- Files opened before a crash return `ESTALE`.
- A kill loses nothing: the page cache survives, so every completed write
  and directory change is still visible, and still unsynced.
- Advisory locks (`dst.LockFile`) are exclusive, even within one process,
  and a crash or kill releases them, as a `flock(2)` holder's death does.
- `ReadDir` on an open directory returns entries in a seeded order, like
  real filesystems; `FS.ReadDir` sorts, like `os.ReadDir`.

Disk errors (`disk.full` and the `disk.errors` family), as Linux reports
them:

- **A full disk stays full.** At a time drawn per seed a host's disk
  fills, and until the faults stop it holds no more bytes than it did. A
  write that doesn't fit writes what does and fails with ENOSPC (a short
  write, as `os.File` reports it). Creating a file or directory fails
  with ENOSPC while no byte is free. Removing or truncating files frees
  space under the cap (`Remove` even while the file is open), so
  compaction can make room. Nothing already written is lost. When the
  faults stop the cap lifts (an operator added space), so a correct system
  can recover.
- **A failed fsync loses the data for good.** A `Sync` of a file with
  unsynced writes may fail with EIO. Those writes never become durable
  (they stay readable until a crash loses them), and the next `Sync`
  succeeds: Linux marks the pages clean after a writeback error and
  reports it once (PostgreSQL's "fsyncgate", 2018). Retrying the fsync is
  the bug this catches. Instead, write the data again from a copy you
  still hold or, for data a log can rebuild, crash and replay the log
  (PostgreSQL's fix). Crashing doesn't save the log itself: after a
  process restart the page cache still holds the failed pages, so the new
  process reads records that may never reach the disk (a kill keeps them
  readable here too), and a later power loss drops them.
- **Writes and reads may fail with EIO**, doing nothing (no bytes, the
  offset unmoved).
- **Directory operations fail too, doing nothing.** A create (file or
  directory), link, rename, remove, `Stat` or `ReadDir` may fail with
  EIO, and a create or link with ENOSPC while bytes are free (a full
  inode table). A directory `Sync` with pending changes may fail with EIO
  and make none of them durable (they stay pending; a later `Sync` may
  succeed). A `Close` may fail with EIO yet closes the file, as `close(2)`
  releases the descriptor whatever it returns. These draw from their own
  stream, so a seed's other draws don't change.
- **Failing takes time.** An injected EIO returns after a per-seed
  latency of 1ms to 1s (log-uniform: a disk retrying before it gives up);
  an ENOSPC after 10µs. A retry loop without backoff is slow on an EIO
  rather than free, and spins on a full disk.
- **Rates** are drawn per seed, each kind off in a third of seeds: a disk
  fills every 1 to 6s on average; fsyncs with data to write fail up to 5%
  of the time; writes and reads up to 0.5%; directory operations, creates
  finding no space and closes up to 0.5%; directory fsyncs up to 5%.
  Hosts marked `NeverCrash()` are spared. Errors are `*fs.PathError`s
  wrapping `syscall.ENOSPC` or `syscall.EIO`, as `os` returns them.

A correct system may fail a request or stop a process on an error, but
acknowledged data must stay durable and nothing unacknowledged may appear
half-written. Startup steps that hit the disk should retry: the errors
pass.

**Silent corruption** (`disk.corrupt`, not in `DefaultFaults()`): during
the fault phase, every quarter to whole phase on average (per seed), a
crashable host's disk corrupts one file with no error. A byte flips (bit rot) or a page
takes another page's content (a write that landed at the wrong offset).
Reads see it, and it survives crashes. `Harness.OnCorrupt` is told of
each (file, kind, offset), so a test can tell a write the system lost and
reported (an error, a fail-stop) from one it let pass as good data. Turn
it on only for systems that checksum their data.

`OpenFile` fails, rather than ignoring the flag, for any flag the disk
doesn't model (`O_DIRECT`, `O_NOFOLLOW`, `O_DIRECTORY`, `O_NONBLOCK`,
`O_NOATIME`, ...), with an error wrapping `simdisk.ErrUnsupportedFlag`
that names the bits. It models the access mode, `O_APPEND`, `O_CREATE`,
`O_EXCL`, `O_TRUNC`, `O_SYNC` and `O_DSYNC`, and accepts `O_CLOEXEC` (and
`O_LARGEFILE` on Linux), which `os` sets itself.

Not modelled yet: a failed fsync's pages being evicted (reads returning
the old data).

## Network (`device/simnet`)

Connections are TCP-like streams (`net.Conn`) between hosts addressed by
name. UDP is below.

- Bytes arrive in order, exactly once, after a latency of a floor plus an
  exponential tail (drawn per seed; with `link.latency-spike`, in a
  quarter of the seeds, twenty times the mean).
- A **partition** (symmetric or one way) stalls traffic: nothing is lost,
  and healing delivers what was held. Dials into a partition wait until
  it heals or their context expires.
- A crashed host is **silent**: dials and writes to it hang until their
  deadline. A restarted host answers old connections with a **reset**. Keep-alive
  is on, as Go sets it: a connection whose peer's host lost power, is
  cut off or is frozen whole, with nothing unacknowledged, fails with
  `ETIMEDOUT` 150s after the peer last answered; one with data
  unacknowledged fails with `ETIMEDOUT` 949.7s after the data was sent
  (Linux's retransmission timeout).
- A **reset** arrives in order and discards data the receiver hadn't read
  (like TCP RST). Closing a connection with unread input sends one, as
  Linux does. With network faults on, a seed may also reset connections
  at random.
- Deadlines (`SetDeadline`, `DialContext`) follow the virtual clock.

**UDP** (`w.Net().ListenPacket("udp", ...)`, or `Dial("udp", ...)` for a
socket connected to one peer):

- Each datagram arrives whole or not at all, after its own latency, so
  datagrams reorder. With network faults on, a seed loses up to 20% and
  duplicates up to 5%.
- With gray failure on (`faults.Gray()`), datagrams take their link's
  behaviour: a slow link delays them, a lossy link loses them (UDP has no
  retransmission). In a quarter of the seeds up to 30% of links **block
  UDP** while TCP still flows (a firewall or security group). Losses and
  blocks stop in the recovery phase; slow links stay slow.
- A partition, a crashed host or an unbound port **drops** datagrams: UDP
  never holds them. A paused host's socket keeps up to 256 for when it
  resumes and drops the rest.
- A crash closes the host's sockets; the restarted host can bind the same
  ports.
- Unlike a real kernel, a datagram to an unbound port draws no ICMP error
  (a connected socket's next read doesn't fail with ECONNREFUSED), and
  addresses are `host:port` names, not `*net.UDPAddr`: compare them with
  `String()`. A host named by an IP literal (`h.Host("10.0.0.1", ...)`)
  has `*net.TCPAddr` and `*net.UDPAddr` addresses instead, for code that
  stores IPs or type-asserts addresses.

About a third of the runs are **mild** (`faults.GrayMild()`, a
`fault.Group` with `Subset`): of the gray kinds on in the run (slow
links, lossy links, resets at heal, slow hosts, slow disks, UDP blocks),
only one or two stay on. So survivable gray failure is common, for checks
that hold only inside an envelope of it. The group draws from its own
stream. A test can group its own faults the same way (`Mix.Group`).

Not modelled yet: bandwidth limits.

## Fault points (`dst.Inject`, `dst.Call`, `dst.Buggify`, `internal/points`)

A fault point stands for one call to a service the simulation doesn't run
(cloud storage, a managed database, a third-party API), placed in its
fake or a wrapper around it ([writing a test](/guides/fakes)). Each call
gets one decision, after an injected latency (often zero) during which
other goroutines run:

| Decision | The operation | The caller | Models |
|---|---|---|---|
| None | happens | gets the real result | normal |
| Fail | does not happen | gets an error (`Errors.Before`) | refused (503, throttled), connection refused, request lost on the way |
| FailAfter | happens; its effects stay | gets an error instead of the result (`Errors.After`) | timeout or reset after the service acted, lost reply |

With `dst.Call`, injected latency ends early when the caller's context
does. The caller gets the context's error, and the operation still
happens unless the decision was Fail (a slow request the service received
takes effect though the caller gave up). If the context is already done
when the call starts, the request is never sent.

A service the test runs as a fake on its own host (`h.Service`, named as
its points' service: "bank" for "bank.transfer") is reached over the
network: each `dst.Call` crosses to it and back. A cut holds the request
(nothing happened yet) or the reply (it happened) until the path clears
or the caller's context ends. A request arriving while the service is off
(`service.outage` powers it off) or its process is dead is refused
(`Errors.Before`). A slow link slows both ways. Host and process faults
leave service hosts alone. The point's own decision applies too.

- Decisions are a pure function of the seed. Each point's rates are drawn
  per seed from a stream named after it: quiet in a third of seeds, else
  failing 0.1% to 20% of calls (a random share of them after acting), and
  in some seeds slowed by 1ms to 1s. Adding a point leaves the others'
  decisions as they were; a quiet point changes nothing in the schedule.
- A **service outage** fails every point of a service (`svc` in `svc.op`)
  for a window, lengths log-uniform from 10ms to 3s.
- Nothing fires outside the fault phase, or in the real World.
- `dst.Buggify(w, name)` is a point in your own code: true now and then
  (about a quarter of seeds, then a quarter of calls), so the code takes a
  legal but rare path.

## Faults (`fault`, `faults`)

A test enables faults by name in a `fault.Mix` (`Options.Faults`):
`fault.Enable("host.crash", "link.cut").Enable(faults.Gray()...)`. A name
enables its family ("disk.errors" is every `disk.errors.*`).
`Options.Faults` defaults to none. `dsttest.DefaultFaults()` is a broad
Mix to start from; it leaves out these opt-ins: `process.kill`,
`process.terminate`, `process.pause`, `host.crash`, `host.mass-restart`,
`host.lose`, `disk.corrupt`, `clock.step`, `clock.boot-step`,
`link.cut-one-way` (`link.cut`'s own cuts are one way in half the runs)
and `points.latency` (for a Mix without `points`).

`Set(name, params...)` overrides a fault's settings (`fault.Every`,
`Lasting`, `Size`, `Level`, `Chance`, `OffShare`), `Off(names...)` turns
faults off, and `Limit(fault.MaxDown(n), fault.MaxCut(n), fault.Cap(name,
d))` bounds how bad things get at once. A refused injection is logged as
skipped.

- **Kinds.** Scheduled faults are injected from outside at times the
  runner draws (power loss, kills, cuts, pauses, clock steps). Per-call
  faults are asked for by a device inside its own calls (an fsync error,
  a lost datagram). Properties are fixed per run and target (a slow link,
  a slow disk). Every built-in uses only package `fault`'s public API, so
  a test's own fault gets the same machinery: `fault.Scheduled(name,
  when, where, act, params...)`, `fault.PerCall`, `fault.Property`.
- **Composition.** `Together` runs parts at once; `Then` runs a part, a
  delay, then another on the same targets; `Either` runs one schedule,
  each turn one of two parts by a per-run share, as `host.crash` does.
  `fault.Group(...).Subset` correlates on/off draws across faults, as
  `faults.GrayMild()` does.
- **The swarm.** Each enabled fault is off in a share of runs (a third by
  default, `OffShare`). Its settings are drawn per run from its own stream
  ("fault/NAME"), so enabling one more fault moves no other fault's draws.
- **Heals are per injection.** Each injection's Undo runs on its own timer
  (a cut heals after its own length), and any Undo still pending runs at
  the fault phase's end.
- `h.Timeline()` lists every down, paused, cut, stalled, full, slow and
  lossy period with the fault that began it, and `h.Quiet(...)` the
  stretches where none touched the given hosts. `h.On`, `h.Rate`,
  `h.Settings` and `h.FaultSettings` read the settings.

## The runner (`dsttest`)

- Fault rates are drawn per run, and some runs turn whole faults off
  (swarm testing), so bugs that need a quiet system, or one fault alone,
  are reached too.
- During the recovery phase every host is up, the network is whole, and
  no faults happen. A system that can't recover then fails the seed.
- A run is decided by its seed alone. The runner checks this by running
  seeds twice and comparing a fingerprint of every scheduling decision.
