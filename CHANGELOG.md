# Changelog

## v0.4.0 (2026-12-23)

No name was removed or changed: code that builds against v0.3.0 builds
against v0.4.0, in all four modules. What a test finds, and what some
programs may do in a simulation, did change: read "When you upgrade".

The short of it:

- **Time passes while code runs**, so a lease can run out between a check
  and the act it guards. `dst.Work` marks the slow parts.
- **More bugs found**: data races (`-dst.race`, under `go test -race`), lock-order inversions,
  leaks and use after close, each off by default; and, always, lost
  wake-ups and `TryLock`'s other answer.
- **Time-travel debugging**: `dst explain`, `dst debug`, `dst why` and a
  timeline you can step through, on any failing seed.
- **Closer to the real thing**: locks, channels and timers are now checked
  against real Go over 1,000+ generated programs, and `dsthttp`,
  `dstgrpc`, the disk and the network had many differences fixed.
- **`dstmigrate` checks what it writes**, and `dstlint` finds many more
  ways out of the simulation.

The detectors and time-travel debugging are experimental: they may change
in any release.

### When you upgrade

- **Every seed plays a different run than in v0.3.0.** Corpus entries and
  bundles still load; an entry may no longer reach the bug it was saved
  for. Seeds and rates written in your notes need measuring again.
- **A test that asserts an exact simulated time** (`elapsed == 100ms`)
  fails in some seeds. Accept a later time, or set `Options.ExactTime`.
- **These used to pass while testing nothing, and now fail**, saying what
  to do instead:
  - a `Select` case on a native channel (`dst.RecvOnly`);
  - a name in `Options.Faults` that is no fault's;
  - `Options.Points` with no fault point enabled;
  - an interceptor given to `dstgrpc` with grpc's own option;
  - a client `RoundTripper` that sends through an `*http.Transport`;
  - a gRPC content subtype other than proto.
- **A simulated server on `localhost` is reached from its own host only.**
  Listen on `:port` to serve the others.
- **A write through an `O_SYNC` handle makes only itself durable**, not the
  file's other unsynced writes ([o-sync]): this law promises less than it
  did, because Linux does.
- **`dstmigrate` exits 1** when what it wrote doesn't compile, and 3 when
  only `__w` places are left to wire. Both were 0.
- **`dstlint` reports more**, so code that was clean may not be.
- **`dst replay` doesn't run a bundle** of a test given flags of its own or
  `-ldflags`: their values aren't kept, as they can be secrets. It prints
  the command to run.
- **In production**, three things differ: the network helpers
  (`dst.CloseWrite`, `SetNoDelay` and kin) reach through a wrapper's
  `Unwrap`; `dst.DialTimeout` with 0 means no timeout on a network of your
  own; and a very short `Cond.WaitAsFor` no longer hangs.

### Features

- Time-travel debugging, experimental. A run is its own recording, so a
  failing seed can be stopped at any moment, in a sweep that records
  nothing. You get four tools and a way to name a point:
  - **Moments** name a point by what happened: `fail`, a step, `t=12ms`,
    `fault 4`, `fault c4` (a per-call fault), `log "text"`, `mark "name"`,
    `watch name`, `prev G`, `next G`, `waker`, `wake-step`, `+3`, `-1`.
    `Harness.Watch(name, fn)` follows a value and logs each change in a run
    that records events.
  - **`dst explain DIR MOMENT`** prints the cluster there: each goroutine's
    wait and what woke it, the faults in effect, each component's
    `Describe()` and the watches (`-json` for an agent). A goroutine woken
    by the network or a disk is told the causal waker, "last woken by bytes
    120-183 of kv:7000 -> test:40064, written at step 18190 by kv/...#1126",
    also for an EOF, a reset (with the call fault that fired in it), a
    datagram, an `Accept`, a `Dial`, a deadline and a file call, and says
    "probably" or "unknown", with the reason, wherever it can't be sure.
    `dst trace` takes `-at`, and moments in `-from` and `-to`.
  - **`dst debug DIR [MOMENT]`** starts Delve on a debug build of the test
    at the moment, in your code, with `where`, `goto MOMENT` and `watches`,
    goroutine labels (`goroutines -l`), and `-print`, `-script` and
    `-vscode` (the variables the test read are named in each).
  - **`dst timeline DIR -serve`** serves the timeline page on 127.0.0.1
    with a step slider and a panel that shows `dst explain` at each step;
    click an event, a fault (a call fault's too) or a waker to go there.
  - **`dst why DIR`** forks the run at steps (16 futures each, fresh
    randomness from the step on) and prints when the failure became certain
    (a curve and a window of steps, with its events), which numbered faults
    it needs, and what single change avoids it: each drop of a fault and
    each swap of the goroutine that takes a step, tried with every other
    draw kept, checked against luck ("avoids it", or "passes on this path
    only"; "needs more than one change" when it tried them all and none
    passes, else how many it tried of how many). Each prints the path that
    replays it. `dst why` first replays the failing path and refuses, as
    `dst explain` does, when it isn't the bundle's run. "What it needs"
    looks at the faults that take effect once others are dropped (up to
    three rounds) and says "not settled" rather than "none" when they keep
    coming; it counts the firings of fault points (`dst.Inject`, `Buggify`,
    `dst.Call` points), which it can't drop yet, instead of saying the run
    fails without any fault. A moment for an event in the run's last step
    (`fault c1`) resolves to that step's start, with a note, so the
    commands `dst why` prints always work.
  - `dst why` says only what its runs show: a window whose faults "what it
    needs" shows aren't needed says so and drops "look there"; a window at
    the run's setup prints the seed's configuration, not the spawns;
    "certain from the start" counts the futures forked at step 0 and says
    it is about this seed's configuration; a curve that falls later is "not
    stable across futures", names no window at a dip and calls a window
    before a fall weak; under race detection it says the futures are noisy;
    a run where every future fails says so and tries no change. It prints
    progress about every 5 s, and stops at a wall budget (`-wall`, 3
    minutes) with each part marked complete or not and the command that
    continues.
  - A failing seed's bundle names the environment variables its test read
    (never their values); the seed's `replay:` line starts with `NAME=…`
    for each that was set; `dst explain`, `dst debug` and `dst why` stop
    with a plain message when one differs. A replay that no longer plays
    the bundle's run (an edited program, or a variable of another value) is
    refused, naming the first step that differs. The test binary is cached
    in the bundle by a hash of everything it is built from (cgo and C
    sources, embeds, `GOEXPERIMENT` and the toolchain settings included).
  - New test flags: `-dst.at`, `-dst.athash`, `-dst.momentsfrom`,
    `-dst.from`, `-dst.why`, and `-dst.breakat` takes a moment. The bundle
    gets `links.tsv.gz`, which holds the wakers across hosts. `devicetest`'s
    Net suite has `net/addrs-pair` and `net/addr-getters-quiet`. Sweeps
    record nothing and no seed's run changes. Guide: Time-travel debugging;
    internals: How time-travel debugging works.
  - What `dst explain`, `trace` and `debug` say is worded to be true and
    short: at a moment before the failure, the failure is "the run fails
    later, at step N" with its first line; a `Final` check's or a
    detector's step is said to be the check's; a linearizability report is
    cut to the operations around the violation; a partition is one line;
    a watch the runner turned off says so; a watch's run of changes is one
    line; "look first" for a race, lock-order or leak report is the sites
    it names; a callback's wake is worded once for both views ("a callback
    of the devices on app"); `prev "name with space"` takes quotes;
    `dst debug -print` warns when the environment differs; Delve's colours
    are off when the output isn't a terminal.
- Swap forks, experimental: a path's `@S="G"` (`Path.Swaps`, `Swap`)
  runs goroutine G (named as the timeline names it) at step S instead of
  the one the run picks, and changes nothing else: the scheduler's draw
  is made as it would have been (under PCT, the priorities stay). A
  goroutine that can't take the step, or a step that never comes, fails
  the run as misuse. Replay lines quote such paths for a shell, a quote
  in a name included. `FaultEvent.Step` is the step a fault event fired
  in. A bundle's step list writes the woken goroutines' names quoted
  (names may hold spaces); `dst` reads both forms, an earlier release's
  bundles included. The workerpool example has `TestPlanted`
  (`WP_PLANT=AddInWorker`).
- Call faults: every firing of a per-call fault (a device's
  `env.Happens` answering yes, built-in or your own) is numbered in its
  own sequence, logged as `inject: call fault N at T: NAME on COMPONENT`,
  listed in `Result.CallLog` (in a run that records its events, and
  `dst why`'s; a sweep's results keep none), named by the moment `fault cN`, and dropped
  by a path's `~cN` (`Path.DropCalls`): its draw is made and `Happens`
  answers no. Fault events keep their numbers, and no seed's run changes.
- Race detection, experimental and off by default (`Options.Race`,
  `-dst.race`, under `go test -race`): a simulated run's data races are
  reported as Go's race detector reports them on the real program, and
  the simulation's own (scheduler, devices, harness) aren't. The
  scheduler's hand-offs are hidden from the race detector and Go's own
  happens-before edges are added back (channels, select, locks,
  `WaitGroup`, `Once`, `Cond`, `Pool`, timers and their channels,
  contexts, goroutine starts, I/O through the World). Each worker judges
  its reports by whose code made each access: device code (the built-in
  devices, user-written ones, named devices and fakes behind `dst.Call`,
  all alike), the kit's, the test files', or the program's. A kept race
  fails the seed with a `RaceError`, kind `race`, joined after the seed's
  own failure and the other detectors' findings. Each seed runs twice in
  its worker: a race pass without the checks between steps, whose races
  fail the seed, and an invariant pass as without race detection. The
  run is unchanged: same seed, same steps, on or off. A replay line asks
  for `-race`; a sweep prints one summary line. Without `-race`, or with
  seeds in the test's own process, it is off and the test logs why. The
  device contract (guide: Bringing your own filesystem or network) lists
  what a device or fake must do; `devicetest.FS` and `devicetest.Net`
  check in a `-race` build that a device hides no race between two
  callers (`fs/race-between-calls`, `net/race-between-calls`). Guides:
  Race detection, How race detection works.
- `dst.Callback(ctx, fn)`: a fake runs a function of the program's (a
  visitor, a writer, a watch callback) inside its `dst.Call` operation
  through it, so race detection judges it as the program's code. In the
  real World, and without race detection, it calls `fn` and does nothing
  else.
- Leak tracking for fakes and user-written devices: `dst.Opened(w, kind,
  name, v)` registers a resource a fake hands out, and the `dst.Tracker`
  it returns takes `Use` and `Close`; the resource gets what a file gets
  (unreachable-while-open, `LeaksAtExit`, crash drop, use-after-close,
  the same report). Inside a `dst.Call` it belongs to the caller, on
  whichever host the fake's work runs, and is registered only when the
  call hands its result over (an inner call's resources move up to the
  outer one). A device registers through its own `sim.Env` World as well
  as a process's. Off, or in the real World, it costs
  nothing and allocates nothing; a `dst.Call` with no detector on is
  unchanged. A leak report's first line now reads "leak: 1 handle
  dropped while open (nothing can close it); first: ..." (singular and
  plural agree, `Signature` folds them).
- Lock-order-inversion detection, experimental and off by default
  (`Options.Lockdep`, `-dst.lockdep`): a seed whose goroutines took two
  locks in opposite orders fails at its end with a `LockOrderError`
  (kind `lockorder`), naming each order's first site -- a deadlock
  another schedule could reach. The run itself is unchanged: same seed,
  same schedule, on or off. A finding's text names functions and
  file:line, never addresses, so the same seed's finding is identical
  in every process; each sweep prints a one-line summary of its
  detection, and a seed whose lock graph reached the detector's cap says
  so -- in the sweep's output, whether it found anything or not -- while
  the cap alone never fails a seed. The cap (32768 orders a run by
  default) is the sweep's `Options.LockdepMaxOrders` (`-dst.lockdepmax`),
  and the cap's note names the knob. `Options.LockdepExcuse` quiets the
  cycles an API contract keeps apart: each entry names the cycle's
  functions (joined by ` <-> `), and excuses a cycle only when both ends
  of every one of its orders' recorded pairs match -- where the held
  lock was taken, where the new one was -- so an excuse never hides a
  different path to the same order, nor another cycle the same orders
  close: the entry must cover every order between the locks the new
  order can close a cycle through, not only the cycle found; excused cycles are counted in the summary, and an entry that
  excused nothing in any seed is reported once as stale. A cycle's
  finding starts at the edge whose site reads smallest, so one cycle has
  one signature whichever lock a seed took first, and the same cycle taken
  by several processes or by restarted incarnations is one finding.
- Lock-order and leak detection can fail the same seed: both findings
  show in the one error (the seed's own failure first, then the
  lock-order findings, then the leaks), `errors.As` finds each type, and
  the kind and signature are the same in the process and across a
  worker's pipe.
- Leak detection (experimental): `Options.Leaks` / `-dst.leaks` fails a
  seed (kind `leak`, `*dsttest.LeakError`) for handles a process
  dropped while still open; `Options.LeaksAtExit` / `-dst.leaksatexit`
  also fails it for handles still open at a clean exit. A leak is judged
  at the seed's end and at the end of every process incarnation, so a leak
  before a restart, an exit or a crash is reported. The replay line
  carries the flags a run had by flag. Judging runs two full garbage
  collections at each incarnation end with handles open, which empty
  `sync.Pool`s: code that depends on pool contents can take another path
  with it on (`-dst.freshpools` makes the run repeatable). Guide: Leak
  detection.
- Use-after-close recording (experimental): `Options.UseAfterClose` /
  `-dst.useafterclose` records a call that starts on a handle another
  goroutine already closed, a double `Close`, and same-goroutine uses
  (counted apart), with the closing and using sites. It never fails a
  seed and never changes its Kind or Signature; the sweep's summary and
  `-dst.json` (`use_after_close`) carry the counts and sites. `Sweep`,
  `Explore` and `Plants` print the leak, use-after-close and lock-order summary lines (Plants without the stale-excuse note, which a per-plant sweep can't judge)
  and write `-dst.json`'s records, as `Run` does (they wrote nothing
  before); the seed records gain `use_after_close` and the failure kind
  `leak`, both additions, so `JSONSchema` stays 2.
- `dst.Work(w, name, typical)` marks work that takes noticeable time in
  production, such as a merge or a compression: in a simulation other
  goroutines, deadlines and crashes land during it. It does nothing in
  production, and moves no seed's history unless it is called.

### Fixes

- **Simulated time can pass while code runs.** The clock moved only when no
  goroutine could run, so a lease never ran out between a check and the act
  it guards, and a second request never arrived in the middle of the first.
  In half the seeds it now also moves a little during the fault phase while
  goroutines work. A test that asserts an exact time (`elapsed == 100ms`)
  fails in some seeds: accept a later one, or set the new
  `Options.ExactTime`.
- **Timers due at the same moment fire in an order the seed picks**, and
  the goroutine one wakes may be under way when the next fires. They fired
  in the order they were set, each goroutine running until it waited, so
  goroutines that woke together never raced.
- A seed's history no longer depends on the garbage collector when a
  goroutine polls an atomic on its own stack: the variable's address, which
  moves with the stack, decided when it counted as a spin.
- A loop that polls no longer jumps to the next timer, however far off, on
  the fourth read of an atomic or the first lone `w.Yield()`: time creeps
  on. One that waits for some
  milliseconds to pass with `w.Gosched()`, a lock or `w.Since` alone now
  ends; it ran into the step limit or the watchdog, as a wait of minutes
  still does.
- `dsthttp` and `dstgrpc` clients return the context's error when a
  request's deadline passes. The connection's own deadline, due at the same
  moment, could show as an I/O timeout or `Unavailable`.
- `fault.With(faults.HostPowerLoss(), faults.LinkCut())` enables faults by
  their functions, which the compiler checks. Names still work.
- **Every seed's history changes** with these, once: a recorded failing
  seed no longer replays the same run. The golden is re-recorded.
- A simulated `RWMutex` now takes turns as Go's does: an `Unlock` lets in
  every reader that waited before the next writer. A waiting writer went
  first, so a stream of writers could starve a reader, which Go never
  does. A goroutine killed while it waits for one no longer holds up the
  others. The history of a seed whose goroutines contend for an `RWMutex`
  may change (the pinned histories didn't).
- `dst.Cond.WaitAsFor` could hang forever in production when the wait was
  very short (about 20µs or less): its timer could fire before the wait
  had begun.
- A name in `Options.Faults` that is neither a fault's nor that of a fault
  point some seed reached fails the sweep, and says which fault it looks
  like. `fault.Enable("host.powerloss")` used to run with no fault at all,
  and pass. A replay of one seed (`-dst.seed`) never fails for it.
- Fault points can be enabled by name (`fault.Enable("objstore.put")`,
  `"objstore.*"`) and turned off by name, as the docs said: both were
  accepted and did nothing.
- `Options.Points` with no fault point enabled fails every seed, instead
  of being ignored.
- Code `dstmigrate -world 'T=$.w'` adds a World field to reads it as
  `dst.Or(t.w)`, so a zero `T`, or one made by a caller that knows nothing
  of the field, works in production as before. It read `t.w`, and
  panicked.
- **A simulated `Select`, `Select2` or `Select3` with a case on a native
  channel (`dst.RecvOnly`) fails the run** with an `EscapeError` naming
  the line. The case used to be never ready, silently, even with a value
  waiting. A test that passed with such a dead case now fails: make the
  channel with `dst.MakeChan`, or fake the library that hands it out.
- **A passing `Run` logs what it can't have tested** (with `-v`): the
  enabled faults that fired in no seed, and that no behaviour was
  declared with `h.Sometimes`. It never fails a test; a shard of a sweep
  logs neither.
- `points.latency` counts its firings as `fault: points.latency`, as the
  other faults do, so `h.Sometimes` can require it.
- `dst` builds again on `wasip1/wasm`, Plan 9, Solaris, AIX and OpenBSD.
  CI builds what production links on every target it doesn't run.
- A goroutine the World didn't start that goes on using a connection, a
  file, a device or the World past the run's end no longer crashes the
  test process with a nil pointer. A run it had used is left whole; one it
  first uses later answers that its sockets and files are closed.
- A goroutine parked for good keeps less of a finished run alive: not the
  runner's callbacks, nor what they close over.
- On Windows, names built with `filepath` reach simulated disks with
  slashes, a test's own disks included.
- A real data race in the scheduler's stall watcher: naming a task in a
  stall warning read the machine count while the running task could be
  making a process, so `go test -race` could report it after a slow step
  followed by a new process. The count is now an atomic; warnings read
  the same and name tasks the same way, and no seed moves.
- The `dst` network helpers (CloseWrite, CloseRead, SetLinger,
  SetNoDelay, the SetKeepAlive family, SetReadBuffer, SetWriteBuffer,
  the UDP read/write helpers, SetAcceptDeadline) checked only for the
  method on the conn, listener or packet conn itself. A user wrapper
  with an `Unwrap() any` and no methods of its own got
  `errors.ErrUnsupported` even when the conn it wrapped had the method.
  They now fall back to `dst.As` and reach the first `T` in the Unwrap
  chain, direct assertion first (`[as-unwraps]`). This can change an
  adopter's run with every tracking option off: a call that used to
  return `errors.ErrUnsupported` now reaches the wrapped conn's method.
- A seed that failed on its own and also made a data race in a worker
  process reported only the race. The `RaceError` now wraps the seed's
  own failure: `errors.As` finds both, and the message shows both.
- Worker processes leaked the `t.TempDir()` directories of the tests they
  ran (a worker ends with `os.Exit`, which skips the testing package's
  cleanups). A worker process's TMPDIR is now its own directory, removed
  when the worker exits, however it exits.
- `dst.Buggify`, `Inject`, `Call` and `Step` called by several goroutines
  the simulation didn't start could crash the test process with
  "concurrent map writes". They now fail the run and name the misuse, as
  other World calls do.
- `dst.DialTimeout` with a timeout of 0 failed at once in a simulation, and
  on a real World with a network of your own. As in `net`, 0 now means no
  timeout.
- A simulated host that lost power sent a reset for each connection waiting
  to be accepted, so a client of a busy server learned of it at once. It is
  now silent. `devicetest.NetLifecycle` checks this, and that a killed
  process resets such connections; `examples/systems/hubnet` ended them
  with EOF and now resets them.
- A simulated server listening on `localhost`, `127.0.0.1` or `::1` was
  reachable from other hosts. Now only its own host reaches it: a dial from
  another is refused, a UDP socket so bound gets none of their datagrams,
  and it cannot send to them. Listen on `:port` to serve other hosts.
  `devicetest.NetLifecycle` checks a network for this.
- The simulated disk could lose a durable file in a crash: moved out of a
  directory that was then removed and made again, it was gone once a
  `Sync` made the removal durable and not the move. A durable removal of
  a directory now keeps the moves and removals that emptied it. With
  `disk.dirs-unordered`, a crash without a `Sync` could do the same.
- A write to a file opened with `O_SYNC` or `O_DSYNC` made all of the
  file's unsynced writes durable, so a crash never lost a record written
  through another handle before a synchronous commit mark. It now makes
  durable only the pages it wrote to and the file's size, as Linux does
  (with `disk.fsync-strict`, only its own bytes).
- A write inside a range reserved with `dst.Preallocate` could fail with
  `ENOSPC` on a full disk, against its promise. The simulated disk now
  holds the reserved space, and `dst.FreeSpace` counts it.
- A sweep cut by the test's deadline reported healthy seeds as hung: their
  workers were ended at about the time the sweep stopped starting seeds.
  Workers now run past that, and a seed still running when its worker is
  ended counts as not run, and is named, unless it had run long enough to
  have hung.
- A large sweep slowed down per seed: handing out a seed copied and searched
  all those still waiting. 40,000 cheap seeds took 40 s on 4 workers, and
  now take 5 s. Seeds run and are reported in the same order.
- A failing seed's replay line could pass when pasted: it left out
  `-dst.strict`, `-dst.freshpools`, `-short`, the test's own flags, `-race`
  when race detection was off, `-ldflags`, `-asan` and `-msan`. It carries
  them now, the test's flags after `-args`, and `dst debug` passes them on.
  A variable the test read is now written `NAME="${NAME?}"`, not `NAME=…`:
  pasted, it takes the shell's value instead of setting the variable to
  `…`, and fails where it is not set. A Bazel line has `--test_env=NAME`.
- Replaying a failing seed (`-dst.seed`, `-dst.path`) wrote no bundle, so
  `dst explain` and `dst why` could not be used on it. It writes one as a
  sweep does, and says where. `dst replay` writes none.
- A bundle holds no value of your test's own flags or of `-ldflags`, which
  can be secrets and which the new replay lines put in it: it records their
  names. `dst explain` says to give them again, `dst replay` does not run
  without them, and the commands that run the test binary warn. The line
  printed to the terminal keeps the values.
- A seed ended at the deadline after running longer than the others was
  said to have hung. A healthy seed that only needs longer looks the same,
  so the failure now says it hung or needs more time than it had, and how
  long it ran.
- A variable the test read whose name a shell cannot assign was left out of
  the replay line without a word. The report, `dst explain`, `dst replay` and
  `dst debug` now name it.
- `dsthttp.Client` keeps a client's own `RoundTripper` in a simulation; it was
  replaced, so authentication and retry middleware never ran. One that sends
  through an `*http.Transport` now fails the run: build it over
  `dsthttp.Transport(w, base)`.
- A simulated server's `WriteTimeout` ends a response the handler didn't
  `Flush`: it was sent however late. A write that hits it ends the request's
  context. A connection closed with no answer is `io.EOF` to the client, as
  in net/http.
- In a simulation `dsthttp.Close` cuts the connections being served at once.
  It only expired their deadlines: the client heard when the handler returned,
  and a stream under a `WriteTimeout` ran on to its end. A handler's
  `http.ResponseController` `Flush` now reports a failed write.
- In a simulation a client's `Timeout` covers the whole request. It started
  again at each redirect.
- A simulated `dsthttp.Serve` returns as `Shutdown` or `Close` begins, as
  `Serve` does; it waited for the handlers, so a program that exits on
  `Serve`'s return without waiting for `Shutdown` passed.
- In a simulation, cancelling a streaming `dstgrpc` call ends the server
  handler's context. It never did, so a subscription ran on after its client
  left. The client's `CloseSend` now returns nil, as gRPC's does.
- A simulated `dstgrpc` handler's context has the client's `peer`,
  `:authority`, `user-agent` and `content-type`, and `grpc.Peer` is filled
  in. All were missing.
- A simulated `dstgrpc.NewClient` fails, and `NewServer` panics, on an
  interceptor given with grpc's own option (`grpc.UnaryInterceptor` and
  kin): it was ignored, so a test passed without it ever running. Use
  `dstgrpc.UnaryInterceptorOption` and kin, which `dstmigrate` writes.
- Race detection no longer reports data races inside `dstgrpc`, which failed
  any simulated run with two calls at once. A `dstgrpc` seed may replay
  differently.
- A simulated `dsthttp` client with a `Timeout` panicked on a
  `RoundTripper` of its own answering with no `Body`, or with nothing;
  both are now what `net/http` makes of them.
- A simulated `dstgrpc` handler blocked in `SendMsg` when its client
  cancels gets `Canceled`, as from gRPC; it got the network's error.
- A simulated handler's request context ends when a read of its request body
  fails, as in `net/http`: the server was closed, the client went away or
  `ReadTimeout` passed.
- A simulated `dstgrpc` server's `Stop` missed a call that was just
  arriving: its handler began after the `Stop` and was never told to end.
- A simulated `dstgrpc` call sends `grpc.CallAuthority` and
  `grpc.CallContentSubtype("proto")`, which it ignored. Another content
  subtype now fails the call: a simulation marshals only proto.
- `dstmigrate` could leave code that didn't compile and exit 0, on this
  platform or, through files their build constraints left out without a
  word, on another. It now names each such file, type-checks what it wrote
  (tests included, for the platforms those files build on) and names every
  place that doesn't compile. It exits 1 then, and 3 when only the `__w`
  places are left to wire.
- `dstmigrate -world-param` passed the World to calls it had not changed
  the signature of: to a function that declares `w` already, and to
  `os.Open` and the `dst.Open` it becomes for `-world-param Open`.
- `dstmigrate` retyped a channel that shares a `select` with a send on a
  channel it had to leave raw (a named channel type with methods), which
  did not compile, and gave a wrong reason. Those channels now stay raw
  too, and the report says why.
- `dstmigrate` wrote code that didn't compile where a file imports a
  package under another name (a `select` receiving `*pb.Msg`, or both
  `html/template` and `text/template`), and where a variable or parameter
  is named `dst`, as `io.Copy`'s are. It now names types as the file
  does, and renames such a variable (and says so).
- `dstlint`'s `map-order` missed a range over `maps.Keys`, `maps.Values`
  or `maps.All`, also through `slices.Collect`. A sorted one stays quiet.
- `dstlint` said nothing about many ways to reach the real network, disk,
  processes and clock: `tls.Dial`, `syscall.Open`, `os.StartProcess`,
  `sql.Open`, `smtp` and `rpc` dialing, `http.ServeFile`,
  `template.ParseFiles`, a `ReverseProxy` with no `Transport` and more
  (see the substitutions page). `dstmigrate` names them too.
- `dstmigrate` kept a channel raw when it was handed to any function of
  another package, so one `log.Println(c)` left it unmigrated, with a false
  reason. Only a parameter declared a channel counts now.
- `dstmigrate -world-field` wrote `__w` in every method of the config type
  it added the field to. Methods now read it as `dst.Or(c.World)`.
- `dstmigrate` changed the type of exported channels without a word. It now
  names each, since callers, and interfaces that ask for the channel, see it.
- `dstmigrate` deleted a comment between `select {` and its first case.
- `dstmigrate` gave no reason for the `__w` it writes in a package-level
  variable (`var now = time.Now`), and `dstlint` told you to "use nothing
  in the World stands for it".
- `dstmigrate` left `ctx.Done()` where the channel it goes into was
  retyped (a `return`, a field, an argument), which didn't compile. It
  becomes `dst.Done(ctx)` there.
- `dstmigrate` rewrote operations on a channel type another module
  declares (ginkgo's `Done`) into methods that type doesn't have. They now
  stay raw, and are reported.
- `dstmigrate` reported a cgo package that cgo couldn't run on as broken by
  the migration (or as broken before it). It now says the package was not
  checked.
- `dstmigrate` run on several packages treated a channel of one as raw in
  the others, though it retyped it, so they did not compile. They now agree.
  A package left out of the run still can't use such a channel: the error
  now says to migrate both in one run.
- `dstmigrate` left a `__dstNoElse()` in the code of a `select` whose
  `default` holds only a comment.
- `dstlint`'s `map-order` missed a slice filled from a map and then ranged
  over, and World operations made through an interface.
- A `TryLock` or `TryRLock` never failed against a goroutine whose locked
  section did nothing another could see, so the code for a taken lock went
  untested. It may now fail if the lock was held at any moment since the
  goroutine came to the call, as in Go.
- The classic lost wake-up was never found: a `Cond.Signal` or `Broadcast`
  sent without the lock, just before a goroutine that has checked its
  condition begins to wait. Such a signal can now miss it, as in Go. One
  sent under the lock, or after changing the condition under it, never
  does. A verbose run (`-dst.v`) says when one was missed. Seeds and paths
  of programs that do either may play differently.

### Laws

798 laws, from 543: 255 added, none retired.

Two promise less than they did:

- **`o-sync`**: a write through an `O_SYNC` handle makes durable what it
  wrote, no longer the file's other writes.
- **`heap-limit`**: a seed whose memory grows past the limit, by less than
  half of it, can go unfailed if its worker process held garbage before
  the run.

Reworded, to promise more, name a new case or give new numbers:
atomic-skip-when-alone, atomic-spin-progresses, capabilities,
crash-is-silent, dst-flags-forwarded-or-refused, flags-escapes,
flags-map-order, hung-seed-says-so, hung-worker-is-one-job, path-roundtrip,
points-overrides-not-dropped, replay-command, server-options-modelled,
steps-locate-difference, sweep-honours-deadline, worker-races-reported,
yield-waits-for-progress.

Added, by package:

- **`cmd/dst`** (24): callback-wake-worded-once, debug-binary-keeps-names, debug-delve-version, debug-no-colours-off-terminal, debug-print-warns-on-env, debug-session-real-delve, debug-session-step-is-true, debug-starts-delve, env-checked-before-replay, env-set-by-test-not-asked, explain-condenses-truthfully, explain-end-reports-look-at-their-sites, explain-events-say-their-kind-once, explain-failure-says-where-it-is, explain-groups-and-shortens, explain-moment-detects-drift, explain-moment-is-the-step, explain-says-just-after, replay-fails-as-bundle, timeline-serves-explain, trace-says-datagrams-are-not-events, trace-takes-moments, why-detects-drift, why-explains-the-seed
- **`device/devicetest`** (2): fs-race-between-calls, net-race-between-calls
- **`device/simdisk`** (2): preallocate-reserves, removal-keeps-moves
- **`device/simnet`** (1): loopback-is-local
- **`dst`** (31): callback-off-free, callback-program-code, dial-timeout-is-net, links-no-schedule-change, links-zero-cost, native-select-fails, opened-at-exit, opened-crash-drops, opened-delivery, opened-device-world, opened-leak-reported, opened-no-run-change, opened-off-free, opened-owner, opened-parity, opened-race, opened-site, opened-tiny, opened-uac, race-fake-is-device, race-pool-edge, race-wrapper-io, race-wrapper-path, rw-readers-then-writer, sync-matches-go, timers-match-go, try-may-find-it-held, unlocked-signal-may-miss, wait-for-returns, work-keeps-busy, work-real
- **`dstlint/cmd/dstmigrate`** (14): added-field-nil-safe, cgo-unchecked, checks-output, done-into-retyped, ignored-files-reported, keeps-select-comment, migrates-together, names-dont-collide, outside-chan-types, raw-with-its-select, reports-no-world-form, takes-chan-params, warns-exported-channels, world-field-methods
- **`dsttest`** (87): at-detects-drift, at-is-the-step, breakat-state-per-run, breakat-takes-moments, bundle-names-env, call-fault-drop, call-faults-numbered, debug-detects-drift, debug-labels-in-simulation, debug-step-is-true, debug-stops-in-your-code, debug-where-is-the-step, empty-sweep-noted, env-capture-bounded, env-per-test, env-set-by-test, exact-time, fault-names-checked, faults-on-time, findings-join-in-order, late-callers-survive, leak-no-schedule-change, leaks-at-exit-reports, leaks-crash-quiet, leaks-deterministic, leaks-joins-seed-failure, leaks-report-caps, leaks-unreachable-while-open, lockdep-callback-releases, lockdep-cycle-canonical, lockdep-excuse-every-site, lockdep-excuse-malformed, lockdep-excuse-passes, lockdep-excuse-stale, lockdep-fake-like-program, lockdep-holder-ends, lockdep-joins-seed-failure, lockdep-kills-drop-state, lockdep-no-lock-retention, lockdep-no-schedule-change, lockdep-per-process-graphs, lockdep-reads-are-locks, lockdep-recursive-read, lockdep-repeat-capture-free, lockdep-report-caps, lockdep-reports-inversions, lockdep-searches-new-edges, lockdep-service-host-separate, lockdep-shared-reads, lockdep-stable-text, lockdep-tryleaves-no-edge, lockdep-unlock-by-other, one-replay-one-run, path-clone-keeps-all, path-text-replays, race-bundle-failure, race-gorace-pinned, race-history-zero, race-log-offset, race-mark-bookkeeping, race-retire-kept, race-switch, race-testing-field, race-two-pass, race-verdict, replay-writes-bundle, timeline-names-call-fault, uac-reports-not-fails, uac-shutdown-quiet, watch-changes, watch-first-look-is-baseline, watch-is-deterministic, watch-names-are-checked, watch-never-fails-the-run, watch-not-in-sweeps, why-calllog-when-needed, why-certain-from-the-start, why-change-names-the-pair, why-changes-avoid, why-needs, why-needs-own-faults, why-needs-points, why-never-certain, why-same-way, why-wall-budget, why-window-holds-the-plant, why-window-names-what-matters
- **`integration/dstgrpc`** (3): client-cancel-ends-handler, plain-interceptor-refused, server-knows-the-caller
- **`integration/dsthttp`** (4): client-transport-kept, close-cuts, serve-returns-on-shutdown, write-timeout-ends-response
- **`internal/bundle`** (4): bundle-withholds-values, call-reply-named, reset-named-once, woke-names-read-back
- **`internal/devtypes`** (1): device-types-wrapped
- **`internal/execution`** (3): dispatch-is-constant, race-log-required, worker-tempdir-cleaned
- **`internal/injector`** (1): race-kit-callbacks
- **`internal/links`** (8): links-bounded, links-datagrams, links-eof-reset, links-name-the-write, links-never-guess, links-opaque-wake, links-own-io, links-port-reuse
- **`internal/modelprobe`** (5): race-behaviour-same, race-device-paths-same, race-stacks-same, race-steps-same, race-wrapper-paths-same
- **`internal/moment`** (5): moment-last-step, moment-names-its-step, moment-never-guesses, moment-quoted-goroutine, waker-crosses-hosts
- **`internal/points`** (1): work-varies-by-seed
- **`internal/racecorpus/corpus`** (1): race-corpus
- **`internal/racereport`** (11): race-adapter-frames, race-device-package, race-filter-beside, race-filter-device-pair, race-filter-generic, race-filter-keeps, race-filter-kit, race-filter-lost-stack, race-filter-two-runs, race-report-parses, race-std-by-module
- **`internal/resourcetrack`** (9): leak-at-exit, leak-cap, leak-crash-drops, leak-judged-at-end, leak-registered, leak-report-plain, leak-unreachable-while-open, leak-user-device, uac-recorded
- **`internal/sched`** (30): at-stops-between-steps, busy-loop-takes-time, clock-poll-progresses, polls-ignore-addresses, race-afterdone-edge, race-chan-close-send, race-depth-bounded, race-dev-depth, race-device-timer, race-gomaxprocs-pinned, race-iosync-eof, race-loop-locks, race-loop-no-task-clock, race-off-main-path, race-program-edges, race-shim-method-set, race-timer-chan-edge, race-timer-token-per-arm, race-wg-add-wait, race-zero-size-slots, runnable-recorded, same-instant-any-order, swap-changes-one-pick, swap-is-checked, waits-name-their-object, wake-names-its-object, wakers-name-the-edge, watcher-reads-concurrent-state, woke-how-recorded, work-takes-time
- **`internal/why`** (8): why-changes-order, why-changes-range, why-dips, why-finds-the-jump, why-grid, why-luck-check, why-not-stable, why-verdicts

## v0.3.0 (2026-12-10), the first release

v0.3.0 is the first release of go-dst-kit. Earlier tags (v0.1.0 and
v0.2.x) were unreleased and are retracted.

### What it is

go-dst-kit is deterministic simulation testing for ordinary Go. Code
takes a `*dst.World` — real in production, simulated in tests — for
everything that waits or is nondeterministic: goroutines, channels,
select, time, locks, contexts, randomness, files and the network. A
test runs a whole cluster in one process under crashes, power loss,
partitions and disk errors. One seed decides every choice, so a failing
seed replays step for step.

### The modules

| Module | What it holds |
|---|---|
| `github.com/prince776/go-dst-kit` | the kit: `dst`, `dsttest`, `fault`, `sim`, `device`, `realworld`, `dsttest/check`, `dst/dstbugs` |
| `.../integration/dstgrpc` | gRPC over the World |
| `.../integration/x` | World versions of `errgroup`, `semaphore`, `rate` and a `slog` handler (experimental) |
| `.../dstlint` | the linter and `dstmigrate`, the migration tool |

The core module has no dependencies and needs Go 1.25. `dstlint` and
`dstmigrate` need Go 1.26 (they read the go command's export data
through x/tools).

### What a test looks like

A test is hosts, processes and services, declared with the runner
(`dsttest`). Each host boots its processes; the workload drives them;
checks (`Always`, `Final`, `Sometimes`, `Failf`) judge what happens.
Assertions and existing test helpers run inside the simulation through
`h.T(check)`, a `testing.TB` for one seed: testify's `require` and
`assert`, `t.Fatalf`, a helper's `t.Helper` and `t.Cleanup` fail the
seed under the check's name, and `FailNow` ends the simulated goroutine
that called it. Simulated code that misuses the test function's own `t`
fails the seed rather than passing: a `runtime.Goexit` (`t.FailNow`,
`require.*`) from a goroutine of the run, including an `Always` check,
and a `t.Errorf` from a worker process.
Faults are declared in package `fault` and enabled by name
(`fault.Enable("host.power-loss", "link.cut")`, or groups such as
`faults.PowerLossEffects()`). Every seed runs in a worker process and
draws its own fault mix, its own schedule and its own timings. A fault
schedule or parameter that can mean nothing (`Periodic(0)`, `Every(0,
0)`, a negative duration, an inverted range, a share outside [0, 1])
panics where it is written, naming the call; `Every`'s per-run mean is
at least `fault.MinEveryMean` (1 ms). Disk faults reach a disk wrapped
by your own type that has an `Unwrap`, as `dst.As` follows it.

A call to a service (`dst.Call`, `dst.Do`) goes to a host that stands for
something outside the cluster — a payment provider, a cloud API — with
a fake standing in for it. The operation is
`func(ctx context.Context) (T, error)`: the context `Call` hands it
carries the service host's World, with no cancellation from the caller,
so a request the service received is finished even when the caller
gives up (the caller still gives up at its own deadline). The work is
the service host's: a crash, power loss or kill of the service host
ends the in-flight work and its effect never lands, and a `dst.Do`
waiting on it ends with `ErrInjected` instead of waiting for good; a
crash of the caller's host doesn't end the service's work. Faults on
the call decide whether it fails before or after acting, or slows
down.

### Safe defaults

A sweep protects the machine it runs on and the test's own answers
without any option set.

- **Memory-capped workers.** The default number of workers is
  GOMAXPROCS, but no more than a quarter of the machine's memory holds
  at 512 MiB each (at least 1): an 8-core 16 GB laptop runs up to 8, a
  4 GB box 2. On Linux the memory counted is the least of the machine's
  and the process's cgroup limit (v2 `memory.max`, else v1), so a 4 GB
  container on a 64 GB host counts as 4 GB. A sweep the memory capped
  says so in its summary line; `-dst.parallel` sets the count.
- **A heap limit that fails the seed.** A worker is replaced when it has
  used up its budget (`-dst.budget`: runs, parked goroutines, heap). A
  seed whose memory grows past the worker's heap budget while it runs
  fails as a `LimitError` starting `heap:`, with its size and the limit
  and the usual replay line, instead of taking the worker down. That
  failure depends on the machine: it is not rerun for determinism, has
  no bundle, may not reproduce on replay, and never enters a
  fingerprint. Bundle and pinpoint reruns run under no limit, so a
  failing seed still gets its bundle. `-dst.budget=heap:0` turns the
  limit off.
- **Pools emptied per seed, on request.** `-dst.freshpools` starts each
  seed from emptied process-wide pools (see "Process-wide pools" below).
- **Determinism reruns in fresh workers.** The first seeds run twice,
  the second time in a worker that has run nothing else, and a seed
  whose history differs fails as nondeterministic, with the first step
  that diverged. The reruns are served ahead of ordinary seeds, so a
  nondeterministic seed is found early, and none starts after a
  deadline cut.
- **Misuse of the test's own `t` fails the seed.** `FailNow`, `Fatal`
  or `Skip` from a goroutine of the run, and `t.Errorf` from a worker,
  are reported rather than dropped or hung. A `T` used from a goroutine
  the World didn't start (a finalizer) is recorded as misuse and
  returned from; it never ends that goroutine.
- **Wrapping seed ranges are refused.** A range whose seeds would pass
  2^64-1 fails the test before running any, saying where to start. A
  lock shared by several simulations (a package-level `dst.Mutex`) is
  reported as that misuse, not as a generic deadlock. A `WaitGroup`
  reused before the previous `Wait` returned panics, as `sync`'s does.

### Finding bugs

- **Faults** for hosts (power loss, kills, pauses, mass restarts, loss),
  disks (torn writes, holes, lost unsynced data, errors, full disks),
  the network (cuts, resets, slow and lossy links, UDP loss), clocks
  (offsets, drift, steps) and the services you fake. The built-in disk
  faults model what real file systems do, checked against ext4, XFS and
  Btrfs by a crash oracle; `faults.StrictPOSIX()` adds what POSIX also
  allows.
- **Detectors** that fail a seed with no test code: deadlocks, stuck
  work, panics, nondeterminism, escapes (code waiting outside the
  World), misuse, data races under `-race`.
- **Guided exploration** (`-dst.explore=N`) forks runs at rare states —
  danger-shaped markers, states and progress quantities you declare —
  finding bugs a plain sweep needs thousands of seeds for. It works
  from day one on the runner's built-in fault and crash-loss markers.
- **Planted bugs** (`dsttest.Plants`) prove each check fails when its
  bug is in.
- **Oracles** (`dsttest/check`): linearizability, crash-recovery
  prefixes, self-identifying values.

### When a seed fails

A failing seed prints its replay command
(`go test -run '^Test$' -v -dst.seed=N`) and writes a *bundle*: the
run's events, stacks and fault timeline. `dst explain` says what failed
and where to look first; `dst trace`, `dst diff` and `dst replay` read
the bundle; `-dst.breakat` stops a replay at a step under a debugger.
The corpus (`testdata/dst`) pins a bug's seed; a nondeterministic
seed's reruns locate the first diverging step. Shrinking
(`dsttest/shrink`, experimental) cuts a failing path to the faults it
needs.

### Adopting it

`dstmigrate` rewrites a package onto the World (goroutines, channels,
select, time, locks, contexts, files, the network) and `dstlint`
reports what's left. `integration/dsthttp` puts `net/http` handlers and
clients over the World's network; `integration/dstgrpc` does the same
for gRPC. Your own filesystems, networks and devices plug in through
public interfaces, checked by contract suites (`device/devicetest`).
Your own faults plug into the same machinery as the built-ins.

### Bazel

The guide [Using Bazel](https://github.com/prince776/go-dst-kit/blob/main/site/guides/bazel.md) covers dstlint as a nogo
analyzer and the `dstbugs` tag with Gazelle (`# gazelle:build_tags
dstbugs`). `dsttest` reads Bazel's test environment:

- `TEST_TOTAL_SHARDS` and `TEST_SHARD_INDEX`: `Run` takes the seeds whose
  offset from the first is the index modulo the total (an exploring `Run`
  its share of the runs) and touches `TEST_SHARD_STATUS_FILE`, unless the
  runner already sharded by test function (rules_go's test main, which
  has touched the status file): then `Run` stays whole. The flag
  `-dst.shard=auto|seeds|off` picks. A replay with `-dst.seed` ignores
  shards.
- `TEST_TIMEOUT` and `-test.timeout` (`t.Deadline`): a sweep stops
  starting seeds a margin before the deadline and **fails the test**,
  naming how many seeds ran (`Report.NotRun`), instead of being killed
  at the deadline with no report.
- `TEST_UNDECLARED_OUTPUTS_DIR`: failure bundles go under its
  `dst-bundles/` when `-dst.bundle` is unset, so Bazel keeps them under
  `test.outputs/` (`outputs.zip` with `--zip_undeclared_test_outputs`).
- With `TEST_TARGET` set, the failure's `replay:` line is a `bazel test`
  command, not a `go test` line.

### Device models

The built-in disk and network are models, and the contract suites
(`device/devicetest`) check them against the real ones.

- A disk `Sync` covers only the writes issued before it started: a write
  made while it is in flight is not made durable by it, as `fsync(2)`
  promises. A directory sync is the same. `OpenFile` with `O_TRUNC` is a
  power-loss point, as `Truncate` is.
- A file is held in memory, so a write, truncate or `Preallocate` past
  1 GiB fails with `EFBIG` and changes nothing.
- A read deadline already past wins over buffered data, as Go's network
  does: the `Read` times out. `SetWriteDeadline` wakes a `Write` parked
  on a full window. A dial's error names the address once resolved.
- `dsthttp`'s `Client` on a network of the program's own keeps every
  field of the caller's client (`Timeout`, `Jar`, `CheckRedirect`,
  `Transport`) and swaps only the dial.
- The [limits page](https://github.com/prince776/go-dst-kit/blob/main/site/limits.md) lists what the network and
  disk models leave out.

### Compatibility

Until v1.0.0 a minor release may break the API; the CHANGELOG lists
every breaking change. The site's compatibility page states what is
promised from v1: the packages, the flags, the JSON records, the corpus
format, and the laws (each `Verified:` statement in the package docs,
with a test that fails if it stops holding). A seed replays exactly
with the same code, kit version, Go release and architecture; the
determinism golden pins 32 seeds' histories across platforms. The golden's
histories are recorded at v0.3.0: they include the disk's `Sync` window
and the `O_TRUNC` power-loss point (see "Device models"). A seed's
history changes only by a change made on purpose, with a line here.

Breaking since the v0.2.x tags: `fault.Mix.Resolve`, `fault.Resolved`
and `fault.Mix.Groups` are no longer exported (the runner resolves a
Mix through an internal hook), and `dstlint.InScope` moved to
`dstlint/internal/scope`. Neither was used by any known adopter: the
first is the runner's own resolution machinery, the second the linter's
own driver.

### Process-wide pools

A library's process-wide pools (`sync.Pool`s such as
`encoding/json/v2`'s encoders) can make a seed's schedule depend on the
seeds its worker ran before. The determinism check reruns a seed in a
worker that has run nothing else, so such a seed is reported as
nondeterministic. `Options.FreshPools` (`-dst.freshpools`) then empties
the pools before every seed, at two GCs (about a millisecond) per seed.
It's off by default: on small seeds it made sweeps several times
slower.

### Performance

Measured at the release candidate on Linux (Intel Xeon Platinum 8488C,
Go 1.27.4); the numbers and the method are on the site's [performance
page](https://github.com/prince776/go-dst-kit/blob/main/site/reference/performance.md).

- **Production.** The real World is a passthrough. Against the standard
  library a call costs 0 to 2 ns more (a mutex 15.2 against 16.1 ns, a
  goroutine spawn 437 against 449 ns, a `Timer` 224 against 254 ns with
  one allocation more), and file, TCP, HTTP, `fsync` and `context`
  operations are within noise. `dst.Select` uses reflection (68 ns
  native, 420 ns); `dst.Select2` is 78 ns. The perf gate (no real-World
  operation more than 5% slower, no more allocations) passes, with a
  geomean of -3.85% against the last pre-release tag.
- **Simulation.** A goroutine spawn costs 3.2 us, a channel round trip
  5.6 us, a contended mutex 0.8 us, a simulated `fsync` 3.2 us (a real
  one takes milliseconds), a TCP round trip 7 us and an HTTP request
  67 us. A sweep's cost scales with the steps it takes; seeds run in
  parallel.

### Laws

Each law is a `Verified:` statement in a package's doc comment, named
`[id]`, with a test that fails if it stops holding (`tools/cmd/checklaws`
keeps the list true). 541 laws, by package:

- **`cmd/dst`** (6): diff-first-divergence, diff-shows-the-step, dst-exit-codes, dst-replay-checks, explain-names-stuck, explain-points-home
- **`cmd/dstbench`** (4): baseline-failure-exits, dst-flags-forwarded-or-refused, explore-counts-roots, partial-is-flagged
- **`device`** (2): public-face, streams-namespaced
- **`device/devicetest`** (3): lifecycle-catches, no-datagrams-skips, suite-catches
- **`device/simdisk`** (36): append-is-atomic, behaves-like-os, capabilities, corrupt, crash-explores, crash-is-legal, crash-lost-kinds, crash-within-bounds, data-writeback, dirs-own-stream, dirs-unordered, disk-stall, error-latency, file-size-capped, fill-stall-report, flags-rejected, fsync-error-forgets, fsync-keeps-path, full-stays-full, holes-append-prefix, holes-once-per-file, holes-ordered, holes-own-stream, holes-report-exact, io-error-does-nothing, kill-keeps-cache, linearizable, meta-error-does-nothing, mount-dir-checked, o-sync, open-files, stat-is-snapshot, stop-faults-ends-stall, sync-covers-before, sync-is-durable, torn-at-pages
- **`device/simnet`** (31): accept-deadline, behaves-like-net, close-unread-resets, conns-forgotten, crash-is-silent, deadline-wins, dial-arrives-once, dial-dies-with-boot, error-once, freeze-answers-nothing, half-close, heal-may-reset, heal-waits-retransmission, ip-hosts, keep-alive, kill-closes-sockets, links-per-seed, loss-delays, net-behaves-like-os, net-faults-within-bounds, net-linearizable, net-surface-accounted, partition-stalls, power-loss-drops-held, reset-keeps-received, retransmission-timeout, socket-options, stream-is-exact, syn-retransmits, write-window, writes-whole
- **`dst`** (63): as-unwraps, atomic-is-a-scheduling-point, atomic-is-sync-atomic, atomic-plain-off-task, atomic-skip-when-alone, atomic-spin-progresses, atomic-unchanged-elsewhere, call-done-ctx-never-runs, call-fail-after-runs, call-fail-never-runs, call-latency-honours-ctx, capabilities-fall-back, chdir, cond-wakes-within-step, ctx-carries-world, ctx-helper-world-wins, ctx-world-is-the-callers, current-is-the-callers, dead-holder-reported, devices-by-name, double-unlock-panics, foreign-ctx-fails, from-context-falls-back, from-context-real-cost, getwd-abs, gosched-stays-runnable, huge-durations-saturate, in-step-wakes, link-is-a-dir-change, link-shares-data, lock-dies-with-process, lock-exclusive, lock-is-a-scheduling-point, nil-case-is-empty, nil-func-panics, no-touch-after-release, notify-context, or-falls-back, pools-dont-cross-seeds, pools-reuse, process-name, procs-are-the-runtimes, procs-drawn-per-seed, raw-is-the-channel, real-done-is-ctx-done, real-is-std, real-never-injects, real-without-realworld, same-code-both-worlds, select-picks-ready, shared-lock-is-misuse, simulated-takes-nil, since-is-monotonic, step-quiet, step-real, steps-stop-there, ticker-reset-positive, timer-chans-receive-only, timer-chans-unbuffered, timers-follow-world-clock, wait-follows-done, wg-reuse-panics, yield-waits-for-progress
- **`dst/dstbugs`** (3): hits-count-reaches, off-is-free, on-reads-env
- **`dstlint`** (31): flags-atomic, flags-call-op-ctx, flags-cgo, flags-context-watcher, flags-dst-current, flags-escapes, flags-exit, flags-from-context, flags-gc-timing, flags-global-mutable, flags-global-primitive, flags-hidden-order, flags-iter-pull, flags-map-order, flags-now-sub, flags-pooled-world-value, flags-process-state, flags-real-clock-methods, flags-real-world, flags-root-context, flags-run-order, flags-setup-state, flags-step-result, flags-unset-world, names-rules, only-rules, real-world-tests-unchecked, respects-ok, respects-opt-in, says-scope, server-advice
- **`dstlint/cmd/dstmigrate`** (25): atomic-retype, counts-placeholders, ctx-done-recv, dot-imports-reported, fallback-after-nil-check, flags-checked-first, foreign-by-type, foreign-select, func-values, gosched-advice, inexact-is-kept, labeled-select, loads-or-says-why, lstat-keeps-links, marks-simulated, migrated-lints-and-simulates, named-chan-types, own-world-param, process-calls, recv-helper-per-package, recv-in-any-assignment, renamed-imports, second-run-no-op, try-select-keeps-names, world-from-context
- **`dstlint/internal/subst`** (4): page-generated, table-covers-dst, table-rewrites-tested, table-rows-match
- **`dsttest`** (131): after-kill-fails, always-checked, at-boot-is-power-on, boot-faults-first, boots-are-no-ones-work, breakat-stops-there, bundle-complete, bundle-in-test-outputs, bundle-replays, bundle-stacks-the-run, bundle-zero-cost, call-crosses-to-services, cap-holds, carriers-earliest, corpus-entry-versioned, corrupt-reported, crash-mix, cut-owners, devices-released, down-world-fs, down-world-misuse, drop-keeps-draws, exec-same, exit-restarts, expected-coverage, explore-known-failures, explore-spreads, fail-check-named, failures-replay, fault-settings-are-the-runs, faults-in-phase, faults-independent, faults-line-says-test-power-off, faults-numbered, finds-planted-bugs, fork-strike, fork-strike-prefix, fresh-seeds, globals-outlive-processes, goroutines-are-the-live-ones, gray-explores, gray-mild, gray-udp, happens-gated, heap-limit, host-and-process, host-pause-holds, html-self-contained, hung-seed-says-so, intervals-covered, io-power-loss-restarts, json-records, keepgoing-lists-all, kill-keeps-writes, kill-mid-io, killed-defers-dont-write, latency-through-wrappers, limits-hold, losses-are-final, mass-restart, mount-in-tree, nested-injection, never-crash, no-seed-in-coordinator, nondeterminism-located, nondeterminism-reported, nondeterministic-bundles, notes-cross-processes, old-incarnation-never-runs, on-release-called, one-history-per-seed, outages-explore, outer-tb-flip, overlap-refused, panic-fail-stop, path-roundtrip, plants-caught-by-their-checks, plants-explore, points-only-in-fault-phase, points-overrides-not-dropped, pools-emptied-between-seeds, process-end-is-one-seed, progress-explored, quiet-is-complement, rate-is-the-runs, recovery-phase, released-runs-hollow, replay-command, rerun-fresh-process, run-prints-progress, seed-flags-shape-run, seed-range-no-wrap, set-off-override, shard-splits-seeds, skew-explores, skip-is-a-refusal, slow-is-not-stuck, sometimes-in-setup, start-dir, states-explored, swarm-turns-off, sweep-honours-deadline, tb-after-run, tb-cleanup-lifo, tb-complete, tb-context, tb-error-fails-seed, tb-failnow-ends-goroutine, tb-foreign-misuse, tb-headline, tb-helper-site, tb-log-and-process, tb-shared, tb-skip-fails, tb-tempdir-simulated, terminate-exits, timeline-is-faithful, timeline-periods, user-fault-facilities, via-readable, worker-explains-early-end, worker-gomaxprocs, worker-races-reported, worker-recycle, worker-replays-earlier, worker-same-call, worker-same-path, workload-finishes, workload-never-sees-setup, worlds-not-finds-strays, wrapper-keeps-capabilities
- **`dsttest/check`** (20): accepts-real-executions, budget-is-deterministic, decode-is-bounded, durable-follows-crashes, failed-is-absent, first-ending-wins, ids-are-stable, kv-semantics, kv-unknown-gets-are-free, lost-durable-reported, malformed-is-not-a-violation, matches-brute-force, partitions-independently, recover-finds-the-prefix, refused-is-absent, same-instant-ordered, times-are-the-worlds, unfinished-is-unknown, values-identify-writes, window-is-what-a-read-saw
- **`dsttest/shrink`** (3): drops-carry, no-change-grows-the-run, shrink-keeps-failure
- **`fault`** (16): capability-walk, choosers, compose, either-picks, either-spread, group-subset, injection-ranges, match-patterns, mix-resolves, params-checked, property-by-injector, range-shapes, scheduled-chance, schedules, std-only, swarm-off-share
- **`fault/faults`** (1): no-special-access
- **`integration/dstgrpc`** (12): closed-conn-refuses, deadline-propagates, graceful-stop-waits, interceptors-run, no-unpassable-option, own-net-dials-it, service-info, services-run-unchanged, status-as-grpc, stop-ends-calls, targets-as-grpc, wait-for-ready
- **`integration/dsthttp`** (7): client-honours-context, flush-streams, handler-ctx-ends-with-client, handler-panic-fails-run, handlers-run-unchanged, own-net-through-it, server-options-modelled
- **`integration/x/dstslog`** (1): stamps-sim-time
- **`integration/x/errgroup`** (4): first-error-cancels, limit-holds, real-is-errgroup, zero-group-works
- **`integration/x/rate`** (3): never-over-rate, real-is-x-time, wait-honours-ctx
- **`integration/x/semaphore`** (4): acquire-honours-ctx, fifo-no-barging, never-over-size, real-is-x-sync
- **`internal/bundle`** (2): bundle-format, steps-locate-difference
- **`internal/devenv`** (2): caller-is-process, env-after
- **`internal/execution`** (7): breach-never-hangs, default-workers, fresh-first, hung-worker-is-one-job, refused-worker-is-silent, unready-worker-fails-do, worker-heap-default
- **`internal/fsmodel`** (2): model-covers-the-surface, model-is-the-os
- **`internal/goid`** (2): goid-identifies, id-is-the-runtimes
- **`internal/points`** (6): inactive-is-quiet, outage-fails-a-service, overrides-by-prefix, points-independent, points-vary-by-seed, stops-only-stepped
- **`internal/sched`** (45): busy-is-not-escape, callbacks-fail-the-run, chan-matches-go, chan-panics-match-go, crash-is-final, dead-lock-hinted, dead-runs-nothing, deadlock-reported, env-per-incarnation, exit-is-a-kill, foreign-caller-survives, foreign-reads-fail, goexit-reported, hooks-dont-wait, in-c-is-escape, kill-in-run-unchanged, killed-runs-no-defers, kit-frames-arent-sites, leak-checks-exempt-halted, leak-reported, loop-goexit-no-hang, misuse-reported, nothing-leaks, one-at-a-time, one-registry, pairs-name-program-lines, pairs-same-in-every-process, panic-reported, pct-finds-starvation, pct-is-legal, pct-no-livelock, pid-per-incarnation, registry-forgets-finished, run-outlives-watcher, run-owns-its-goroutines, sample-is-the-step, seed-replays, stall-counts-from-the-baton, stall-warns-blocked, steps-name-objects, timer-livelock-reported, wakeup-survives-kill, watchdog-counts-cpu, watchdog-names-kit-code, watchdog-race-scaled
- **`internal/simworld`** (16): clock-survives-restart, clocks-are-local, crash-restart, dead-timers-stop, mount-ancestor-busy, mounts, pause-stops-a-machine, power-loss-is-a-crash, rand-replays, runs-end, udp-blocked, udp-crash-drops, udp-faults, udp-links, udp-partition-drops, udp-pause-buffers
- **`realworld`** (5): create-like-os, default-is-one, devices-plug-in, fs-is-os, real-is-plain-go
- **`sim`** (2): freeze-is-heard, lifecycle-order
- **`tools/cmd/checklaws`** (1): p-law
- **`examples/`** (41): accurate, acked-is-durable, acked-survive, applied-is-durable, atomic, blobfs-behaves-like-os, complete, conserves, converges, counts-exactly, eventually-accurate, eventually-delivered, every-message-processed, every-request-signed, exactly-once, failed-append-vanishes, honours-faults, hubnet-behaves-like-net, hubnet-honours-faults, hubnet-lifecycle, hubnet-public-only, hubnet-reached-per-run, hubnet-released, lease-granted-when-quiet, lease-is-granted, locks-released, map-is-correct, marks-steer, money-conserved, no-duplicates, no-leaks, no-zombies, not-applied-is-true, one-holder, paid-once, queries-answered, real-and-simulated, recovery-is-a-prefix, resolves, synced-survives, writes-are-fenced
