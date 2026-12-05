# The fault model

::: info
This page is the precise contract: what the simulator can do to your
code, and what it promises not to do. For the ideas, read [the simulated
disk](/internals/disk), [the simulated network](/internals/network) and
[faults and the swarm](/internals/faults) first.
:::

Every fault the model allows is one that real systems produce, so a
failure under it is a real bug, not a simulator artifact. The [fault
specification](/reference/fault-spec) gives the real-system evidence for
each fault. Each rule on this page is a tested law of the package named
in its section's heading.

## Every fault

A test enables faults by name in `Options.Faults` (none by default). A
name enables its family: `disk.errors` is every `disk.errors.*`.
**Default** marks the faults in `dsttest.DefaultFaults()`; the rest are
opt-in, because they need a system built for them.

| Fault | What it does | Default |
|---|---|---|
| `host.power-loss` | a host loses power: every process dies, the disk keeps only what was synced | yes |
| `host.pause` | a whole host freezes, kernel included, then resumes | yes |
| `host.slow` | some hosts stall for short spells now and then (a starved CPU) | yes |
| `host.lose` | a host is gone for good, with its disk; only when `h.OnLoss` accepts it | |
| `host.mass-restart` | most hosts go down at once (a power event, a fast rolling deploy) | |
| `host.crash` | kills and power losses on one schedule | |
| `process.kill` | one process dies (`kill -9`, OOM); the disk keeps everything written | |
| `process.terminate` | one process gets SIGTERM, then a grace period | |
| `process.pause` | one process freezes; its host still answers | |
| `link.cut` | a partition between groups of hosts, one way in half the runs | yes |
| `link.cut-one-way` | a one-way partition | |
| `link.reset` | a connection is reset mid-stream | yes |
| `link.heal-reset` | a connection across a partition is reset when it heals | yes |
| `link.slow`, `link.lossy` | a link gets latency, or loses segments (TCP retransmits) and datagrams | yes |
| `link.latency-spike` | the network's mean latency is 20× for the run | yes |
| `link.udp-loss`, `link.udp-dup`, `link.udp-block` | datagrams lost, duplicated, or blocked while TCP flows | yes |
| `disk.full` | the disk holds no more bytes until the faults stop | yes |
| `disk.errors.*` | `fsync`, `write`, `read`, `meta` (directory operations), `no-space`, `dir-fsync`, `close` fail with EIO or ENOSPC | yes |
| `disk.stall` | a disk stops answering for a while | yes |
| `disk.slow` | a disk's fsyncs are 10 to 100× slower | yes |
| `disk.torn`, `disk.holes`, `disk.power-loss-in-io` | what a power loss does to a disk under a default Linux file system (below) | yes |
| `disk.fsync-strict`, `disk.dirs-unordered`, `disk.torn-bytes` | what POSIX also allows a power loss to do, and those file systems don't (below) | |
| `disk.data-writeback` | a power loss on a file system that doesn't order data before size | |
| `disk.corrupt` | a file is silently corrupted | |
| `clock.step`, `clock.boot-step` | a host's wall clock steps, while running or at boot | |
| `service.outage` | a whole faked service goes down | yes |
| `points` | the fault points in your fakes and `dst.Buggify` | yes |
| `points.latency` | fault points slow down but never fail (for a Mix without `points`) | |

Families: `faults.PowerLossEffects()` (`disk.torn`,
`disk.power-loss-in-io`, `disk.holes`), `faults.StrictPOSIX()`
(`disk.fsync-strict`, `disk.dirs-unordered`, `disk.torn-bytes`),
`faults.Network()` (`link.reset`, `link.udp-loss`, `link.udp-dup`,
`link.latency-spike`) and `faults.Gray()` (`link.slow`, `link.lossy`,
`link.heal-reset`, `link.udp-block`, `host.slow`, `disk.slow`,
`disk.stall`).

## How faults are drawn (`fault`, `dsttest`)

- **The swarm.** Each enabled fault is off in a share of runs (a third
  by default, `fault.OffShare`), and its rates are drawn per run from its
  own stream (`fault/NAME`). So a sweep tries each fault alone, with
  others, and not at all, and enabling one more fault moves no other
  fault's draws.
- **Three kinds.** *Scheduled* faults are injected from outside at
  times the runner draws (power loss, kills, cuts, pauses, clock steps).
  *Per-call* faults are asked for by a device inside its own calls (an
  fsync error, a lost datagram). *Properties* are fixed per run and
  target (a slow link, a slow disk).
- **Phases.** Faults happen only in the fault phase. Then every pending
  injection is undone: hosts come back up (except lost ones), cuts heal,
  pauses end, disk errors stop, a full disk's cap lifts. Slow links and
  disks stay slow. In the recovery phase no faults happen, and a system
  that can't recover fails the seed.
- **Heals are per injection.** Each injection's Undo runs on its own
  timer (a cut heals after its own length).
- **Shaping.** `Set(name, params...)` overrides a fault's settings
  (`fault.Every`, `Lasting`, `Size`, `Level`, `Chance`, `OffShare`),
  `Off(names...)` turns faults off, and `Limit(fault.MaxDown(n),
  fault.MaxCut(n), fault.Cap(name, d))` bounds how bad things get at once. An injection refused by a limit is
  logged as skipped.
- **Composition.** `Together` runs parts at once. `Then` runs a part,
  waits, then runs another on the same targets. `Either` runs one
  schedule, and each turn runs one of two parts, chosen by a per-run
  share, as `host.crash` does.
  `fault.Group(...).Subset` correlates on/off draws, as
  `faults.GrayMild()` does.
- **Reading it back.** `h.Timeline()` lists every down, paused, cut,
  stalled, full, slow and lossy period with the fault that began it.
  `h.Quiet(...)` lists the stretches where none touched the given hosts.
  `h.Settings()`, `h.FaultOn`, `h.FaultSettings` and `h.FaultSummary`
  return the run's draws.

Every built-in is declared with package `fault`'s public API, so a
test's own fault gets the same machinery ([Your own
faults](/guides/custom-faults)).

## Scheduling and time (`dst`, `internal/sched`)

### Goroutines

Simulated goroutines are real goroutines, but only one runs at a time.
At each World operation (a channel operation, a lock, a sleep, I/O,
`Select`, an operation on dst's typed atomics) the seed may switch to
another runnable goroutine. So races between critical sections, and
lock-free races between dst atomics, are explored. An atomic operation
that finds no other goroutine runnable takes no step.

Plain memory and `sync/atomic` accesses between World operations aren't
interleaved, and `-race` can't see races between simulated goroutines
(each hand-off orders the steps). Run the ordinary tests under `-race`
in the real World for those.

| A loop that waits for another goroutine on... | Needs |
|---|---|
| a `sync/atomic` | `w.Yield()` in the loop: it returns once another goroutine has stepped or time has advanced; a spin no one can end is a deadlock |
| a dst atomic | nothing: after 4 reads with nothing else happening it waits the same way; a spin no one can end is a livelock failure |

Half the seeds pick uniformly among runnable goroutines. The other half
use PCT (probabilistic concurrency testing): random priorities, the
highest runnable goroutine runs, and at 0 to 2 random steps the running
one drops to the bottom, so one goroutine can starve for long stretches.
A goroutine picked 100 times in a row while others wait is demoted, so a
polling loop can't starve the one it waits for.

Channels, `select`, locks, wait groups and contexts behave as Go
specifies. The channel and select model is checked both ways against a
brute-force enumeration of Go's semantics: every simulated outcome is
legal, and some seed produces each legal one.

`w.GOMAXPROCS()` and `w.NumCPU()` return the seed's draw on every host:
GOMAXPROCS 1, 2, 4 or 8, NumCPU the same or double. This explores what
code computes from them (shard counts, pool sizes); goroutines still run
one at a time.

### Time

Time is virtual. One true timeline advances only when no goroutine can
run, straight to the next timer. Each host's clock is true time plus an
offset and a rate drift (`Options.Clock`: default up to 10ms and 100ppm,
a quarter of draws at the bounds), kept across restarts. The host's
`Now`, sleeps, timers, and context and connection deadlines follow it.
Network latency, disk speed, invariants and the test's own host use true
time.

### Clock steps

| Fault | Steps | Models |
|---|---|---|
| `clock.step` | a running host's wall clock, forward or back | an NTP step |
| `clock.boot-step` | the clock at boot, mostly forward, before the host's code runs | NTP's first sync, a VM restored from a snapshot |

A step moves `w.Now` only. Timers, sleeps, deadlines, `w.Since` and
`w.Until` stay on the local clock, as Go's monotonic reading does, and
so do deadlines built as `w.Now().Add(d)` (each `w.Now` time carries its
era in its Location, named "UTC"). A time without its era (from
`t.UTC()` or `t.In`, parsed, stored, or another host's) is measured on
the wall clock, as Go does without a monotonic reading.

`clock.boot-step` is the one that reaches a node trusting a wall-clock
expiry it persisted before a crash; `clock.step` reaches a server that
checks an expiry against the wall clock while it runs.

**A false positive to avoid.** Comparing two `w.Now()` values (`Sub`,
`Before`, `After`, `Compare`, `Equal`), stored ones included, sees a step
that production's monotonic readings hide: the code passes in production
and fails here. Use `w.Since` and `w.Until`. `dstlint` reports such a
comparison (rule `now-sub`) when one side is a World's `Now` and the
other may carry a monotonic reading; it misses comparisons through an
interface or between two stored values. An app-level clock
(`Mono() time.Time; Wall() time.Time`, both from `w.Now()`) has the same
problem; in tests, give it Mono through `w.Since`:

<<< @/snippets/faultmodel/clock.go#testclock

### What fails a run

| Condition | Result |
|---|---|
| every goroutine blocked | failure: deadlock |
| workload goroutines, or ones they started, never finishing | failure: deadlock, leak or lost liveness |
| a panic in any goroutine | failure, with your stack |
| a goroutine blocked outside the World, or computing, for 10s of wall time (50s under `-race`) | failure: the watchdog |
| a goroutine started outside the World calling `Done`, `Err` or `Deadline` on a simulated context | failure |
| a dead process's file, socket or listener used | failure |
| a run exceeding its step or time limit | failure |
| a World operation from a goroutine the World didn't start, or from an `Always` invariant | failure: misuse (checked on every operation: a few nanoseconds on amd64 and arm64, about 2µs elsewhere) |
| a goroutine blocked outside the World for `StallWarn` (250ms) | warning, with where it waits (an escape; `-dst.strict` fails it) |
| a goroutine busy computing for `BusyAfter` | warning only: it depends on the machine's speed |

Warnings pass the run, logged once per site in `Report.Stalls`.

## Hosts and processes (`internal/simworld`)

A host (`h.Host`) has a clock, disks, named devices and a network
address, and runs processes: its main one and any added with
`h.Process(host, name, start)` ("db1/sidecar"). Processes share the
clock, disks and address, and talk over loopback, which no link fault
cuts. They fail apart:

| Event | What stops | The disk keeps | Its peers see | Back |
|---|---|---|---|---|
| **Kill** (`process.kill`) | one process | everything written, synced or not (a later power loss may lose the unsynced part) | what it sent, then EOF; their next write is reset; dials refused until it listens again | after a downtime |
| **Termination** (`process.terminate`) | one process, after SIGTERM and a grace period | as a kill | as a kill | a downtime after the grace period |
| **`w.Exit(code)`** | its process, as a kill | as a kill | as a kill | after a downtime |
| **Power loss** (`host.power-loss`) | every process on the host | only what was synced | silence: dials and writes hang until their deadline; a reset after it restarts | after a downtime |
| **Host pause** (`host.pause`) | nothing ends; the host and its kernel freeze | everything | silence until it resumes; then what was sent arrives | after 10ms to 2s |
| **Process pause** (`process.pause`) | nothing ends; one process freezes | everything | the host still answers (its kernel runs) | after 10ms to 2s |

A crash (kill or power loss) stops its goroutines wherever they are,
with no deferred function run; their timers never fire again. A host is
**down** while its main process isn't running or the host is frozen or
lost; `MaxDown` counts these.

**`host.crash`** is one schedule of kills and power losses, mixed by a
per-run share (a quarter of runs all kills, a quarter none). Enable it
rather than both `process.kill` and `host.power-loss`, whose two
schedules take hosts down twice as often.

**Termination.** Code sees SIGTERM through `dst.NotifyContext(w, ctx,
syscall.SIGTERM)` (`signal.NotifyContext` in the real World). The
process exits when its last goroutine returns, or is killed when its
grace period (fixed per run, 100ms to 5s) ends. With no SIGTERM
registration it dies at once, as a Go process does. It counts as down
while it terminates. Termination reaches shutdown paths that kills and
power loss never run, such as a consumer that commits its batch on
SIGTERM before processing it (`examples/systems/consumer`).

**Restart** reruns the main process's start function on what the disk
kept: nothing in memory, a new pid (`w.Getpid`), and the host's starting
environment again (`w.Getenv`, set with `dsttest.Env`).

**Exit.** A start function is an init, not `main`: returning doesn't end
the process. Only `w.Exit(code)`, a kill or a power loss does. The code
is logged, counted (markers "process exited (code 0)" and "process
exited (non-zero code)") and kept in `Process.LastExit`. An exit from
the test's own goroutines fails the run.

**Mass restarts** (`host.mass-restart`). In two thirds of the seeds they
come every 2 to 8s on average, each taking half to all of the crashable
hosts (all in a quarter of those seeds) within a window from an instant
(a quarter of the seeds) to 10s. Each host returns after its own
downtime (10ms to 3s on average). An event is kills or power losses, by
a per-run share as for `host.crash` (`Set` a `fault.Level` to fix it). A
host already down counts as taken. Mass restarts draw from their own
streams, so enabling them moves neither when other crashes and
partitions happen nor which host a crash takes; pauses pick among hosts
that are up, so they do move.

**Named devices** (`dsttest.Device(name, mk)`, reached with
`dst.Device[T](w, name)`; `realworld.Options.Devices` in production)
belong to a host: an HSM, a second disk, a sensor. Each hears of power
losses, process deaths and power-ons (package `sim`), and a fault can
target one by name (`fault.Devices[T]("hsm-a")`). The root disk and the
network are devices too: `dst.Device[T](w, "root")` and
`dst.Device[T](w, "net")`, and for a fault `HOST/disk` and `HOST/net`.
A wrapper with an `Unwrap` keeps the wrapped device's capabilities:
`dst.As` finds them through it, for the dst helpers (`LockFile`,
`Fdatasync`, `Preallocate`, `FreeSpace`, `MmapRead`) and the faults
(`disk.full`, `disk.stall`, `disk.corrupt`).

**At the end of the run** every goroutine that hasn't returned stays
parked for good, as with a killed process; its memory is reclaimed only
when the test process ends.

## Disk (`device/simdisk`)

Live operations behave exactly like `os` (one contract suite runs
against both). After a crash, the seed picks any outcome POSIX and real
journaling file systems allow.

### What a power loss keeps

- **File data** is durable only after the file's `Sync`. A file opened
  with `O_SYNC` or `O_DSYNC` syncs on every write, and power can fail
  inside that sync. If the sync fails, the write returns EIO, yet its
  bytes are in the file and the offset is past them, as on Linux. Those
  bytes are then never made durable (see `disk.errors.fsync`).
- **Directory changes** (create, mkdir, link, rename, remove) form one
  ordered journal. A crash keeps a prefix of the unsynced ones, and a
  directory `Sync` (`dst.SyncDir`) makes it durable up to that
  directory's last change. A rename is atomic: the old file or the new,
  never neither. A hard link (`dst.Link`) is a second name for the same
  data, durable like a create.
- **An `fsync` keeps the path to what it covers.** A file's `Sync` also
  makes its name durable, and any `Sync` makes durable the creation of
  every directory above it that isn't durable yet. So a file fsynced
  inside a directory made a moment ago is there after a crash, though
  nobody fsynced a directory. Every file system the crash oracle ran on
  does this. With `disk.fsync-strict` an `fsync` covers only what it names.
- **A kill loses nothing.** The page cache survives, so every completed
  write and directory change is still visible, and still unsynced.
- **Files opened before a crash** return `ESTALE`.

Each seed picks a mode, and the power-loss faults add outcomes:

| Mode or fault | After a power loss |
|---|---|
| **harsh** (like ext4 `data=writeback` journaling, XFS) | each file's unsynced writes survive independently of other files'; a file's `Sync` covers only its own data |
| **ordered** (like ext4's default `data=ordered`) | writes reach the disk in issue order, and any `Sync` commits everything before it |
| `disk.torn` | a file's first lost write may survive in part, as a file system tears one: of the bytes it overwrites, up to a 4KB page boundary; nothing of what it appends |
| `disk.holes` (two thirds of the seeds with disk faults) | a file's unsynced data is written back out of order by 4KB page: each page holds its durable or its last written content, independently; appended data is there up to a page boundary, never a later page without the earlier ones, never zeros the program didn't write. Files with an unsynced truncate keep the prefix rule |
| `disk.data-writeback` (opt-in) | as `disk.holes`, but the file is its durable or its written size, and a page the writes added can read as zeros inside the size (ext4 mounted `data=writeback`, ext2) |
| `disk.power-loss-in-io` | power fails inside a `Write`, `Sync` or directory operation; the host restarts after a downtime, as a supervisor would |
| `disk.fsync-strict` (opt-in, `faults.StrictPOSIX()`) | an `fsync` covers only what it names: a file's its data, not its name; a directory's its own entries, not the directories above it |
| `disk.dirs-unordered` (opt-in, `faults.StrictPOSIX()`, on a harsh disk) | each unsynced directory change survives on its own, except that per name the survivors are a prefix, and a rename survives on both names or neither; a directory `Sync` makes only that directory's changes durable (a file system without a journal: ext2, ext4 without one) |
| `disk.torn-bytes` (opt-in, `faults.StrictPOSIX()`) | a file's first lost write may survive up to any byte, an append included (a device that tears a block) |

#### Which profile do I need?

| You want to know that your code | Enable |
|---|---|
| survives a power loss on Linux with ext4, XFS or Btrfs | `host.power-loss` and `faults.PowerLossEffects()` |
| is also portable: fsyncs the directory after creating or renaming a file, and detects a record torn anywhere | add `faults.StrictPOSIX()` |
| survives ext4 mounted `data=writeback` | add `disk.data-writeback` |

The default profile is what the [crash oracle](/reference/fault-spec#the-crash-oracle)
saw real file systems do. `faults.StrictPOSIX()` is what POSIX lets a
file system do and none of them did: a missing directory fsync, the
classic portability bug, is found only with it. A failure report names
the faults that were on, so it says which profile found it.

### Several disks, stalls, locks

- **Several disks** (`dsttest.Mount("wal")`): every name at or under the
  directory is on that disk, which has the host's fault settings but its
  own random streams, so it loses, tears, fills and stalls on its own. A
  crash or kill reaches every disk. A rename or link across disks fails
  with EXDEV; removing or renaming a mount point with EBUSY, as on
  Linux.
- **Stalls** (`disk.stall`, with `faults.Gray()`, in half the seeds): on
  a share of the hosts (all in a third of those seeds), a disk stops
  answering every quarter to whole fault phase on average, each stall up
  to the fault phase (at most 30s; log-uniform from a tenth of that, at
  most 100ms). Every operation that reaches it blocks until the stall
  ends. A power loss ends a stall, a kill doesn't, and every stall ends
  by the end of the fault phase.
- **Advisory locks** (`dst.LockFile`) are exclusive, even within one
  process, and a crash or kill releases them, as a `flock(2)` holder's
  death does.
- **Directory order:** `ReadDir` on an open directory returns entries in
  a seeded order, like real file systems; `FS.ReadDir` sorts, like
  `os.ReadDir`.

### Errors

As Linux reports them, as `*fs.PathError`s wrapping `syscall.ENOSPC` or
`syscall.EIO`. Each kind is off in a third of seeds; hosts marked
`NeverCrash()` are spared.

| Fault | What happens | Rate when on |
|---|---|---|
| `disk.full` | the disk holds no more bytes than it does now. A write that doesn't fit writes what does and fails with ENOSPC (a short write); creating a file or directory fails while no byte is free. Removing or truncating frees space under the cap, so compaction can make room. Nothing written is lost; the cap lifts when the faults stop | a fill every 1 to 6s on average |
| `disk.errors.fsync` | a `Sync` with unsynced writes fails with EIO. **Those writes never become durable** (readable until a crash), and the next `Sync` succeeds, as Linux reports a writeback error once (PostgreSQL's "fsyncgate", 2018) | up to 5% |
| `disk.errors.write`, `.read` | EIO, doing nothing (no bytes, the offset unmoved) | up to 0.5% |
| `disk.errors.meta` | a create, mkdir, link, rename, remove, `Stat` or `ReadDir` fails with EIO, doing nothing | up to 0.5% |
| `disk.errors.no-space` | a create, mkdir or link fails with ENOSPC while bytes are free (a full inode table) | up to 0.5% |
| `disk.errors.dir-fsync` | a directory `Sync` with pending changes fails with EIO and makes none durable (they stay pending) | up to 5% |
| `disk.errors.close` | `Close` fails with EIO, yet closes the file, as `close(2)` does | up to 0.5% |

An injected EIO returns after a per-seed latency of 1ms to 1s (a disk
retrying before it gives up), an ENOSPC after 10µs, so a retry loop
without backoff is slow on an EIO and spins on a full disk.

**What a correct system does.** It may fail a request or stop a process
on an error, but acknowledged data must stay durable and nothing
unacknowledged may appear half-written. After a failed fsync, retrying
the fsync is the bug: write the data again from a copy you still hold
or, for data a log can rebuild, crash and replay the log. Crashing
doesn't save the log itself: after a restart the page cache still holds
the failed pages, so the new process reads records that may never reach
the disk, and a later power loss drops them. Startup steps that hit the
disk should retry: the errors pass.

### Silent corruption

`disk.corrupt` (opt-in): during the fault phase, every quarter to whole
phase on average, a crashable host's disk corrupts one file with no
error. A byte flips (bit rot), or a page takes another page's content (a
write that landed at the wrong offset). Reads see it, and it survives
crashes. `h.OnCorrupt` is told of each (file, kind, offset), so a test
can tell data the system lost and reported from data it let pass as
good. Turn it on only for systems that checksum their data.

### What the disk doesn't model

- `OpenFile` fails, rather than ignoring the flag, for flags the disk
  doesn't model (`O_DIRECT`, `O_NOFOLLOW`, `O_DIRECTORY`, `O_NONBLOCK`,
  `O_NOATIME`, ...), with an error wrapping `simdisk.ErrUnsupportedFlag`.
  It models the access mode, `O_APPEND`, `O_CREATE`, `O_EXCL`,
  `O_TRUNC`, `O_SYNC` and `O_DSYNC`, and accepts `O_CLOEXEC` (and
  `O_LARGEFILE` on Linux).
- A failed fsync's pages being evicted (reads returning the old data).

## Network (`device/simnet`)

### TCP

Connections are TCP-like streams (`net.Conn`) between hosts addressed by
name.

- Bytes arrive in order, exactly once, after a latency of a floor plus an
  exponential tail, drawn per seed (`link.latency-spike`: 20× the mean,
  in a quarter of the seeds).
- A **partition** (symmetric or one way) stalls traffic: nothing is
  lost. What was held arrives at the sender's next TCP retransmission
  after the heal, not at the heal: a connection stalled for a time
  stays stalled for up to about as long again, at most 123s. A dial
  into a partition connects at its SYN's next retransmission after the
  heal, or fails with `ETIMEDOUT` after 132.5s.
- So a test's **recovery phase** has to cover a retransmission: seconds,
  not milliseconds. A dial begun while its target was powered off or cut
  off connects at one of its SYN's retransmissions (1s apart for the
  first four), and held data arrives at its sender's next one. A
  workload that is still dialing when the phase ends fails the run as
  "workload goroutines too slow". The sidecar example
  (`examples/systems/sidecar`) uses 5s for that reason.
- A crashed host is **silent**: dials and writes to it hang until their
  deadline. A restarted host answers old connections with a reset.
  Keep-alive is on, as Go sets it: a connection whose peer lost power, is
  cut off or is frozen, with nothing unacknowledged, fails with
  `ETIMEDOUT` 153.6s after the peer last answered. One with data
  unacknowledged fails with `ETIMEDOUT` 949.7s after the data was sent
  (Linux's retransmission timeout).
- A **reset** arrives in order. Its receiver still reads what had
  arrived, then gets `ECONNRESET`. Closing a connection with unread
  input sends one, as Linux does. `link.reset` resets connections
  mid-stream.
- An error (`ECONNRESET`, `ETIMEDOUT`) is reported **once**: later reads
  return EOF, later writes fail with `EPIPE`, as on a real socket.
- Deadlines (`SetDeadline`, `DialContext`) follow the virtual clock.

### UDP

`w.Net().ListenPacket("udp", ...)`, or `Dial("udp", ...)` for a socket
connected to one peer.

- Each datagram arrives whole or not at all, after its own latency, so
  datagrams reorder. `link.udp-loss` loses up to 20%, `link.udp-dup`
  duplicates up to 5%.
- A partition, a crashed host or an unbound port **drops** datagrams:
  UDP never holds them. A paused host's socket keeps up to 256 for when
  it resumes and drops the rest.
- A crash closes the host's sockets; the restarted host can bind the
  same ports.
- Unlike a real kernel, a datagram to an unbound port draws no ICMP
  error (a connected socket's next read doesn't fail with ECONNREFUSED).
- Addresses are `host:port` names, not `*net.UDPAddr`: compare them with
  `String()`. A host named by an IP literal (`h.Host("10.0.0.1", ...)`)
  has `*net.TCPAddr` and `*net.UDPAddr` addresses, for code that stores
  IPs or type-asserts addresses.

### Gray failure

With `faults.Gray()`, links, hosts and disks degrade without failing:

- `link.slow` adds latency to a link and `link.lossy` loses a share of
  its segments (TCP retransmits, so the stream is delayed) and datagrams
  (gone).
- `link.udp-block`: in a quarter of the seeds up to 30% of links block
  UDP while TCP still flows (a firewall or security group).
- `link.heal-reset` resets a connection that was across a partition when
  it heals.
- `host.slow`, `disk.slow` and `disk.stall` (above) slow hosts and
  disks.

Losses and blocks stop in the recovery phase; slow links and disks stay
slow, so a correct system's timeouts must outlast its slowest path.

About a third of the runs are **mild** (`faults.GrayMild()`, a
`fault.Group` with `Subset`): of the gray kinds on in the run, only one
or two stay on, so survivable gray failure is common. A test can group
its own faults the same way (`Mix.Group`).

Not modelled yet: bandwidth limits.

## Fault points (`dst.Inject`, `dst.Call`, `dst.Buggify`, `internal/points`)

A fault point stands for one call to a service the simulation doesn't
run, placed in its fake or a wrapper around it ([Faking the services you
call](/guides/fakes)). Each call gets one decision, after an injected
latency (often zero) during which other goroutines run:

| Decision | The operation | The caller | Models |
|---|---|---|---|
| None | happens | gets the real result | normal |
| Fail | does not happen | gets an error (`Errors.Before`) | refused (503, throttled), connection refused, request lost on the way |
| FailAfter | happens; its effects stay | gets an error instead of the result (`Errors.After`) | timeout or reset after the service acted, lost reply |
| Stop at a `dst.Step` | the steps before it happen | `Errors.Before`, or no reply if the stop crashed a service host | a service that failed partway |

- **Rates** are drawn per seed, from a stream named after the point:
  quiet in a third of seeds, else failing 0.1% to 20% of calls (a random
  share of them after acting), and in some seeds slowed by 1ms to 1s.
  Adding a point leaves the others' decisions as they were; a quiet point
  changes nothing in the schedule.
- **Context.** With `dst.Call`, injected latency ends early when the
  caller's context does: the caller gets the context's error, and the
  operation still happens unless the decision was Fail. If the context
  is already done when the call starts, the request is never sent.
- **Service hosts.** A fake on its own host (`h.Service`, named as its
  points' service: "bank" for "bank.transfer") is reached over the
  network: a cut holds the request (nothing happened yet) or the reply
  (it happened). While the service is off (`service.outage`, outages of
  10ms to 3s) or its process is dead, a request is refused
  (`Errors.Before`). Host and process faults leave service hosts alone.
- **Buggify.** `dst.Buggify(w, name)` is a point in your own code: true
  now and then (about a quarter of seeds, then a quarter of calls), so
  the code takes a legal but rare path ([Buggify](/guides/buggify)).
- Nothing fires outside the fault phase, or in the real World.

## Determinism (`dsttest`)

A run is decided by its seed alone. The runner checks this by running
seeds twice, in different processes, and comparing a fingerprint of
every scheduling decision ([Determinism and
replay](/internals/determinism)).
