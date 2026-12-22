# How time-travel debugging works

A failing seed can be stopped at any step, because the run that failed is
deterministic. [Time-travel debugging](/guides/time-travel) says what to
type. This page says why it works and what it costs.

## Prior art

Debuggers that move backwards usually record the program. Replaying the
recording gives every instruction again, in either direction.

- **rr** records a Linux process tree and replays it under gdb, with
  reverse-continue and reverse watchpoints. It runs on Linux, on x86 and
  some ARM CPUs ([rr-project.org](https://rr-project.org/)). Delve can
  replay an rr trace with `--backend=rr`
  ([GoLand's guide](https://www.jetbrains.com/help/go/debugging-with-mozilla-rr.html)).
- **Undo's UDB** offers reverse debugging for Go through a Delve fork,
  `--backend=undo`, with a license key ([Undo's docs](https://docs.undo.io/GoDelve.html)).
- **Delve** has `rewind`, `checkpoint` and the `rev` commands
  ([its commands](https://github.com/go-delve/delve/blob/master/Documentation/cli/README.md):
  "run backwards until breakpoint or start of recorded history"), but they
  work only against such a recorded backend: its own debugger returns
  `ErrNotRecorded` for them
  ([source](https://github.com/go-delve/delve/blob/master/pkg/proc/gdbserial/gdbserver.go)).
  Upstream Delve on macOS has none of them.
- **Pernosco** adds dataflow queries over rr recordings
  ([pernos.co](https://pernos.co/)).

They record one process tree at instruction level, and they don't know
that your goroutines belong to different hosts of a simulated cluster.

Deterministic simulation tools replay by seed, and most stop there.
TigerBeetle's VOPR reruns a failure from its seed and commit
([the VOPR's doc](https://github.com/tigerbeetle/tigerbeetle/blob/main/docs/internals/vopr.md)),
and madsim from the `MADSIM_TEST_SEED` environment variable
([its runtime builder](https://github.com/madsim-rs/madsim/blob/main/madsim/src/sim/runtime/builder.rs)).
Coyote's `--break` attaches the Visual Studio debugger when the replay
reaches the bug, on Windows only ([Coyote docs](https://microsoft.github.io/coyote/get-started/using-coyote)).
We found no tool in that group that stops at a chosen step.

**Antithesis** goes furthest. It snapshots a whole system under a
deterministic hypervisor, so you can rewind to a moment before a failure,
attach a debugger, change something and compare ([Antithesis docs](https://antithesis.com/docs/product/debugging/)).
It is hosted, and its unit is a container, not a goroutine's step.

This kit takes the replay route, with the simulation's own structure:
the unit is the scheduler's step, the machines are the simulation's
hosts, and nothing needs a recorder or a platform, because the run is
the recording.

## The run is the recording

A seed fixes every choice of a run: scheduling, faults, time, the
program's randomness. The same seed on the same code plays the same
steps ([determinism](/internals/determinism)). So the state at step N
needs no snapshot: run the seed to step N and stop. A failing seed's
bundle also holds the events of the run and its **step list**, one record
per step: the goroutine that took it, the code it resumed at and handed
off at, the decision's hash and the hash of the random draws.

"Go back" is therefore "run again to an earlier step". It costs a replay:
under half a second for the 23,000 steps of the tutorial's seed once the
test binary is built. In return, nothing is recorded in a sweep, and
stepping adds no cost to your program.

## Stopping between steps

The scheduler runs one goroutine at a time, and hands a baton from one
goroutine to the next. Two stops use that.

**`StopAt`, for `dst explain`.** `-dst.at=N` makes the scheduler stop at
the start of step N, on the scheduler's own goroutine between steps,
where the `Always` checks run. Step N's goroutine is picked, and none of
its code has run. The run captures the cluster there and ends without
failing ([at-stops-between-steps]): each goroutine's name, what it waits
on, its stack cut to the program's frames, each component's `Describe()`,
and the watches' values.

**The trap, for `dst debug`.** `-dst.breakat` stops differently: the
goroutine that takes step N calls a hook as it wakes up
(`Task.breakHere`), on its own goroutine, so the debugger's selected
goroutine is the one that is about to run. The hook does two things:

1. It fills `dsttest.debugWhere`, a plain struct: the step, the time, the
   moment asked and resolved, the host, the process, the goroutine, its
   waker, its frames as full and short sites, the last events and the
   watches.
2. It calls `stopAtStep`, a `//go:noinline` function whose body is
   `runtime.Breakpoint()`.

Delve stops in `stopAtStep` (it skips the `runtime.Breakpoint` itself).
The session script runs to that trap with `raw_command`, which prints no
stop report of its own, and finds the frame by name. It reads `debugWhere`
with `eval`, so there is no global state to match, and prints `where`.
Then it finds the frame where the goroutine resumes in your code. That is
its innermost program frame, the same one `where` lists first. If the
goroutine has none (the runner's own check phase), it is the innermost
frame outside the scheduler and the World layer.

Delve can't run `next` or `step` from a frame other than the topmost, so
the script sets a breakpoint at that frame's return address, continues to
it, clears it, and lists the source there. Usually only the kit's code
between the trap and your frame runs (the goroutine returning through the
baton handoff), so the step has not begun and the program's state is the
trap's:
the test compares your variable and the scheduler's step in that frame
with what the trap recorded. A breakpoint of your own at the same address
is left alone. (`into`, a session command that once did this step by hand,
is accepted and does nothing.) The watchdog and the stall warnings are off while the trap is
armed, because a debugger's pause stops the simulation, not the clock.

**The step-end guard.** That holds only if nothing waits between the trap
and your frame. Standard-library or device code can sit there: with
`bufio.(*Reader).ReadString` on a connection that has bytes but no line,
the goroutine wakes, finds no newline and parks again inside the call, and
your frame is reached only when the call returns, thousands of steps later.
The session would then be in another step than the header says.
So the scheduler also tells the debugger when the trapped task ends its
step. `Options.OnBreak` takes a flag: `false` at the start of the step (the
trap), `true` when the same task hands the baton on, whether it yields,
parks or finishes (`Scheduler.handOff`). The test is the step count that
`BreakAt` already compares, so a plain run pays one load and no field
exists for it ([debug-step-is-true]). Under `-dst.breakat` the end calls
`stepEnded`, an empty `//go:noinline` function next to `stopAtStep`, and
sets `debugWhere.Ended`.

The script's temporary breakpoints are your frame's PC and `stepEnded`.
If your frame comes first, the stop is in your code as above. If
`stepEnded` comes first, the step doesn't return to your code: the script
restarts the run to the same step, stays at the trap, selects your frame
with `frame K` (so `list`, `locals` and `print` work on your code, and
`next` and `step` run from the top frame), and says so in one line. Either
way `where`, the header and `print dsttest.debugSched.steps` name the step
the scheduler is at. The waker `where` prints is `dst explain`'s for that
step (`bundle.CauseFor` reads the bundle's links for both).

## Moments

A moment resolves to a step **offline**, from the bundle's events and
step list (`internal/moment`). The test binary uses the same resolver for
`-dst.breakat=MOMENT`, with `-dst.momentsfrom=DIR` to find the bundle, so
`dst explain` and the session agree. A moment is one of two kinds:

- **After an event:** a fault, a log line, a marker, a watch change. The
  event has the step it happened in, and the moment is the start of the
  step after. The cluster has the event's effect.
- **Before a step:** `t=`, `prev G`, `next G`, `waker`, `wake-step`, a
  number. The moment is the start of a step that a goroutine takes, so you
  can watch that goroutine do it.

Offsets (`+3`, `-1`) move the step; the CLI reads them as moments, not
flags. Relative moments count from the failing step, or from
`-dst.from=STEP`, which is the step a `goto` leaves (the kit's last stop,
not where a breakpoint of yours has since gone). An unknown, ambiguous or
out-of-range moment is an error with the nearest candidates
([moment-never-guesses]).

`log` looks at the events of kind `user` (`dst.Logf`, `h.Logf`) and `fault`
(the kit's own `inject:` lines, which `h.Logf` also writes), the ones `dst
trace` prints with `-kind log` and `-kind fault`. The two wake moments are
the scheduler's and the World layer's answers to one question, who woke
this goroutine: see [wakers](#wakers-and-wait-objects).

## `goto`

The script's `goto` does not move a running program backwards. It
restarts the process with the new arguments (`-dst.breakat=MOMENT`,
`-dst.from=` the current step) and continues to the trap, so a `goto` is
a full replay. Your breakpoints are switched off for that replay and back
on after it, because one in the client code would stop the replay before
the moment. Delve's `restart` keeps them. If the new moment doesn't
resolve, the replay stops at `-dst.from` with the resolver's error in
`debugWhere.Error`, so the session stays where it was.

## The drift check

A replay of the bundle's seed is right only if the code is the bundle's.
An edited program, another Go version or a binary of another build plays a
different run, and a step number would then name the wrong step. Each
stop checks it:

- `dst explain` passes the bundle's hashes for the step as `-dst.athash`,
  and the run compares its own. If they differ, the capture carries the
  run's step list, and `dst explain` names the first step at which the
  runs part, as `dst diff` does, labelled run A (the bundle's) and run B
  (this replay), and prints nothing else. The bundle holds only whether a
  variable was set, never its value, so a variable of another value is
  found here, not by the environment check ([below](#the-environment-a-test-reads)),
  and the message names the variables the run read as one possible cause.
- A debug run compares at the trap: the hash of its decisions and of its
  random draws at the step, against the bundle's record of that step
  ([debug-detects-drift]). If they differ, the stop's first line says the
  code no longer plays the bundle's run and shows the first step that
  differs. The check compares only hashes, and takes the steps before the first different hash as equal.
- A run that ends before the trap says so on stderr.

## Wakers and wait objects

A run that records its steps (`-dst.at` and `-dst.breakat`, never a sweep)
keeps, for each goroutine, how it last became runnable
([wakers-name-the-edge]):

- the step, and the goroutine whose step did it;
- the kind: a goroutine's wake-up (a channel send, an unlock), a spawn, or
  a timer, with the step the timer was armed at;
- the object it waited on, such as `dst.Cond#2470`, numbered among its
  kind in the order the run first used them ([waits-name-their-object]);
- for a callback, the machine whose timer or device callback it was.

A device's delivery or completion arrives as a callback. All the
scheduler knows is the machine whose callback it was: the delivery is the
device's own code, and the bytes never pass through the kit. Every device
of a host (its disks, its end of the network, a named device) runs its
callbacks on one process of the host's, so the machine says "the devices
on `app`", never which device. One function (`AtWake.Text`) words a callback
for the failure view, which has only the step list and no machine, and for
a moment, which has it. A `Sleep`'s timer is worded the same way for a
goroutine in its own `Sleep` and one inside a device call that sleeps (a
disk's `Sync` waits out its latency with the World's `Sleep`): the
scheduler sees one `Sleep` either way, and a rule for the built-in disk
alone would be a special case. The next
section is how the World layer names more.

What the scheduler's record can say is the step before the one that lists
the goroutine as woken: the goroutine of that step woke it, or a timer or
callback that ran right after it did. That step is the moment `wake-step`.
`dst explain` without a moment doesn't replay, so it has only the step list
and prints that answer with the hedge, and a note that `dst explain DIR
STEP` replays and names which. The replay's answer (timer armed at step S;
callback of machine M) and the links' answer (the other side's call) are
finer; the moment `waker` takes the links' when it has one, else it is
`wake-step`.

**What the failure's step is.** A `Final` check runs after the run, and a
detector (race, lock order, leaks) reports when the run ends. The failing
step is then the check's or the report's, so `dst explain` says so, and
takes "look first" from the check's own site and the sites its message
names (from the stacks and `file:line` pairs a report prints, the kit's
own frames left out) instead of from the step. At a moment before the
failure it shows the failure's first line, step and time only: a check's
message describes the end of the run. A linearizability report is cut to
the operations around the violating one, and its times are moments.

**Groups.** `dst explain` groups goroutines that wait at the same code on
the same kind of object, and prints the stack once.

## Wakers across hosts

A goroutine woken by a device's delivery gets a causal waker: "woken by
bytes 120–183 written at step 18190 by kv/…#1126" ([links-name-the-write]).
The kit gets it at the one boundary every device goes through, the World's
`Net` and `FS`, so a network or a disk of a test's own is named the same as
the built-in ones ([links-eof-reset], [links-own-io], [links-datagrams]).

**What is recorded, and when.** Only in the bundle's rerun (a run that
records its steps and keeps its links); a sweep makes no log and wraps
nothing ([links-zero-cost]). The rerun's World wraps each process's
`Net` and `FS` in the tracking layer (the one leak detection and race
detection use), with link hooks in its generated variants
(`dst/internal/genvariants`). A hooked method forwards to the inner as
before, and the wrapper has exactly the optional methods of the inner
(`ReadFrom`, `WriteTo`, `CloseWrite`, ...), so `io.Copy` takes the same
path with links on and off. A hook never waits or yields
([links-no-schedule-change]). The unhooked path is the method's own body,
so a device sees the frames it always saw.

**The match.** Each end of a connection keeps two addresses, asked once,
and the two ends of one connection are paired by them: an end writes into
`L>R` and reads from `R>L`. Each `Write` is recorded at its entry (its byte
offset, its goroutine and step) with a copy of its bytes, the *mirror*: what
was written and not yet read, which a device holds in flight anyway (the
most seen is a few dozen bytes; capped at 64 MiB). A `Read` that returned
after the goroutine was woken *during the call* (the step its call began in
is compared with the scheduler's last wake of it) is compared byte for byte
with the head of the mirror. The `Write` that held its first byte is the
waker. A connection that reuses an earlier one's addresses gets its own
direction when it is made, so a late read of the dead one still links to the
dead one's writes ([links-port-reuse]). When two connections share their
addresses before either is accepted, a read is never "certain", and a link
that would name a write of an end the accepts paired with another
connection becomes "unknown" instead: the bytes alone prove no pairing.

**Why not "who armed the callback".** The scheduler could remember which
goroutine armed each timer and name that goroutine in the wake. It is
device-independent, and wrong for a device that batches: simnet's pipe
has one delivery timer at a time, re-armed inside the delivery callback, so
the second `Write`'s bytes would be blamed on the first `Write`'s goroutine.
A fact about bytes has to come from the bytes.

**Why the bundle holds the links.** A goroutine that is woken but hasn't
run yet (the common case in a debug session: the goroutine about to take the
step) hasn't returned from its call in a live replay stopped there, so
nothing has been compared. The bundle's rerun ran past the step, so it
has. `links.tsv.gz` has one line per wake that has a link, keyed by the
goroutine and the step its call returned in (and the step of the wake the
scheduler recorded); `dst explain` and `where` look the cause up by the
wake, the moment `waker` by the step. Linking is recorded in the rerun,
not worked out live, and the rerun must reproduce the sweep's fingerprint
(its wrappers ask each connection for its addresses once, a call the
program didn't make: a device's getter that waits would move it, which
`devicetest`'s `net/addr-getters-quiet` checks). If it doesn't, the bundle
is written from a rerun without links, and says so.

**What it says when it isn't sure** ([links-never-guess]):

| The case | It says |
|---|---|
| A device that changes a stream's bytes (against the `net.Conn` contract) | unknown from that byte on, never a wrong writer |
| Addresses that don't pair (`[::]:7000` for `kv:7000`) | unknown: "its network's addresses don't pair up" (`devicetest`'s `net/addrs-pair` checks it) |
| Two `Write`s under way on one connection at once | probably |
| `ReadFrom`/`WriteTo` fast paths (the World never sees their bytes), or more than 64 MiB unread | probably: offsets match, bytes weren't compared |
| Identical datagrams from one sender | probably: "one of 3 identical" |
| A reset with no failing call on the peer (a heal, a reboot) | probably, with the network's own log line |

**Datagrams** are matched by the sender's address (the receiver's `from` is
the sender's `LocalAddr`), size and an FNV hash of the payload; there is no
sequence in UDP, and simnet reorders on purpose. A second delivery of a send
(`link.udp-dup`) is recognised.

**Disk.** A file call can't be woken by another goroutine: a disk parks its
caller only in its own latency or a stall. So the honest waker is the call's
own end: "the end of its own Sync of data/wal (began at step S, took X)",
with the call fault that fired in it, if one did.

**`dst.Call`.** The service's work runs as a goroutine "serve NAME" on the
service host, and the caller's wake is already a goroutine's: the waker
names it and the call ("the reply to its call NAME"), on the service's host.

**The cost.** About 64 bytes a link in memory and 20 bytes in the bundle
(ch6's 5,600 links are 77 KB), in the bundle's rerun only. The record mode's
step cost is the same.

## Watches

`h.Watch` registers a function. In a run that records its events, the
runner calls the function after each step, compares `fmt.Sprint` of the
value with the last one, and logs a `watch` event on a change: the step,
the old and the new value, and the goroutine that ran the step. Progress
quantities and state hashes go through the same loop.

- **A baseline.** The first look at a watch, whenever it is registered, is
  its baseline. A watch registered late (a setup that waits) has changes
  only after its first look ([watch-first-look-is-baseline]).
- **Determinism.** The function is read twice at a step. A different
  value the second time, or a panic, turns the watch off from that step
  for the run. The kit says so with a warning line (`dsttest: warning:
  Watch(NAME) ... the watch is off from there`) in the event log, the
  seed's report and the `-dst.v` replay, and names the watch in the
  bundle's manifest (`extra`, key `watches`). A watch that isn't
  deterministic is no evidence, and the run it observes is never failed
  for it, so the rerun that makes the bundle keeps the sweep's failure
  ([watch-never-fails-the-run]). `dst explain` and `dst debug` show
  `(panicked: ...)` for such a watch's value.
- **Not in sweeps.** A run that doesn't record events never calls the
  function ([watch-not-in-sweeps]).
- **The bundle.** A failing seed's bundle is a rerun with events, so it
  holds the changes. A change inside step 1, before the first look, is
  not logged.

## The environment a test reads

A replay that doesn't get the variables the test read plays another run
(chapter 6 plants its bug from `KV_PLANT`). Go's testing package already
keeps a log of them: with `-test.testlogfile=FILE` it writes `getenv NAME`
for each `os.Getenv` and `os.LookupEnv` (`os` calls `internal/testlog`, and
`testing/internal/testdeps` writes the line), which is how `go test`
decides what a cached result depends on. The log holds names only, and is
written as the process's tests end.

So when a sweep has a failing seed, the coordinator runs the test binary
once more on that one path, in a process of its own (a worker never ends
its tests), with the log on, and reads the names. For each name it records
whether the variable is set in its own environment. The names go into the
bundle's manifest, never values: a value can be a secret, and bundles are
shared. Go's and the kit's own variables (`GOMAXPROCS`, `GODEBUG`,
`GORACE`, the other `GO*` settings, `DST_*`, the test runner's `TEST_*`,
`PATH`, `HOME`, `TMPDIR` and a few more) are left out: the runtime and the
kit read them on every run.

`dst explain` and `dst debug` compare the names with their environment
before they build or replay, and stop at a difference. The seed's
`replay:` line starts with `NAME="${NAME?}"` for each that was set: the
value was never recorded, so it comes from your shell, and the line refuses
to run where there is none (a Bazel line has `--test_env=NAME`). So do the commands the tools hand out for
the seed elsewhere: `dst debug -print`'s `dlv test` line and `dst why`'s
"look there" lines. `dst debug -vscode`'s configuration has the names in
its `env`, each with a placeholder for the value, never the value. A value
that differs can't be told from its name: the drift check finds it before
the failure, and a replay to the failing step finds it by failing another
way (below).

A name's value can be the test's own. The coordinator keeps the
environment its process started with (taken at package init), and
compares: a variable that now differs from it was set by the test before
its `Run`. The capture's replay compares again at the end of its `Run`,
for variables set inside the run (a setup's `os.Setenv`). Such a name is
marked `set_by_test` in the manifest (name only), left out of the
replay line's `NAME="${NAME?}"`, and skipped by the environment check, since the
test sets it again in every replay. A variable the test sets back to its
first value, or unsets before the `Run` ends, isn't seen, and counts as
the user's, as before.

A replay to the failing step or past it (`dst explain DIR MOMENT`, `dst
debug DIR fail`, `dst why`) first replays the bundle's path to its end, in
the same test binary, and compares how it ends with the manifest's
failure: its kind and check. A difference is refused, naming the
variables the bundle records. A moment before the failing step has no
such check (the replay hasn't reached what to compare), so `explain`
prints that it can't confirm env values.

## One replay, one Run

Every test the replay line names runs from its top, so two things in a
test could make one replay play more than one `Run`. A subtest's name
carries its parents' (`TestSub/limit-35`, after Go's rewrites: spaces
become `_`, a repeated name gets `#01`); the replay line's `-run` pattern
has one element per level, each anchored and regexp-quoted
(`execution.RunPattern`), and `--test_filter` under Bazel has the same
pattern. And a test that calls `Run`, `Sweep`, `Explore` or `Plants`
twice would write both calls' failing seeds under one name. The calls are
numbered per test, in the order they are made; a call after the first
writes its bundles in `TEST#K` (`#` is a character a test's own name loses
in a directory name, so no test makes it) and records K as the manifest's
`run`. `-dst.run=K` makes every call but the K-th return at once: the
others log one line, and return an empty report, so a test that asserts on
a skipped call's report sees an empty one. The replay line carries the flag
when K is 2 or more, and `dst` copies it from the bundle's replay line
into the commands it runs (`explain`, `debug`, `why`, the capture of the
environment).

## The cached binaries

`dst explain` and `dst debug` build the seed's test binary once, and keep
it in `DIR/.dst-at`. The file's name is a hash of everything the binary is
built from:

- the package, its build flags, the Go version and platform, and the
  settings that change the binary without changing a source file
  (`GOFLAGS`, `CGO_ENABLED`, `GOEXPERIMENT`, the `GOARCH` level variables,
  `CC`, `CXX` and the `CGO_*FLAGS`);
- the contents of every file a non-standard package the test depends on
  builds from (the kit's own included): its Go, cgo, C, C++, Objective-C,
  Fortran, assembly, syso and SWIG sources, and its embedded files;
- the package under test's own `_test.go` files and test embeds, but no
  dependency's: a dependency's tests are not in the binary, so editing one
  doesn't rebuild;
- `go.mod` and `go.sum`.

Edit any of them and the next query builds again; then the drift check
catches an edit that changes the run. The binary is built under a
temporary name, and takes its key's name only if the sources still hash to
the same key after the build: an edit made while it builds starts another
build, so the file is never stored under a key its sources no longer have.
Only the newest binary of a kind is kept, and old ones are removed only
when they are more than ten minutes old (a query that uses a binary
touches it), so a concurrent query with another key doesn't lose the one it
is about to run.

`dst debug` keeps a second binary, built with `-gcflags=all=-N`, so a
debugger sees variables and lines as written. The two don't evict each
other. The first debug build recompiles the standard library without
optimisation, which takes seconds. The build keeps inlining on (`-l` would
rename the closures of an inlined function, and a swap's goroutine name
would no longer match), so every function has the name it has in the normal
build ([debug-binary-keeps-names]). `dst debug -print` passes the same
`--build-flags` to `dlv test`, whose own default is `-N -l`.

Each query runs the binary with the seed's replay arguments in the
package's directory, so relative paths in the test mean what they did.

## The served timeline

`dst timeline DIR -serve` is a small `net/http` server in `cmd/dst`. It
serves the same page that the command writes without `-serve`, and one
endpoint, `/api/explain?moment=M`, which runs what `dst explain DIR M -json`
runs (the same cached binary, the same drift and environment checks) and
returns the same JSON. `/api/info` names the bundle's directory and step
count. The page opened from disk never calls either: it asks only when its
address isn't `file:`, and shows the panel only if `/api/info` answers.
The page carries each step's simulated time in its data, delta-encoded, so
the playhead and the slider work from disk; a bundle written before the step
log has none and the playhead then has no time.

- **Source.** `/api/source?file=F&line=N` returns the lines around line N of
  F (two each side), for the panel's code snippets. It serves only a `.go`
  file named, byte for byte, by a frame of a capture this server has
  answered: the server records the files of every `/api/explain` answer's
  frames. A path no capture named, a `../` path, a relative path, a non-`.go`
  file: 403. It never sends the file, only the lines, and the Host, Origin
  and loopback checks below apply to it as to every endpoint.

- **Loopback only.** It listens on `127.0.0.1` and a free port. A request
  must come from a loopback address, name `127.0.0.1` or `localhost` with
  the server's port as its Host, carry no Origin of another site, and not
  be marked `Sec-Fetch-Site: cross-site` (a blind `<img>` GET carries no
  Origin): a web page you have open can't use it, even by pointing a DNS
  name here.
- **Call-fault bands.** The timeline's entries number a fault's band by its
  fault event; a per-call fault's band has none. The server finds the call
  fault's number in the events (the latest line of its class on that target
  at the band's start) and patches the page it serves with a table of them,
  so a click goes to `fault cN`. `explain` does the same to print `call fault
  4` where a fault event would say `event 2`.
- **One replay at a time, the newest wins.** A request first cancels the
  one before it (its test binary is killed), then waits for the single
  replay slot. The cancelled request answers `409` with `superseded`, which
  the page ignores. A closed tab cancels its request the same way.
- **Errors are answers.** A moment that names nothing, a drift, a changed
  environment answer `422` with `{"error": text}`, which the panel prints.

## The search (`dst why`)

`dst why` measures how certain the failure was at a step N. A **fork**
`SEED/@N:r` replays the seed's run to step N, then reseeds every stream of
choices from r: scheduling, fault timing, the hosts' and devices'
randomness. Only the configuration the root seed drew (the fault mix,
the clocks, the settings) and what is already armed at N (timers,
messages in flight) carry over. Of K futures with different r, the
share that fail the same way is p(N).

**Prior art.** Antithesis's causality analysis does the same thing with
its snapshots: it rewinds to points before a bug, explores forward from
each, and shows which moments raise the bug's probability
([Antithesis's write-up](https://antithesis.com/blog/2026/causality_analysis/)). Here
a point is a scheduler step, a future is a fork, and both run in the
test's own worker processes, so a search costs runs of your test, not of
a cluster of containers.

**The same way.** Two failures match when their kind matches and, when
the seed's failure names a check, the check does; else their Signatures
do. Measured on 10 failing seeds (3,248 forks: the tutorial, the
examples' planted bugs, and two open-source systems' harnesses), no fork failed with
another kind or check. Signature alone was too strict: one planted bug's
forks broke the same atomicity check in the mirror direction. Kind and
check alone were too loose: one of those harnesses reports every check through
`h.Fail`, and 251 of 304 forks of its seed failed with other messages.

**The steps.** A grid of 16 evenly spaced steps, plus step 0 and the step
before the failure, with K = 16 futures each, in one batch through the
worker pool. Then the **rise**: from the last step with p < 0.5 (or, when
none is, below 0.9) to the first after it with p ≥ 0.9. Inside it, the gap
between measured neighbours with the largest jump is halved, one batch of
K at a time, until it spans 32 steps or fewer, or 12 batches are spent.
The largest jump, not the 0.9 crossing: on the lease example's NoFencing
seed the futures jump from 0 to 14 in 16 at a link cut, then drift up to
16 of 16 through steps that only accept connections. Halving the 0.9
crossing found those; the biggest jump found the cut.

**The verdicts.** p(0) ≥ 0.9 is "certain from the start": the futures
forked before the first step keep only the configuration, so almost every
run under it fails, and no moment decides it. No step at 0.9 or above is
"never certain": even a fork one step before the failure redraws it, so
the failing step's own draws decide (a rare seed's luck). A fall of 6 in
16 or more between neighbours is shown as a dip: real ones occur, after
a fault that makes the failure less likely for a while.

**What it needs.** Every numbered fault of the seed's run is a candidate:
its fault events, numbered by the injector's turns ([drop-keeps-draws]),
and its **call faults**, every firing of a per-call fault, numbered in a
sequence of their own where every component's `env.Happens` answers. A
dropped call fault's draw is made and `Happens` answers no, so everything
before it plays the same ([call-fault-drop]). The search drops all of
them at once, then each class's at once, then each one left, the last to
fire first: a drop moves only what comes after it, so the earlier ones'
numbers keep their meaning. It keeps a drop when the run still fails the
same way. What is left, each one needed, is the answer, named in the
bundle's numbers, so `fault 4` and `fault c4` go to it. Each per-call
class that fired is also switched off once, as weaker evidence: that
moves every later draw.

A drop changes the run after it, so the reduced run can have faults of its
own that took effect only because others were dropped. After the search the
reduced path is run once more with its call log; any fault in it that wasn't
a candidate is added, and the search goes again, for three rounds at most
([why-needs-own-faults]). If faults are still new after the third, the
answer lists them as unsettled and doesn't say "none". Fault points
(`dst.Inject`, `Buggify`, `dst.Call`'s `Options.Points`) have no numbers, so
the search can't drop them; it counts their firings from the run's coverage
and says so ([why-needs-points]). Before any of this, `dst why` replays the
failing path and compares its hashes with the bundle's step log, the check
`dst explain` makes ([why-detects-drift]).

Without call faults, half the decisive faults we measured couldn't be
named. In the tutorial's chapter 6, in two-phase commit's "send before
log" and in a storage engine's missing-fsync bug, the cause is a power loss inside an
I/O call.

**Wall budget and progress.** The searches run through a clock
([why-wall-budget]) that hands the runs to the worker pool in chunks of about
two seconds of work (a small search is one chunk), prints a progress line
every 5 s with the stage, runs done of expected and an estimate, and once the
budget (`-wall`, 3 minutes) is spent starts no more: the runs it didn't make
come back marked as not run, and each stage reads them that way. A point of
the curve counts only when all its futures ran; the verdict then comes from
the points measured, with the window as wide as the bisection got; what it
needs keeps the faults it hadn't tried to drop and says so; the single
changes label no pass it hasn't checked against luck. The answer carries a
section for each part, complete or not, and the CLI prints the command that
runs it again with a bigger budget. `-budget` is the number of halvings, an
older and different limit.

**Not stable.** `Curve.Unstable` is the largest fall of a later step's share
below an earlier one's, when the earlier share was at least a half and the fall
is 6 of 16 or more ([why-not-stable]). A jump that starts at the bottom of
such a fall is its recovery, so no window is named; a curve that reached 9 in
10 and ends below it is not "never certain".

**Cost.** Chapter 6's seed: 375 runs in about 3.5 s on 8 cores. The runs
are as long as the seed's, and the grid's 272 run in parallel; the
halvings run one batch of 16 at a time, and "what it needs" one run at a
time.

## Swap forks

A fork redraws everything after a step. A **swap** changes one choice
and keeps every draw: at step s, goroutine G takes the step instead of
the one the scheduler picked, and nothing else changes
([swap-changes-one-pick]). A path writes it `SEED/@s="G"`, G as the
timeline names it (`host/name#id`), quoted because names hold `/`, `#`
and spaces.

**Where it goes.** In the scheduler's pick. Under uniform scheduling the
pick draws `IntN(n)` over the n goroutines that can run; the swap lets
the draw be made and replaces its result, so the "sched" stream has made
the same draws when step s's code starts. The step record shows it: its
`Streams` hash (every stream's state) equals the original's at step s,
and its `Hash` (the decisions so far) differs. Under PCT the pick draws
nothing: it takes the highest priority, with its drops and starve limit.
The swap lets all of that happen as if the picked goroutine ran (its
priority, the streak, the last pick) and runs G. In both modes it is the
smallest change: one step's choice.

**Names.** A goroutine's name is its machine, its function or label, and
its number in the order goroutines were started. On the same path up to s
that order is the same, so the name names the same goroutine. After a
code change the numbers shift; a swap whose goroutine can't take its step
fails the run as misuse, listing the ones that could, and a swap whose
step never comes fails it too. Neither is ever a silent no-op
([swap-is-checked]). Measured on 166 swaps over 11 seeds (the examples and the
two open-source harnesses), every swapped run matched the original up to s.

**Which goroutines could run.** A run recording its steps can list, for a
range of steps, every goroutine that could take each step and where it
would resume ([runnable-recorded]). `dst why` asks for its range only;
outside it, and in every other run, nothing is listed. Programs that wait
on time and the network have few choices: in chapter 6, 750 of 879 steps
before the failure had one goroutine able to run. Goroutines that timers
wake at the same instant never race: each runs before the next timer
fires. Code that yields and uses channels is dense: the workerpool
example has three or four choices a step.

**Not a select's case.** A `select` with several ready cases draws its
case from the same stream, so overriding that choice would be the same
kind of single change. In the windows measured (135 selects, in the
examples and the two open-source harnesses), no select ever had two ready
cases, so swaps don't override them. It is a later possibility.

## What single change avoids it

**The range.** Part 1's rise, not only its largest jump: on the lease
example's ClockFromReply seed the pause that decides the failure is two
jumps before the largest one, and on two-phase commit's NoPrepareLog the
power loss is after it. For a failure never certain, the last 32 steps.
Under PCT, from the rise on to the failure: a fork keeps the priorities
drawn when each goroutine started, so the curve rises at the start, and
the order they decide plays out later.

**The trials.** Each numbered fault that fired in the range, dropped
alone, and each swap in it: up to 64, drops first, then swaps where the
curve rose most, each stretch from its end back. They run as one batch,
and each is a whole run of the seed.

**The luck check.** A trial that passes may be luck. Part 1 shows it:
from a step where 6 in 16 futures fail, a random change of the draws
after it passes 10 times in 16. On the workerpool seed, 108 swaps early
in the run passed, and the futures after them failed 6.0 in 16 on
average, against 5.9 without. They were reshuffles, not causes. So each
pass gets 16 futures forked at its step with the change, and is compared
with 16 forked where the change's own choice is redrawn: for a swap at
step s, at s-1 (how likely the failure was before the choice the swap
changes); for a dropped fault, at the step it fired in. The change
**avoids it** when at most a quarter of the futures with it fail the
same way, and at least 6 in 16 fewer than without it, the same margin
part 1 calls a dip. With 64 trials, a lucky 16 is likely somewhere, so 16
more of each confirm it, judged on all 32 ([why-luck-check]). Anything
else that passes is "on this path only": a real path that passes, worth
looking at, but not shown to be the cause.

The baseline matters. Futures forked at the swap's own step keep the
pick the swap changes, so at the failing step they all fail, and any
change there looked like it avoided the failure. A failure decided by one
rare draw in its last step then read as caused by that step.

**Measured.** On the examples' planted bugs, a change that avoids it names
the cause in five of nine seeds: the power loss in chapter 6 and in
two-phase commit's "send before log", the link cut and the pause in two
lease bugs, and the workerpool's pair, the closer's `wg.Wait` before
the worker's `wg.Add`. One more names it on this path only: two-phase
commit's "no prepare log" passes without its power loss, but a later
crash fails it again in most futures. The rest need more than one change.
On one consensus library's seed, three changes pass on this path only.

## What it costs

- **In a sweep: nothing.** The scheduler's wake-up bookkeeping, the
  goroutine labels and the watch functions are all off. Each is gated on
  one compare in a place that is already slow (`spawn`, the step record),
  and none moves a decision. The determinism golden checks it.
- **In a debug or explain run:** the step records and waker tracking, a
  per-goroutine pprof label under `-dst.breakat`, and the watch functions
  after each step. The simulated time of the run is the same.
- **A query:** a replay to the step, a fraction of a second for 23,000
  steps once the binary is built, after a first build of a few seconds.
- **Disk:** the two binaries in the bundle's `.dst-at`.

For what it can't do, see the [limits](/limits#time-travel-debugging).
