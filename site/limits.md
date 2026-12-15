# Limits

This page lists what a passing sweep doesn't tell you, and what the
simulation doesn't model.

## Only what goes through the World is simulated

A dependency that starts its own goroutines, sleeps or does I/O escapes
the simulation. It needs an adapter like `dsthttp`, or a fake
([Escapes](/guides/escapes)). Many escapes are caught, but not all:

- A goroutine blocked outside the World is reported. With `-dst.strict`
  it fails the run.
- A goroutine started outside the World that waits on a simulated
  context fails the run. So does a file or socket used after its
  process died.
- Two runs of the same seed that differ fail the determinism check.
- `dstlint` flags escapes in your own code.

## Map iteration order

Go randomizes map iteration order in each process, and the simulation
can't control it. If the order decides behaviour, the determinism check
reports the seed. Sort the keys before you iterate.

## Atomics and data races

Goroutines switch only at World operations, including dst's typed
atomics (`dst.Int64`, `dst.Pointer[T]`, ...), so lock-free code using
them is explored. Plain `sync/atomic` and memory accesses are not. A loop
spinning on a `sync/atomic` must call `w.Yield()`, or the goroutine it
waits for never runs.

Plain `-race` can't see races between simulated goroutines, because each
hand-off orders one goroutine before the next. It still catches a
simulated goroutine racing a raw one, and fails that seed. For races
between simulated goroutines, turn on [race
detection](/guides/race) (`go test -race -dst.race`); its limits are
[below](#race-detection).

## Exploration is random, not exhaustive

A sweep samples schedules and fault timings, so a pass is evidence, not
proof. Rare interleavings need many seeds, so run a long sweep nightly.
Guided exploration reaches them sooner, but it still samples.

## Replay needs the same code, kit, Go and architecture

A seed replays exactly only with the same code, go-dst-kit version, Go
release and CPU architecture (arm64 fuses floating-point operations that
amd64 doesn't, so a Mac and a Linux machine can disagree). Otherwise the
bug stays real, but its seed stops finding it. Give a fixed bug its own
small test. The corpus flags entries that drift after a Go or kit
version change ([Compatibility](/reference/compatibility)).

## Goroutine identity reads the runtime's internals

The kit reads the g pointer in assembly on amd64 and arm64 (two
instructions), and elsewhere parses `runtime.Stack`'s first line (about
2µs, under the runtime's print lock). A Go release could break either.
Both paths are tested on the latest stable release, and the amd64 and
portable paths on Go 1.25 too, before the kit claims support for a Go
release.

## Not modelled yet

- **Bandwidth limits.** Links have latency and loss, not throughput caps.
- **Reads that split a Write.** A Read returns what has arrived, but a
  Write the window holds arrives whole, so a Read with room for it never
  returns part of one. Code that assumes "one Read returns the whole
  message" passes here and fails on a real network, where TCP may split
  it anywhere. A fault that splits reads is planned.
- **A reset of an idle connection.** `link.reset` fires only inside a
  `Write`. A connection nobody writes to is never reset by it (a
  reboot of the peer, a kill or `SetLinger(0)` still reset one).
- **Ephemeral ports and the listen backlog.** Ephemeral ports never run
  out, and a listener's backlog is unbounded: a dial to a listener that
  doesn't accept still connects, where a kernel would drop the SYN
  after its backlog (`somaxconn`) fills.
- **A connected UDP socket has its own buffer.** On a real system a
  connected UDP socket receives only from its peer. Here it does too, but
  its receive buffer is shared with datagrams other senders sent to its
  address, which it drops on read instead of the kernel dropping them
  on arrival.
- **File and directory permissions.** Modes are stored and reported
  (`Stat`, `Chmod`), but not enforced: a file with mode 0o000 can still
  be opened, and a read-only directory written into.
- **Long names.** No path or name is too long: there is no
  `ENAMETOOLONG`.
- **Large files.** A simulated file holds at most 1 GiB, since the
  disk keeps its bytes in memory. A write, truncate or `Preallocate`
  past that fails with `EFBIG` (a real file system allows terabytes).
- **What a failed fsync leaves.** A failed fsync drops all of the file's
  pending writes from what can become durable, as Linux does. Not
  modelled: some of them reaching the disk anyway, a disk cache that
  acknowledges an fsync it lost, the file system remounting read-only
  after the error, or the failed pages being evicted (after a failed
  fsync, reads still return the written data until a crash).
- **The order context children are cancelled in.** Cancelling a
  context cancels its children in the order they were made, every
  seed. Go's order is a map's, so code that depends on it passes here
  and may fail in production.

## Socket methods of the net package's concrete types

A World's network returns `net.Conn`, `net.Listener` and
`net.PacketConn`. A simulated socket is not a `*net.TCPConn`,
`*net.UDPConn` or `*net.TCPListener`, so a type assertion to one fails
in a simulation. Use the `dst` helper of the same name instead
(`dst.CloseWrite(c)`, `dst.SetNoDelay(c, true)`, `dst.ReadFromUDP(pc, b)`,
`dst.SetAcceptDeadline(ln, t)`): each calls the socket's own method when
it has one, or the method of what the socket wraps, and returns
`errors.ErrUnsupported` when it doesn't.

- **Accepted, with no effect in a simulation:** `SetNoDelay`,
  `SetReadBuffer`, `SetWriteBuffer`, and `SetLinger` with any value but
  0. No Nagle delay or socket buffer size is modelled.
- **Keep-alive is modelled for the cases that end a connection.** It is
  on by default with Go's settings (15s idle, a probe every 15s, 9
  probes), and `SetKeepAlive`, `SetKeepAlivePeriod` and
  `SetKeepAliveConfig` change it. A connection whose peer's host lost
  power, is cut off or is frozen whole fails with `ETIMEDOUT` after
  153.6s without an answer. A probe that reaches a rebooted host draws a reset.
- **The retransmission timeout is Linux's default, at one schedule.** A
  connection with data that is never acknowledged fails with
  `ETIMEDOUT` 949.7s after the data was sent, as Linux with
  `tcp_retries2` = 15, a 1000Hz kernel and a round trip far below 200ms
  (948.6s measured on a real kernel, see the
  [fault spec](/reference/fault-spec)). Not modelled: a round trip long
  enough to raise the retransmission timeout above its 200ms floor (a
  real one gives up later), another `HZ` (250Hz gives about 935.6s), a
  changed `tcp_retries2`, and `TCP_USER_TIMEOUT`. A powered-off peer on
  the same Ethernet segment is silent here. On Linux, the sender's ARP
  then fails and the read ends with `EHOSTUNREACH` instead, at about the
  same time (956.7s measured). The simulation's silence is a routed or
  cloud network's, where nothing answers for a vanished host.
- **Where the simulated TCP still differs from a kernel's.** The network
  oracle (`tools/oracle/net`) runs the same scenarios on the simulation
  and on Linux. These differences are known and not modelled:
  - A peer that receives a sender's retransmissions hears from it each
    time, so on Linux its own keep-alive doesn't run until the sender
    gives up. Here an end cut off from its peer's answers times out by
    keep-alive on its own schedule, whatever the peer retransmits. (Not
    measured.)
  - A reset sent into a partition is lost on a real network, and the
    other end learns of it at its next packet. Here the reset is held and
    arrives when the partition heals. (Not measured.)
  - The oracle can't freeze a whole host on a real kernel. The
    simulation delivers what was sent to a frozen host at the sender's
    next retransmission after it thaws, by analogy with a partition.
  - Timers are a 1000Hz kernel's with a round trip far below 200ms. A
    kernel's timer fires up to one step of its timer wheel later than
    the simulation's (about 4s on a 64s timer), so a real dial to a
    silent host fails after 132.9s to 135.3s where the simulation says
    132.5s, and a dial into a partition healed at 20s connects at 35.9s
    to 36.1s where the simulation says 34.8s.
  - Only Linux's defaults are modelled. `tcp_retries2`,
    `tcp_syn_retries`, `tcp_syn_linear_timeouts` and `TCP_USER_TIMEOUT`
    can't be set. (Kernels before v6.5 retransmit a SYN after 1s, 2s and
    4s, and give up after 127s.)
- **The typed UDP forms need an IP.** `dst.ReadFromUDP`, `WriteToUDP` and
  the `AddrPort` forms return `dst.ErrHostNotIP` (with the datagram, for a
  read) when the other host has a name and not an IP, because a
  `*net.UDPAddr` can't hold `"db"`. Use `ReadFrom` and `WriteTo`, or
  name the simulated host by an IP literal.
- **Not supported:**
  - `AcceptTCP`, because it returns a `*net.TCPConn`. Use `Accept`.
  - `File` and `SyscallConn`, because there is no file descriptor.
    `dstlint` reports them.
  - `ReadMsgUDP`, `WriteMsgUDP` and their `AddrPort` forms, because
    out-of-band data isn't modelled.
  - `MultipathTCP`.

  `ReadFrom` and `WriteTo` on a connection are `io.Copy`'s fast paths,
  and `io.Copy` works without them.

## Lock-order detection

`-dst.lockdep` ([the guide](/guides/lockdep)) reports lock orders that
could deadlock on another schedule. It is conservative in both
directions, and these are the places where a passing (or failing)
sweep's silence or report doesn't mean what you'd hope:

- **Only World locks are seen.** Raw `sync.Mutex` and `sync.RWMutex`
  (unmigrated code, and anything a dependency locks on its own),
  channel-based locks, semaphores and `x/sync` primitives are
  invisible. A cycle through one of them passes. `dstlint` flags the
  raw ones in migrated code.
- **Only orders a run takes.** An inversion on a path no seed reaches
  is missed, like every coverage-dependent check. Guided exploration
  widens what runs.
- **Locks are told apart per instance.** Two orders on two different
  objects that never meet in one run don't form a cycle here, even
  though they share a type. (Kernel lockdep groups by class and would
  connect them.)
- **Orders kept apart by an API contract are reported.** If your code
  guarantees two orders never happen at the same time, the detector
  can't know it and reports the cycle anyway. Two common shapes: a
  gate lock taken around both orders (they can't overlap, but the
  orders are real and reported), and two orders separated in time —
  say, order A→B only while a stream is open and B→A only after it
  closes. Both fail their seed until you make the guarantee structural
  (one order everywhere, or the serialising lock) or excuse the cycle
  by its functions (`Options.LockdepExcuse`; [the
  guide](/guides/lockdep#excusing-a-cycle)).
- **Lock-plus-wait deadlocks are out of scope.** Holding a lock while
  waiting on a channel, a `WaitGroup` or a `Cond` that needs the same
  lock is not a lock-order cycle, and isn't reported.
- **Deadlocks across hosts are out of scope.** A cycle that runs
  through RPCs between processes isn't a set of held locks here. Graphs
  are per process, so a cycle that runs through another process (a
  service that takes a program lock while it answers a `Call`) is not
  predicted. With a service host, a fake's locks are the service's
  process's.
- **Read-read cycles on a lock that never sees a writer are reported.**
  A writer queueing between the two read locks would deadlock, so the
  report stands even when this run's lock has no writers. Rare, and
  usually still worth a look.
- **A very long run records a bounded number of orders.** Past the
  detector's cap (32768 orders a run, `Options.LockdepMaxOrders`),
  later orders go unrecorded and a cycle through them would be missed.
  The sweep says so once, and its summary line shows how close the run's
  graphs got. The cap alone never fails a seed. What it costs in memory
  is in [the internals](/internals/lockdep#the-cap).
- **You have to turn it on.** Detection is opt-in, so by default a
  sweep reports no lock findings at all.

## Leak detection and what its tracking costs

`-dst.leaks` ([the guide](/guides/leaks)) tracks every handle a simulated
process opens through its World's filesystem or network, and fails a seed
that dropped one while still open. These are the places where its report
doesn't mean what you'd hope:

- **A handle that something still reaches is not a leak,** closed or not,
  and a handle still reachable when a crash or kill took its process is
  dropped by the crash. Only `-dst.leaksatexit` also reports reachable
  handles, and only at a clean exit.
- **`Exit` runs no deferred functions,** so a handle behind a pending
  `defer f.Close()` is reported at `w.Exit(0)`: close before exiting.
  Goroutines still running at a clean exit are not reported yet. A start
  function returning is not an exit.
- **A fake's or a device's own resources are tracked only if it calls
  `dst.Opened`.** Without the call a blob reader, a transaction or a
  lease is invisible; the World's files and connections, which the fake
  opens through its World, are tracked as always. A resource opened in a
  call whose result never reached the caller is not registered, and one
  returned with an error counts as delivered. `Opened` must run in the
  operation or a goroutine it started with `w.Go`; a long-lived server
  goroutine of the fake has no call to belong to, nor has a goroutine
  that outlives the call that started it. A zero-size or tiny
  pointer-free value is refused with a misuse error.
- **A registry holds at most 8192 open handles.** Past that, handles work
  but go untracked. The seed's record and the sweep's summary say so, and
  the cap alone fails no seed.
- **`-dst.useafterclose` reports and never fails a seed.** A call that
  reaches the inner handle through `dst.As` or `Unwrap` skips its hook,
  and a `Close` through the unwrapped handle is invisible.

The wrappers cost a tracking-on run these things:

- **Raw interface assertions on optional methods fail.** Code you
  don't control that writes `c.(interface{ SetNoDelay(bool) error })`
  (or one for `Fdatasync`, `Chmod`, the UDP helpers, a listener's
  `SetDeadline`, ...) sees the assertion fail with tracking on, where
  tracking off it succeeds — a different path, possibly a different
  schedule. *Fix:* convert the assertion to the `dst` helper of the
  same name (`dst.SetNoDelay(c, true)`): it works through the wrapper.
- **The `FS` and `Net` values have the wrapper's method set.** The
  tracked filesystem has fewer methods than the one under it (the
  working-directory layer's `Chmod`, `Link`, `Walk` and the rest are
  reached through `Unwrap`), so `w.FS().(dst.Linker)` succeeds with
  tracking off and fails on. *Fix:* use the `dst` helper (`dst.Link`).
- **A device's `ReadFrom` and `WriteTo` receive wrappers.** When
  `io.Copy` hands a tracked conn to your device's `ReadFrom`, the
  argument is the wrapper, so a zero-copy fast path that asserts
  `r.(*myConn)` stops matching. *Fix:* `dst.As[*myConn](r)`.
- **Not tracked:** `dst.NetPipe` and `dst.Pipe` (in-memory, no device),
  and an `fs.File` that a device's own `DirFS` hands out when it isn't a
  `dst.File`. A lock has no use-after-close record: a double unlock is
  not recorded.
- **Assertions on a concrete type never match.** `f.(*os.File)` or an
  assertion on your device's concrete file type fails: with tracking
  on, the handle is a wrapper type. `dst.As[*myType](h)` reaches the
  device's concrete type through the wrapper.
- **Handle identities are cosmetic.** `%T` of a handle shows a wrapper
  type, and panic stacks and bundle text show the wrapper's frames.
  Read the handle's data, not its type; no fix needed.
- **A handle closed through `As` is invisible.** Unwrapping to the
  inner handle and closing that directly bypasses the record, which
  then still reports the handle open — a false leak at exit. *Fix:*
  close the handle the World gave you; the wrappers forward `Close`.
- **`-dst.leaks` can change the schedule of code that depends on the
  garbage collector.** Judging a process's end runs two full
  collections, which empty every `sync.Pool`; code whose path depends on
  a pool's contents (a library's pooled buffers), weak pointers,
  finalizers or cleanups can take another path with `-dst.leaks` on.
  `-dst.useafterclose` alone runs no collection and changes nothing.
  *Fix:* `dst.Pool` in simulated code, which is simulated and
  unaffected; `-dst.freshpools` for libraries, which starts each seed
  with empty pools so the run with `-dst.leaks` is repeatable.
- **The method list is a snapshot of Go 1.25.** A future Go release
  that adds a new optional method on a handle type isn't reachable
  through the wrappers until the kit grows its list (methods of the
  base interfaces are covered automatically). *Fix:* none for now; a
  kit update adds the method, and its parity tests fail loudly until
  it does.

## Race detection

`-dst.race` ([the guide](/guides/race)) reports the program's data races
in a simulated run, under `go test -race`. It finds what Go's race
detector finds, judged by whose code made each access. These are the
places where its silence or its report doesn't mean what you'd hope:

- **It finds only what the race detector finds in the run.** A race on a
  path no seed reaches is missed. And like plain `-race`, it can miss a
  race in some runs and report it in others, with the same schedule.
  *Fix:* more seeds; guided exploration widens what runs.
- **A device calling the program back from its own timer or goroutine.**
  The callback runs as device code, so its races are dropped. *Fix:*
  deliver the notification on a channel the program reads
  ([device rule 5](/guides/devices#under-race-detection)).
- **A fake calling the program inside its operation without
  `dst.Callback`.** The same: the program's function runs as the fake's
  code. *Fix:* wrap the call in `dst.Callback`
  ([fakes](/guides/fakes#under-race-detection)).
- **A device type's methods are device code, whoever calls them.** The
  kit recognises a capability reached through `dst.As`, and a named
  device, by its type: the methods of a run's device types (its devices',
  the handles they hand out, a fake's `dst.Opened` resources, and what
  each wraps), and the helpers they call in their package. Program code
  written as a method of such a type is judged as the device's. *Fix:*
  keep the program's code off the device's types; functions and other
  types beside them stay the program's.
- **A device that orders its callers with a lock of its own** hides the
  program's races around its calls. *Fix:* `devicetest.FS` and
  `devicetest.Net` check for it in a `-race` build; a simulated device
  needs no such lock.
- **A device that hands out a lazy result** whose code is not a device
  type's method (a `DirEntry.Info` of a type of its own that reads the
  device's state itself, later) is reported as racing with the program,
  though it isn't. One that calls the device's own method (its `Stat`) is
  judged as device code. *Fix:* hand out finished results
  ([device rule 2](/guides/devices#under-race-detection)).
- **One race per word.** The race detector reports a word's race once
  in a process. When a dropped device-against-device race used it up, a
  later program race on that word (device storage handed to the program)
  goes unreported. *Fix:* none; every approach has it.
- **Races between two test files aren't reported.** A race whose two
  accesses are both in `_test.go` files is taken for the harness's own,
  which may rely on one goroutine at a time. A program written entirely
  in test files has its races dropped. *Fix:* keep the program, and
  stand-ins for production code, in non-test files.
- **Checks between steps aren't checked for races.** `Always`, `State`
  and `Progress` run only in the seed's invariant pass, whose reports are
  skipped. A check that reads program state without its lock passes.
  *Fix:* read through the program's lock; a check goroutine started with
  `h.Go` is checked.
- **`Final` checks run after every goroutine is ordered before them.** A
  `Final` check racing with a goroutine that is still running isn't
  reported. *Fix:* end the workload's goroutines before the checks, as a
  real shutdown would wait for them.
- **The invariant pass is the seed's second run in its process.**
  Package-level state the first run changed is still changed, so its
  history can differ from the same seed in a sweep without race
  detection, and a planted bug's reach is counted twice.
- **Go's per-P timer context isn't copied.** In Go, a timer's receiver
  is also ordered after every timer that ran before on the same P. Here
  it is ordered after its own timer's arming only. So a race that the
  real program's timers happen to order can be reported. It is still a
  race in Go's memory model.
- **Datagram buffers are checked where plain `-race` can't see them.**
  The kernel's copy is invisible to Go's detector, so a race on a UDP
  buffer against a concurrent receive is reported here and not by plain
  `-race`. It is a real race.
- **A raw goroutine made by the standard library** (`context.AfterFunc`'s,
  `net/http`'s `go c.serve`) can get another verdict for a race that
  repeats in a worker: the detector reports a pair of stacks once per
  process, and its creation stack is hashed only to the `go` statement.
  *Fix:* `dst.AfterDone` and the adapters (`dsthttp`), which a
  simulation needs anyway.
- **Only in worker processes.** The detector reports a pair of stacks
  once per process, so the verdict needs a worker it can retire. In the
  test's own process (`-dst.inprocess`, a platform without workers),
  race detection is off, and the sweep says so. `RunSeed` and `RunPath`
  run without it too, and say nothing: they have no test to log to. `dstbench` refuses `-dst.race`.
- **`GOMAXPROCS` is 1 in a race-detection worker.** The runtime's own
  garbage collector loses its parallelism. The simulation runs one
  goroutine at a time anyway. Code that asks the runtime directly,
  `runtime.GOMAXPROCS(0)`, sees 1 there. *Fix:* `w.GOMAXPROCS()`, which
  returns the simulated value with race detection on or off (and which
  `dstlint` asks for).
- **A report written as a seed's log is read can be lost.** Only a real
  goroutine leaked by an earlier seed writes at that moment. *Fix:* start
  goroutines with `w.Go`, so none keeps running after its seed.
- **Go 1.27 can lose a caller's frame.** A single-result map read reports
  the runtime's function in place of its caller in some cases, so a side
  can be attributed to the frame below. The kit's own bookkeeping is
  checked for this on Go 1.27.
- **It depends on the testing package's internals.** It stops `testing`
  from failing the test on reports it drops, through two unexported
  fields of `testing.common`. A Go release that changes them fails the
  sweep once, before any seed, naming the field. *Fix:* a kit update.
- **Wrapper types.** With race detection on, every file and connection
  is wrapped, as with leak tracking on, and a device's `ReadFrom` or
  `WriteTo` gets the kit's reader or writer. Code that asserts a handle's
  concrete type sees the wrapper. *Fix:* `dst.As`.
- **Cost.** Two runs a seed under `-race`: about 1.8x to 9x a `-race` run
  without race detection, the most on device-heavy and timer-heavy
  programs ([internals](/internals/race#what-it-costs)).
- **You have to turn it on,** and build with `-race`. By default a sweep
  reports no races between simulated goroutines.

## Time-travel debugging

[Time-travel debugging](/guides/time-travel) is experimental. A moment is
a replay of the run, not a reverse execution, and these follow from it:

- **A `goto` replays from the start.** A far moment of a long run takes
  as long as the run, backwards or forwards. *Fix:* start the session
  near the moment with `dst debug DIR MOMENT`, and use `goto` for the
  nearby ones.
- **VS Code's Debug Console can't run `where`, `goto` or `watches`.** Its
  Go debugger talks to Delve through the Debug Adapter Protocol, whose
  `evaluate` request runs only `dlv help`, `config`, `sources`, `types`,
  `target` and `examinemem`. *Fix:* evaluate `dsttest.debugWhere`, or
  change `-dst.breakat=` in `launch.json` and restart. Delve's own
  terminal session has all the commands.
- **What stays "a callback of the devices on `kv`".** A goroutine woken by a network
  delivery or a disk call is named by the other side's call when the
  bundle's I/O links have it ([wakers across hosts](/guides/time-travel#who-woke-it-wakers-across-hosts)).
  The World layer can't name: a device reached with `dst.Device` (no
  World wrapper between your code and it), a `Write` woken by a window
  that a user-written device opens in a callback, a context deadline or
  other timer, a file system call that isn't on a file (`Rename`,
  `Remove`, `Mkdir`, `Stat` of a path), a `dst.Call`'s injected latency
  and a `Select` that waits on a reply (it shows no object), and an EOF
  after a peer's process died with no `Close` seen. Those say only
  "a callback of" the host's devices (the kit can't say which device) or "a timer", and a link the kit can't be sure of says "unknown" or "probably"
  with the reason, never a guessed writer. A bundle written before links
  has none: `dst replay` writes a new one.
- **A network whose accepted connections report other addresses than
  their dialers' isn't paired** (`[::]:7000` for `kv:7000`), so its reads
  are "unknown" (the Net contract suite's `net/addrs-pair` says it), and
  a device whose `LocalAddr` or `RemoteAddr` waits breaks the rerun with
  links (`net/addr-getters-quiet`): the bundle is then written without
  them, and says so. `goto waker` stops at the start of the writer's
  step, not at its `Write` line: `next` there.
- **A watch change inside step 1 is not logged.** The first look at a
  watch is its baseline. A watch registered late has its baseline at its
  first look.
- **A debug binary is built without optimisations** (`-gcflags=all=-N
  -l`), so that variables show. The run's steps are the same, but the
  first build recompiles the standard library, which takes seconds.
- **An edited program is caught, not followed.** The drift check refuses
  a replay whose decisions differ from the bundle's, and names the first
  step that differs. You can't debug an old bundle on new code. *Fix:*
  run the seed again to get a new bundle.
- **It needs the bundle, Delve 1.27.2 or newer, and a module that builds
  the test** (`-dir`).
- **`dst why`'s curve is rough.** Each point is a share of 16 futures,
  about ±0.12 near one half, so a slow rise wobbles. *Fix:* `-k 32`, at
  twice the runs.
- **`dst why` costs runs as long as the seed's.** Chapter 6's seed takes
  504 runs in about 8 s on 8 cores; a seed of 10 million steps takes
  minutes. *Fix:* `-k 8 -grid 8`, `-trials 16`, or `-when-only`.
- **A single change is tried, never two.** A failure that needs two
  changes at once (two orders, or a fault and an order) reads "needs more
  than one change". *Fix:* replay a path that passes on this path only,
  or one of the changes, and ask `dst why` about the run that still
  fails.
- **A swap doesn't pick a `select`'s case.** A select with several ready
  cases draws its case from the same stream as the scheduler, so a case
  override would be the same kind of change; none of the windows
  measured had a select with two ready cases, so it isn't built yet.
- **Goroutines woken by timers at one instant don't race.** Each runs
  before the next timer fires, so there is no swap between them, nor a
  fork that orders them differently.
- **Under PCT, futures keep the priorities.** Half the seeds are
  scheduled by PCT, whose priorities are drawn when each goroutine starts
  and kept by a fork. The curve then rises where the goroutines start,
  and a future after a swap keeps the order the priorities give, so "avoids
  it" means "avoids it under these priorities". `dst why` searches from
  the rise on to the failure for those seeds.
- **The search is capped.** At most 64 single changes (`-trials`), drops
  first, then swaps where the curve rose most. A long rise (PCT, or a slow
  rise in a long run) has more; the output says how many it tried of how
  many.
- **The window is where the failure became certain, not always its
  cause's step.** A fork keeps what was armed at its step (the next
  fault's timer, a message in flight), so the event that carries the
  failure out can come just after the window. `dst why` prints the first
  fault after it.
- **Dropping a call fault moves more than dropping a fault event.** The
  fault's own draw is made, but the device never sees the firing, so the
  draws it would have made for the effect aren't; the run after it
  differs through those too.
- **Fault points aren't numbered.** `dst.Inject` and `dst.Buggify`
  decisions aren't fault events or call faults, so "what it needs" can't
  name one. A per-call class switched off is the weaker probe it prints.

## Overhead in production

In production, each dst primitive is the standard one behind an inlined
branch, with the same allocations. Uncontended `Mutex`, `RWMutex`,
`WaitGroup` and `Once` are within noise of `sync`. A channel round trip
takes about 268ns, against 247ns for a plain channel. The exceptions:

- A `Timer` or `Ticker` makes one more small allocation.
- `Cond.Signal` and `dst.Call` add one call frame (about 1.3ns).
- `dst.Select` uses reflection, so it takes about 290ns against 53ns for
  a native `select`. Use `dst.Select2` or `dst.Select3` (about 61ns) on
  hot paths.

Details are in [Performance](/reference/performance).
