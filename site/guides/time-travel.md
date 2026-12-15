# Time-travel debugging

A failing seed tells you that something went wrong, and at which step. It
doesn't tell you what the cluster looked like a second earlier, or which
write left a replica behind. You want to stop in the middle of the run,
look around, and go back.

**Time-travel debugging** does that for a failing seed. The run is
deterministic, so the run is the recording: to be at any moment of it, run
the seed again and stop there. Nothing is recorded during the sweep, and
nothing changes in your program.

It is experimental, and works on any platform [Delve](https://github.com/go-delve/delve)
runs on, with no recorder. [Chapter 6](/tutorial/6-a-failing-seed) uses it
on one failure, and the examples below are from that chapter's seed 6. Each
tool answers a question:

| You ask | You run |
|---|---|
| [What did the cluster look like?](#what-did-the-cluster-look-like) | `dst explain DIR MOMENT` |
| [Can I step through it?](#step-through-it) | `dst debug DIR [MOMENT]` |
| [Can I look around?](#look-around) | `dst timeline DIR -serve`, `dst trace DIR -at MOMENT` |
| [Why did it fail?](#why-did-it-fail) | `dst why DIR` |
| [Who woke this goroutine?](#who-woke-it-wakers-across-hosts) | the waker lines of `dst explain`, the moment `waker` |

`DIR` is the failing seed's bundle, and a **moment** says where in the run
to stop: `fail`, `4812`, `watch total #2`, `fault c4`. [Moments](#moments)
lists them all, and every command takes the same ones.

## What did the cluster look like?

`dst explain DIR MOMENT` runs the seed to the moment and prints the cluster
there. Here is chapter 6's failure at the fifth change of its watch
`requests waiting over 1s` (`#5`; [watches](#watches) says what a watch is),
after the power loss. `dst explain` runs the test again, so it needs what
the test reads, as the seed's replay line does. Chapter 6 plants its bug
from the variable `KV_PLANT`:

<!-- recorded: examples/tutorial/ch6 | KV_PLANT=NoWriteDeadline go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ KV_PLANT=NoWriteDeadline dst explain /var/folders/…/TestPlanted/6 'watch "requests waiting over 1s" #5'
TestPlanted 6 at step 18215, 7.088372562s simulated
  just after watch "requests waiting over 1s" changed (#5) in step 18214: 0 -> 3   [moment: watch "requests waiting over 1s" #5]
  step 18215, which starts here, is taken by test/inject/ioloss#1290
  the run fails later, at step 23122 (21.33s): workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):
  ...

faults active:
  down kv since 5.922345696s (disk.power-loss-in-io, call fault 4)

kv2:
  kv2/kv2.main#3 [waiting] accept on kv2:7000 on dst.Cond#2
      last woken by a dial from kv:40090 (Dial at step 18180 by kv/ch6_test.TestPlanted.setup.func1.2.1#7)
      ch6.ServeReplica (kv.go:260)
      ch6_test.TestPlanted.setup.func1.3 (kv_test.go:51)

test:
  test/inject/ioloss#1290 runs this step
      last woken by the timer of its own Sleep (in its code, or in a device call it made, such as a disk's Sync), armed at step 18212, after step 18214
  test/workload1#4, workload3#6 [waiting] read from kv:7000
      last woken by the listener on kv:7000 (opened at step 24 by kv/kv.main#2) answering
      ch6.(*Client).try (kv.go:362)
      ch6.(*Client).Put (kv.go:340)
      ch6_test.TestPlanted.setup.func1.4 (kv_test.go:66)
  ...

components:
  network: window 76KiB

watches:
  requests waiting over 1s = 3
```

How to read it:

- **The header** says which step starts here, and which goroutine takes it.
- **The failure line** says the run fails later, at which step and time,
  and shows the first line of the failure's message only: a check's whole
  message (a state dump, a history) describes the end of the run, not this
  moment. The rest is in `dst explain -json DIR`, under `message`. At or
  after the failing step the line is "the run's failure". When a check ran
  after the run (a `Final`) or a detector reported at its end, a second
  line says the failing step is the check's or the report's, not the
  cause's.
- **Faults active** are the faults in effect at that step, with when each
  began and what caused it: a fault event (`event 2`) or a call fault
  (`call fault 4`, a per-call fault such as a power loss inside an I/O
  call). The links one fault event cut (a partition) are one line, as
  `cut kv | kv2, test, index (both ways)`, with the smaller side first.
- **Groups.** Goroutines that wait at the same code on the same kind of
  object are one entry, with the stack once. Each is shown by host and
  process, and stuck ones come first. Stacks are cut to your program's
  frames, as short sites (`ch6.(*Client).try (kv.go:362)`).
- **Wakers.** Under each goroutine is how it last became runnable: the
  step and goroutine that woke it, and the object it was waiting at (a
  channel, a lock, a timer). When the wake came through the network or a
  disk, the line names the call that caused it, on the other host or in the
  goroutine's own disk call ([who woke it](#who-woke-it-wakers-across-hosts)).
  A wake the kit can't name says only "a callback of the devices on" the
  host (a device's timer, delivery or completion; the scheduler can't say
  which device) or "a callback of" another machine
  ([limits](/limits#time-travel-debugging)). A goroutine whose wake was a
  `Sleep`'s timer reads "the timer of its own Sleep (in its code, or in a
  device call it made, such as a disk's Sync)": a device that waits for its
  latency with a `Sleep` wakes the caller the same way, and the scheduler
  can't tell the two apart.
- **Components** print their `Describe()`. **Watches** print their values.
  A watch the runner turned off (its value differed when read twice, or it
  panicked) shows "off since step N" and why, not a value.

`-json` gives the same as one object, for an agent or a script. A waker
with a named cause has it as `waker.cause`.

Without a moment, `dst explain DIR` shows the failure itself: the check
that failed (a linearizability report is cut to the operations around the
one no order can place, with that operation's times as moments such as
`t=733µs`; the whole report is in `-json`), the faults active in the last second before it, and the
goroutines involved with their last events and wakers. It doesn't replay
the run, so it reads each waker from the bundle's step list, which records
whether a goroutine, a timer or a callback made it runnable, in the same
words the replay uses. "Look first" is the failing goroutine's code, the
code the failing step ran, and where the involved goroutines wait. For a
failure reported at the run's end (a `Final` check, or a race, lock-order
or leak report) the failing step is only where the check ran, so it is the
check's own place and the sites its message names instead, in the message's
order, and for a `Final` the last changes of the watches. Under each goroutine, a chain of
3 or more changes of one watch (each starting at the value the last ended
at, and nobody else changing the watch between them) is one line
("progress: 0 -> 412 over 412 changes, steps A-B"); any other changes are
listed as they are. (A bundle written before that record can't tell a
goroutine's wake from a timer's right after the same step; explain says so
under the list.) `dst explain DIR STEP` replays to a step and also names
the network or disk cause.

### When it refuses

`dst explain` and `dst debug` stop with a message rather than show another
run:

- **The environment differs.** The bundle records the names of the
  variables the run read, never their values (a value can be a secret). If
  one that was set is unset now, or the reverse, the command says which,
  and how to run it: `KV_PLANT=… dst explain DIR MOMENT`. A variable that
  is set to *another value* than when the seed failed can't be told from
  its name, so the checks below are what catch it. A variable the test
  sets itself (`os.Setenv` or `t.Setenv`, before the `Run` or inside it)
  is never asked of you: the bundle marks it `set_by_test`, the replay
  line leaves it out, and nothing refuses for it.
- **The replay doesn't fail as the bundle's run did.** A command that
  replays to the failing step or past it (`dst explain DIR MOMENT`, `dst
  debug DIR fail`, and the first run of `dst why`) first checks that the
  replay of the path fails with the same kind and check. If it passes or
  fails another way, it stops: *an env var's value or the code differs
  (the bundle records names only: KV_PLANT)*. For a moment before the
  failure there is nothing to check yet, so the output carries one line
  under its header: *this replay can't confirm env values (the bundle
  records names only)*.
- **The code differs.** Before it prints, `dst explain` compares the
  scheduler's decisions up to the moment's step with the bundle's. If you
  edited the program since the seed failed, or the binary is from another
  Go or kit, or a variable the run read has another value, it stops and
  says where the runs part. Run A is the bundle's, run B this replay:

```text
$ KV_PLANT=NoWriteDeadline dst explain DIR 'fault 1'
dst explain: this code no longer plays the bundle's run (an edited program, or a binary or toolchain that isn't the one that wrote it, or a variable the run read (KV_PLANT) that has another value than when the seed failed):
  first difference at step 75, in the scheduling decisions, the time (the code just before it decided something the seed didn't):
    run A, the bundle's, at 17.263347ms: ran test/workload2#5 (resuming at ...setup.func1.4:78); before it: kv/ch6.Serve.func1#10, ...
    run B, this replay, at 18.263347ms: ran test/workload2#5 (resuming at ...setup.func1.4:78); before it: kv/ch6.Serve.func1#10, ...
```

Here a `Sleep` before the failure was lengthened by 1 ms. Fix the edit, or
run the seed again to get a new bundle.

### Subtests and several `Run` calls

A replay plays one `Run`'s seed. For a subtest the replay line names the
whole path, each level anchored: `-run '^TestSub$/^limit-35$'`, so the
sibling subtests don't run with the seed. When a test calls `Run` (or
`Sweep`, `Explore`, `Plants`) more than once, the calls are numbered from
1 in the order the test makes them. The first call keeps the bundle layout
`TEST/SEED`; a later call's bundles are in `TEST#K/SEED`, the manifest's
`run` is K, and its replay line ends with `-dst.run=K`. That flag makes
the other calls return at once, with a log line, so the replay plays the
one call. The commands read all of this from the bundle's replay line.

- **It is run from the wrong directory.** The test must build from the
  module that has it: run `dst` there, or pass `-dir`. `dst explain DIR`
  says so when `go` can't find the test's package.

A replay takes under a second once the test binary is built (chapter 6's
23,000 steps), and a second or two with the build. The binary is kept in
`DIR/.dst-at` and rebuilt when anything it is built from changes.

## Step through it

`dst debug DIR [MOMENT]` starts Delve on the seed and stops at the moment
(the failure by default). The first run builds a test binary without
optimisations (`-gcflags=all=-N`; inlining stays on, so functions keep
their names), so a variable isn't `<optimized out>`, and keeps it in `DIR/.dst-at`. A later session starts at once.
Delve prints "Warning: debugging optimized function" for this build
because inlining is on; variables and stepping work as usual.

Install Delve first (`go install github.com/go-delve/delve/cmd/dlv@latest`,
version 1.27.2 or newer). `dst` finds it in `DST_DLV`, on your `PATH`, or
in `$GOBIN`, and says so when it can't. `dst debug` exits with Delve's own
exit code when Delve fails.

At every stop, `dst debug` prints where you are, and then stops in your
code: on the line where the step resumes, in the goroutine's own frame, so
`next` and `step` work at once. Only the kit's code between its trap and
that line runs to get there, so the program's state is what it was at the
step's start. It needs the same environment as `dst explain`: set the
variables the test read, as the seed's replay line shows them.

<!-- session: captured from dst debug on chapter 6 seed 6. It needs Delve, which the docs job doesn't have, so checksamples doesn't rerun it. -->
```text
$ KV_PLANT=NoWriteDeadline dst debug DIR
step 23122, 21.33s simulated
moment fail: the failing step
just before test/main#0 runs (on test)
  last woken by the timer of its own Sleep (in its code, or in a device call it made, such as a disk's Sync), armed at step 23120, after step 23121
recent events:
  step 23068 21.27432061s test workload3 watch: requests waiting over 1s: 2 -> 1
  step 23071 21.282345696s   net: keep-alive probe test:40762 -> kv:7000 answered with a reset (the host rebooted)
  ...
> github.com/prince776/go-dst-kit/dsttest.(*Harness).unfinished() .../dsttest/checks.go:253 (PC: 0x102d9c914)
Frame 0: .../dsttest/checks.go:253 (PC: 102d9c914)
   250:			if left == 0 {
   251:				break
   252:			}
=> 253:			w.Sleep(10 * time.Millisecond)
   254:		}
(dlv)
```

(The line a stop shows is where the call the goroutine waited in returns
to, so it can be the line after the `Sleep` or the receive. Nothing on it
has run.)

The commands the kit adds:

- **`where`** prints the stop again: the step, the simulated time, the
  goroutine that takes it, its waker, the last events, and where the
  goroutine waits. The stop prints it once. `where` is for when you want it
  back. If you have moved on to a later step with your own breakpoint, it
  says "stopped in your code, in step N".
- **`goto MOMENT`** replays the seed to another moment, earlier or later,
  and stops there. It takes the forms in [Moments](#moments). `+1`, `prev G`
  and `waker` count from the kit's last stop, not from where a breakpoint of
  yours has since taken you.
- **`watches`** prints each watch's value at this step, and its changes
  before it.

Delve's own commands work as always: `goroutines -l`, `print`, `stack`,
`break`. Each simulated goroutine carries a label with its full name, such
as `test/workload1#4`, set only while you debug. `goroutines -l` and
`where` show a goroutine's function as the debug build names it, so a
function that the optimised build inlines can read differently from the
timeline's name for it.

### A short session

Going back to the moment a watch changed, and then into the code:

```text
(dlv) goto watch "requests waiting over 1s" #5
step 18215, 7.088372562s simulated
moment watch "requests waiting over 1s" #5: watch "requests waiting over 1s" changed (#5) in step 18214: 0 -> 3
just before test/inject/ioloss#1290 runs (on test)
  last woken by the timer of its own Sleep (in its code, or in a device call it made, such as a disk's Sync), armed at step 18212, after step 18214
recent events:
  step 18211 5.922345696s kv ch6.Serve.func1 disk: disk kv/root crashed: 1 unsynced operations lost, torn=false, files with holes=0
  ...
  step 18214 6.948508403s test workload2 watch: requests waiting over 1s: 0 -> 3
> github.com/prince776/go-dst-kit/dsttest.(*Harness).restartAfterPowerLoss.func1() .../dsttest/host.go:299 (PC: 0x100abcf90)
Frame 0: .../dsttest/host.go:299 (PC: 100abcf90)
   298:			w.Sleep(down)
=> 299:			if h.Phase() == Faulty && m.Dead() && m.m.M.Incarnation == inc {
   300:				h.Logf("inject: restart %s", m.Name())
(dlv) next
> github.com/prince776/go-dst-kit/dsttest.(*Harness).restartAfterPowerLoss.func1() .../dsttest/host.go:300 (PC: 0x100abd018)
(dlv) watches
step 18215:
  requests waiting over 1s = 3
changes so far:
  step 15927: requests waiting over 1s: 0 -> 3
  step 15965: requests waiting over 1s: 3 -> 2
  ...
  step 18214: requests waiting over 1s: 0 -> 3
```

The goroutine waits inside a function the kit calls, so Delve first stops
there. The kit runs on from that trap to the line in your code the step
resumes at (a breakpoint at your frame's return address, taken down again)
and reports the stop there, so `next` and `step` work at once. A step that
has no frame of yours, because the goroutine is the kit's own (the runner's
check phase, as at `fail` above), says so and names that goroutine. It
selects the innermost frame outside the kit when there is one, and
otherwise stays in the kit's trap.

The step shown is always the step the session is at: `where` and
`print dsttest.debugSched.steps` agree. Some steps never return to your
frame before they end. A goroutine in `bufio.(*Reader).ReadString` on a
connection that has bytes but no complete line is woken, reads, and waits
again inside the same call, so the line in your code is reached only many
steps later. Running on to it would leave you in another step. The session
notices that the step ended first, replays to the same step, stays at its
start without running anything, and selects your frame there (`frame K`),
so `list`, `locals` and `print` show your code:

```text
(dlv) goto 18208
step 18208 doesn't return to your code before it ends (it waits again inside bufio.(*Reader).ReadString); this is the step's start, with your frame selected (frame 12). `next` and `step` run from the top frame; `continue` runs on.
```

`goto` to a step past the run's end says "step N is outside the run" (as
`dst explain` does) and leaves the session where it was. The waker `where`
prints for a step is the one `dst explain` prints at that step.

### Breakpoints across `goto`

Your breakpoints stay across a `goto`. During the replay they are off,
because otherwise a breakpoint in your client code would stop the replay
long before the moment. When the replay reaches the moment, they come back
on, so `continue` goes on from there to your breakpoint:

```text
(dlv) break ch6.(*Client).try
(dlv) goto t=1s
step 3772, 1.001496293s simulated
...
(dlv) continue
> [Breakpoint 3] github.com/prince776/go-dst-kit/examples/tutorial/ch6.(*Client).try() ./kv.go:349 (hits goroutine(25):1 total:1)
(dlv) where
stopped in your code, in step 3776 (the kit's last stop was at step 3772; `goto` replays to a moment)
```

A `goto` that names nothing leaves you where you are, with the resolver's
error and its candidates. It costs a replay, because the script can't ask
the running program to resolve it.

### Drift, in a session

A session checks the same thing as `dst explain`, at every stop. If the
code no longer plays the bundle's run, the stop says so, in plain words,
with the first step that differs, and `goto` is not trustworthy:

```text
step 3000, 834.880902ms simulated
WARNING: this code no longer plays the bundle's run, so the step shown is not the bundle's.
first difference at step 75, in the scheduling decisions, the code that ran, the time (...)
(`goto` and the other moments are resolved in the bundle's run, not in this one.)
```

If the edit makes the run end before the step, the test binary prints
`dst: the run ended before step N: this code no longer plays the bundle's run`
and Delve exits.

### IDEs

`-vscode` prints a `launch.json` configuration that starts the debug
binary at the moment:

```sh
dst debug DIR 'mark "keep-alive probe drew a reset" #2' -vscode
```

Paste its configuration into `.vscode/launch.json` and start it. It stops
at the moment, and the breakpoints you set in the editor work. The
configuration has `-dst.breakat=MOMENT` in its `args`: to go to another
moment, change it and restart the session. Your breakpoints stay.

- **The variables the test read** are in the configuration's `env`, each
  with a placeholder where its value goes: fill them in as they were when
  the seed failed, or the test plays another run, or skips and Delve exits
  with no stop.
- **`program` is the debug binary** in `DIR/.dst-at`, named by a hash of the
  sources. Edit the code and the next `dst` rebuild deletes it, so print the
  configuration again after an edit.
- **VS Code's Debug Console can't run `where`, `goto` or `watches`.** Its Go
  debugger talks to Delve through the Debug Adapter Protocol, and the
  protocol's `evaluate` request accepts only a few Delve commands (`help`,
  `config`, `sources`, `types`, `target` and `examinemem`, after a `dlv `
  prefix). It has no Starlark and no `restart`. What works there is
  evaluating the plain Go expression `dsttest.debugWhere`, which holds the
  same facts as `where`: the step, the time, the goroutine, its waker, the
  frames and the last events.

For GoLand and other IDEs, use `dst debug DIR MOMENT -print`. It prints the
`dlv test` command for the moment's step, starting with the `NAME=…` of each
variable the test read (put their values where the dots are). If a variable
the test read is set now and wasn't when the seed failed, or the reverse,
it warns on stderr, as the commands that start the run refuse. Start a run
configuration with the same program arguments:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ KV_PLANT=NoWriteDeadline dst debug /var/folders/…/TestPlanted/6 fail -print
KV_PLANT=… dlv test github.com/prince776/go-dst-kit/examples/tutorial/ch6 --build-flags='-gcflags=all=-N' -- -test.run '^TestPlanted$' -dst.seed=6 -dst.breakat=23122
```

To start Delve yourself, `dst debug DIR MOMENT -script` prints the path of
the init file that has the kit's commands.

## Look around

`dst timeline DIR` writes the bundle's timeline page (lanes, faults,
events) as a file that opens from disk. With `-serve` the same page is
served from your machine, and it can ask `dst explain` for any step:

```text
$ KV_PLANT=NoWriteDeadline dst timeline DIR -serve -dir .
http://127.0.0.1:52341/
```

Open the URL. The page shows a **playhead**: a line across all lanes at the
selected step's simulated time, labelled with the step and the time. The
whole run fits the width; the zoom slider zooms around the playhead. Click
in a lane to put the playhead there.

Next to the step slider are buttons for the start, one step back and
forward, the previous and next fault, and the failure. The keys are the
same: left and right arrows for one step, Shift with them for 100 steps,
`[` and `]` for the previous and next fault, `f` for the failure. The
playhead moves at once; the panel follows when the replay answers, and
while it replays the old content stays, dimmed, under "replaying to N".

The page follows the system's light or dark setting; the button at the top
right switches and remembers the choice. The hosts are the first lanes; the
network's links are one **network** lane (the partitions and cuts, labelled
"link cut") until you click its name, which opens one lane per link. A fault's
band carries a short label ("kv power loss") when it fits. Hover any band,
tick or the failure marker for its text, step and time. The kind pills above
the timeline switch event kinds on and off and are its legend.

The side panel has a header that stays in view: "Step 18211 · 5.922 s", the
moment it came from, and what runs next ("just before kv/...#1289 runs (on
kv)"). Under it is what `dst explain -json` gives for that step: the faults,
then one card per goroutine. The goroutine that takes the step comes first,
open; the others are closed, and a click opens one. A card shows the
goroutine's state and its innermost frame of your code; open, it shows about
five lines of the source with that line marked, and the other frames, each
of which opens its own lines. The components and the watches follow. These
also set the panel:

- click an event's tick: the cluster just after it;
- click a fault's band: the cluster just after the fault, as `fault N` for a
  fault event and `fault cN` for a per-call fault's (a power loss inside an
  I/O call);
- click the step in a goroutine's "last woken by ... at step N" line: the
  cluster at that step.

The panel header and every event row under the timeline have **debug here**:
it copies `dst debug DIR MOMENT`, to paste in a terminal and step through the
same moment in Delve. The panel's **copy explain command** copies
`dst explain DIR MOMENT`. If the browser won't give the page the clipboard,
the command appears in a box to select. The address carries the moment
(`#m=...`), so a copied address opens the page at the same place.

Things to know:

- The server listens on 127.0.0.1 only, and answers only requests that
  name it, from a page of its own. Stop it with Ctrl-C.
- A replay takes what `dst explain DIR MOMENT` takes. Moving the slider
  again cancels the replay in progress; replays never run side by side.
- It replays with this shell's environment and the module in `-dir`. A
  variable the test read that you didn't set, or a program edited since the
  seed failed, shows the same message `dst explain` prints, in the panel.
- The code in a card is read from the files on this machine as they are
  now. If you edited a file since the run, the lines can be different; a
  file that is shorter than the frame's line says so.
- Without `-serve`, the page opens from disk with the timeline, the playhead,
  the slider and the step and fault buttons (they move the playhead), and
  no panel.

### Events around a moment

`dst trace` takes moments in `-from`, `-to` and `-at`:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/6 -at 'fault c4' -around 2
   18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: call fault 4 at 5.922345696s: disk.power-loss-in-io on kv/root
   18211   5.922345696s  kv         ch6.Serve.func1      disk   power loss at disk kv/root inside an I/O call
   18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: kv lost power inside an I/O call; restart in 1.166026866s
   ...
```

`-at M` shows all the events of the moment's step, with `-around N` more
before and after (10 by default, 0 for the step alone). The filters
(`-host`, `-goroutine`, `-kind`) pick the events first, so `-at M -kind fault
-around 3` is the three fault events on each side of M. A step with no
events of its own says so and shows the nearest. `-from` and `-to` take a
duration (`1.5s`) or a moment, and can't be combined with `-at`, which
takes a moment: write `t=1.5s` for a time. The kinds are `sched`, `fault`,
`disk`, `net`, `point`, `mark`, `watch`, `check` and `user`, and `log` is
`user`. `net` is the network's own events (streams, partitions, resets), not
datagrams: a datagram's send and delivery show as the waker of the goroutine
it woke, in `dst explain`, and the bundle's `links.tsv.gz` has them.

## Why did it fail?

`dst why DIR` asks three questions of a failing seed:

- **When did the failure become certain?** At a step N, it forks the run 16
  times: each future is the seed's run up to N, then fresh randomness from
  N on (the path `SEED/@N:r`). The share of futures that fail **the same
  way** is p(N). Early on, few futures fail. After the step that decided
  the failure, all of them do.
- **What does it need?** It drops the run's numbered faults (its fault
  events, and its call faults: every time a per-call fault fired, such as a
  power loss inside an I/O call) and keeps each drop under which the seed
  still fails the same way. What is left is what the failure needs. A drop
  changes the run after it, so other faults can take effect that the seed's
  run didn't have (a power loss that found its host already down); the
  search looks at the reduced run's own faults, adds them as candidates and
  goes again, up to three rounds. Faults that come only from `dst.Inject`,
  `Buggify` or `dst.Call` points aren't numbered yet: `dst why` counts
  them and says it can't drop them.
- **What single change avoids it?** Where the failure became certain, it
  tries each single change with every other random draw kept: another
  goroutine taking a step (a **swap**), or one fault left out. It reports
  the changes after which the seed passes, and checks each against luck.

It runs the test binary that `dst explain` uses, and the runs go through
the test's worker processes, so it needs the same environment. Before it
searches it replays the failing path once and compares it with the bundle,
as `dst explain` does: if the code, or a variable the test reads, changed
so that the run is no longer the bundle's, it refuses and names the first
step that differs, instead of explaining another failure. Chapter 6's
seed 6:

<!-- recorded: examples/tutorial/ch6 | KV_PLANT=NoWriteDeadline go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ KV_PLANT=NoWriteDeadline dst why /var/folders/…/TestPlanted/6
TestPlanted 6 failed at step 23122: workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):
the same way: kind unfinished, Signature "workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):"

When it became certain: at each step, 16 futures (the run up to it, then fresh randomness)
      step  same way  pass other
         0  2 of 16     14     0  ##
      1445  3 of 16     13     0  ###
...
     17341  0 of 16     16     0
     18063  0 of 16     16     0
     18153  3 of 16     13     0  ###
>    18198  4 of 16     12     0  #####
>    18220  16 of 16     0     0  ####################
     18243  16 of 16     0     0  ####################
...
     23121  16 of 16     0     0  ####################
from the start (step 0, only the configuration kept), 2 of 16 futures fail this way

certain after steps 18199-18220: 4 of 16 the same way at step 18198, 16 of 16 at step 18220
in steps 18199-18220:
     18201    5.91952306s  kv         kv.main              sched  spawn kv/ch6.Serve.func1#1289
     18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: call fault 4 at 5.922345696s: disk.power-loss-in-io on kv/root
     18211   5.922345696s  kv         ch6.Serve.func1      disk   power loss at disk kv/root inside an I/O call
...
     18215   7.088372562s  test       inject/ioloss        fault  inject: restart kv
...
look there: KV_PLANT=… dst explain … 18220; KV_PLANT=… dst debug … 18199

What it needs (11 runs):
  1 of its 8 numbered faults (some only took effect once others were dropped); with the other 7 dropped it still fails the same way, and dropping one of these too doesn't:
    call fault 4: disk.power-loss-in-io at 5.922s, step 18211 (dst explain … 'fault c4')
  replay it with only those: -dst.path='6~1,2,3,c1,c2,c3,c5'
  its fault points (dst.Inject, Buggify, dst.Call points: index.add) fired 52 times; dst why can't drop those yet, so it can't say whether the failure needs them
  per-call faults switched off by class (weaker: it moves every later draw):
    without link.reset: fails the same way
    without disk.power-loss-in-io: passes

What single change avoids it (steps 18199-23122, rise, then on to the failure (PCT): 645 single changes in them, tried the first 64: drops, then swaps where the curve rose most; -trials 645 for all; 129 runs):
  avoids it: without call fault 4 (disk.power-loss-in-io, step 18211)
      futures that fail this way: 3 of 32 with the change, 32 of 32 as it was (with the fault firing)
      replay: -dst.path='6~c4'
  fails the same way without fault event 2 (link.cut, step 18376)
  fails the same way without fault event 3 (link.cut, step 18381)
  61 swaps fail the same way

509 runs in …
```

How to read it:

- **The curve.** Each row is a step and its 16 futures: how many failed the
  same way, passed, or failed another way. Before step 18198, about 2 in
  16 fail, as a fresh run of this setup would. From step 18220 on, all do.
  The rows marked `>` are the **window**: whatever made the failure certain
  happened in the steps between them.
- **The window's events.** Here step 18211 is a power loss of `kv`
  inside a disk call, while clients wait on `kv` with no deadline (the
  bug chapter 6 plants). The goroutines that took the window's steps
  follow, and the first fault after it when that fault is one the failure
  needs (here it isn't, so it isn't printed). The `look there` line has the
  commands for the window's two ends, with the variables the test read.
- **What it needs.** Of the 8 numbered faults it considered (the run's 7,
  and call fault 5, which fired once the others were dropped), only call
  fault 4 is needed: the run with the other seven dropped still fails, and
  also dropping call fault 4 passes. `-dst.path='6~1,2,3,c1,c2,c3,c5'`
  replays that smaller run. The line about fault points counts the times
  `dst.Inject` and `Buggify` points fired; they have no numbers, so
  they were not tried.
- **A window that isn't the cause.** When "what it needs" is settled and
  none of the numbered faults that fired in the window is needed, the
  output says so ("not the cause: fault event 2 fired in this window, but
  ... the failure doesn't need it"), and prints neither the `look there`
  line nor a later fault that isn't needed. A window that starts at the
  run's first step is the setup: the output says the setup's draws decide
  it, prints the seed's configuration (the faults and their settings, the
  run's settings, the devices' draws), the program's own lines and the
  faults, and leaves out the spawns and clock offsets of the setup (their
  count and the `dst trace` command that lists them stay).
- **When it can't say.** If dropping faults lets other faults take effect,
  the answer names them (`fault event 9`), and a fault that only the
  reduced run has is marked as such: it has no moment in the bundle, only
  in the replay of the printed `-dst.path`. If three rounds don't settle
  it, the output says so and doesn't claim "none needed". When fault points
  fired, it says how many times and that it can't drop them; "the run had
  no numbered faults: it fails without any" appears only when no point
  fired either.
- **The class probes** switch a per-call fault off for the whole run.
  That changes every later draw, so it says that the class matters, not
  which call. Trust the numbered drops first.
- **What single change avoids it.** Leaving out call fault 4 alone, with
  everything else as it was, passes, and 29 of 32 futures forked just
  after that change pass too (it is "3 of 32 fail with the change, 32 of
  32 as it was"): the change avoids the failure, not this path's luck. The
  search tried 64 of the 645 single changes in its range, drops first; none
  of the 61 swaps it tried avoids the failure, so among those, no other
  goroutine taking a step instead does. This seed is scheduled by PCT, so
  the range runs on past the window, to the failure (see below).

The search takes 16 evenly spaced steps (plus step 0 and the step before
the failure), then halves the gap with the biggest jump inside the last
rise from below 0.5 to 0.9 or above, until it is 32 steps or fewer. The
[internals](/internals/time-travel#the-search-dst-why) say why.

### The same way

A future fails **the same way** when it has the same kind of failure and,
if the failure names a check (an `Always` or a `Final`), the same check.
A failure that names no check (`h.Fail`, a stuck workload, a panic) is
compared by its `dsttest.Signature`: its first line, with numbers and
quoted values taken out. `-same sig` compares checks' failures by
Signature too, for one symptom of a check only.

Futures that fail another way are counted in the `other` column and named
at the end, most frequent first. When most futures fail another way, the
test fails anyway from there, by something else.

### What the verdict says

There are four verdicts. **Certain after a window** is the one above.

**Certain from the start** means that 9 in 10 futures forked at step 0,
where only this seed's configuration is kept (the faults and settings it
drew), already fail this way. Almost every run with that configuration
fails, so no single moment decides it: the cause is in the setup, or in a
bug that any run hits. It says nothing about other seeds, which draw other
configurations. If every future fails at every measured step, the output
says so ("every future fails from step 0: the failure doesn't depend on
scheduling or faults; look at the setup and the code") and tries no change.
Chapter 2's double apply is like that:

<!-- recorded: examples/tutorial/ch2 | KV_PLANT=NewIDPerAttempt go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ KV_PLANT=NewIDPerAttempt dst why /var/folders/…/TestPlanted/2
...
0  16 of 16     0     0  ####################
...
7922  9 of 16      7     0  ###########
...
certain from the start: 16 of 16 futures forked at step 0 (this seed's configuration, fresh randomness) fail this way, so no single moment decides it; other seeds draw other configurations, and this says nothing about them
less likely after steps 7203-7922: 1.00 -> 0.56
not stable across futures: the share of futures that fail this way fell from 16 of 16 at step 0 to 9 of 16 at step 7922, so "certain from the start" holds for a fresh future, not for one that keeps part of this run: a later draw matters too

What it needs (8 runs):
  1 of its 10 numbered faults (some only took effect once others were dropped); with the other 9 dropped it still fails the same way, and dropping one of these too doesn't:
    fault event 6: link.cut at 8.476s (not in the seed's run: it takes effect once the others are dropped; only the replay below has it)
  replay it with only those: -dst.path='2~1,2,3,4,5,c1,c2,c3,c4'
```

The failure needs a link cut, and every run of this setup has some, so
every future fails. "What it needs" found that out by dropping faults: the
seed's own five fault events and four call faults are not what it needs,
but a link cut that only takes effect once they are dropped is. The dip ("less likely after") is a stretch of the run
after which the failure was less likely for a while.

**Not stable across futures** is said when the share of futures that fail
falls later (by 6 of 16 or more, from a step where at least half failed).
Then a later draw decides part of the failure, and a window is weak
evidence. If the only rise is the recovery from such a fall, no window is
named; the same goes for a curve that reaches 9 in 10 and ends below it
(it is never called "never certain" then). A window whose own jump is
under a quarter is called a gradual or noisy rise. Under race detection
(`-race`, `-dst.race`) the detector's own reports vary between runs, so
the futures are noisy; the output says so once.

**Never certain** means that no step had 9 in 10 of its futures fail this
way (it is not said when some step did and the curve fell again). The failing step's own draws decided it: a rare, lucky seed. The
"from the start" line says how rare.

### What single change avoids it

Where the failure became certain, `dst why` tries **single changes**, each
on its own, with every other random draw kept:

- **A swap.** At a step where more than one goroutine could run, another
  of them takes it. The scheduler still makes its draw for the step, so
  only that step's choice differs, and the goroutines that run after it
  are those the run's draws then pick. A path writes it `@STEP="GOROUTINE"`,
  the goroutine named as the timeline names it.
- **A drop.** One numbered fault that fired there is left out (`~N` or
  `~cN`).

A change after which the seed passes may still be luck: part 1 shows that
what happens after a step is largely decided by the draws after it, and a
change reshuffles them. So `dst why` checks each pass: 16 futures forked
just after the change, against 16 forked just before the choice it
changes, as it was. The change **avoids it** when at most 4 of the 16
futures fail the same way with the change, and at least 6 fewer than as it
was. A second 16 confirms each such change. Any other pass is **on this
path only**.

The example `examples/mistakes/workerpool` plants an ordering bug
(`AddInWorker`): each worker calls `wg.Add(1)` itself, so the
goroutine that waits on the group and closes the results can run before
a worker has started, and that worker's results are lost.

<!-- recorded: examples/mistakes/workerpool | WP_PLANT=AddInWorker go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ WP_PLANT=AddInWorker dst why /var/folders/…/TestPlanted/2
TestPlanted 2 failed at step 659: result 0 is 0, want 200
...
never certain: no step had 90% of its futures fail this way, so the failing step's own draws decide it (a rare, lucky seed)
...
What single change avoids it (steps 628-659, last steps: 34 single changes, all tried; 307 runs):
  avoids it: at step 653 test/workerpool.Map.func1#39 runs instead of test/workerpool.Map.func3#41
      test/workerpool.Map.func1#39 was at go workerpool.Map.func1
      test/workerpool.Map.func3#41 was at go workerpool.Map.func3 and ran to workerpool.Map.func3:96
      futures that fail this way: 1 of 32 with the change, 22 of 32 as it was (the original pick)
      replay: -dst.path='2/@653="test/workerpool.Map.func1#39"'
  passes on this path only (8: futures fail about as often with the change as without it):
    at step 653 test/workerpool.Map.func2#40 runs instead of test/workerpool.Map.func3#41 (futures that fail: 8 of 16 with the change, 10 of 16 as it was; -dst.path='2/@653="test/workerpool.Map.func2#40"')
...
  25 swaps fail the same way
```

At step 653 the closer (`Map.func3`) took the step and ran from its start
through `wg.Wait()`, which returned at once, to `results.Close()` at line
96. The worker (`Map.func1`) hadn't started: its first statement is the
`wg.Add(1)`. Running the worker there instead avoids the failure, and 31
of 32 futures after that pass. That pair is the bug. The replay line runs
that path; `dst debug` and `dst explain` take it too.

The other passes are on this path only: running the producer
(`Map.func2`) there instead passes on this path, but half the futures
after it still fail, about as many as without the change.

The search looks:

- **Where:** the rise of part 1's curve, from its last point below 0.5
  to its first at 0.9 or above (not just its largest jump: a fault can
  decide the failure in a smaller jump of the rise). For a failure that
  was never certain, the last 32 steps. For one certain from the start,
  nowhere: no single moment decides it.
- **In what order:** the drops first, then the swaps where the curve rose
  most, each stretch from its end back. `-trials` (64) caps the number;
  the output says how many were in the range and how many it tried.
- **Under PCT** (half the seeds): a fork keeps every goroutine's priority,
  which was drawn when the goroutine started, so the curve rises there
  and the order those priorities give plays out later. The search goes on
  from the rise to the failure.

What the end of the section says depends on how much it tried:

- When no change passes and it tried them all, the failure **needs more
  than one change**.
- When no change passes among those it tried, but the cap cut the list, it
  says "no single change among the 64 tried avoids it (645 in range)", and
  that `-trials 645` tries them all. It doesn't say the others fail.
- When some pass but none on more than this path, no single change avoids
  it in random futures.

A change after which the seed fails another way is listed apart: it avoids
this failure, not every failure. The [internals](/internals/time-travel#swap-forks)
say why it works this way.

### Call faults

Per-call faults (a power loss inside an I/O call, a reset connection, a
lost datagram, and a fault of your own device's `env.Happens`) are
numbered as they fire, in a sequence of their own: the event log says
`inject: call fault 4 at 5.92s: disk.power-loss-in-io on kv/root`. The
moment `fault c4` is just after it, and a path's `~c4` drops it: at that
call, `Happens` draws as always and answers no. The fault events keep
their numbers (`~3` still drops fault event 3).

### Cost and flags

Chapter 6's seed takes 509 runs, about 5 to 8 seconds on 8 cores: 380 to
find when the failure became certain and what it needs, and 129 for the
single changes. The workerpool seed takes 580 runs in a fraction of a
second. The runs are as long as the seed's: a run of 10 million steps makes
a default `dst why` take minutes. Fewer futures (`-k 8`), a coarser grid
(`-grid 8`), fewer single changes (`-trials 16`, or `-trials 0` for none)
or `-when-only` (neither "what it needs" nor single changes) trade
precision for time. The output says how many runs it made and how long
they took. While it works it prints, about every 5 seconds, the stage it
is in, the runs done of the runs expected, the time elapsed and an
estimate for the stage. It also stops at a wall budget, 3 minutes unless
`-wall` says otherwise (`-wall 0`: none): it starts no run after that,
finishes the few in flight, and prints what it knows. The output lists
each part (when it became certain, what it needs, what single change avoids
it) as complete or not, says what it had done in the part it stopped in
("after the grid and 3 bisections: the window is 125 steps wide, not the 32
asked for"), and gives the command with a bigger budget that starts again.
A part that finished is the same as an unbudgeted search gives, and runs
that fit in the budget answer exactly as before. A flag that sets a count (`-k`, `-grid`, `-budget`, `-needs`,
`-window`) is 1 or more; `dst why` refuses 0 rather than use the default.

| Flag | Meaning |
|---|---|
| `-k N` | futures per step (16) |
| `-grid N` | evenly spaced steps measured first (16) |
| `-window N` | halve the biggest jump down to this many steps (32) |
| `-budget N` | halvings at most (12) |
| `-when-only` | only when it became certain |
| `-needs N` | runs "what it needs" may make (100) |
| `-trials N` | single changes to try at most (64; 0: none) |
| `-wall D` | stop starting runs after this much wall time (3m; 0: none) |
| `-same sig` | compare by Signature, even a check's failures |
| `-json` | the answer as one object, for an agent |
| `-dir DIR` | build and run the test from this directory |

(`dst why`'s `-window` is a number of steps, the width the search stops
halving at. `dst explain`'s `-window` is a duration: how far back before
the failure a fault counts as active.)

## Who woke it? Wakers across hosts

A goroutine that waits in a `Read`, an `Accept`, a `Dial` or a disk call is
woken by a device's delivery, and the scheduler only knows that "a callback
of the network" ran. The World layer knows more: it sees the bytes. In the
bundle's rerun it keeps what each `Write` wrote and nobody has read yet, and
when a `Read` returns after the goroutine waited, it compares the bytes the
`Read` got with the head of what was written. The `Write` whose bytes they
are is the waker, with its step and goroutine, on the other host.

Chapter 6's seed 6, at step 61 (`dst explain DIR 61`): `workload3` is about
to run, and the line under it says which write its read returned, on `kv`:

<!-- recorded: examples/tutorial/ch6 | KV_PLANT=NoWriteDeadline go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ KV_PLANT=NoWriteDeadline dst explain /var/folders/…/TestPlanted/6 61
TestPlanted 6 at step 61, 7.399126ms simulated
  just before test/workload3#6 runs (step 61)   [moment: 61]
  ...

kv:
  kv/ch6.Serve.func1#8 [waiting] read from test:40000 on dst.Cond#6
      last woken by bytes 0–5 of test:40000 -> kv:7000, written at step 32 by test/workload3#6
  kv/kv.main#2 [waiting] accept on kv:7000 on dst.Cond#5
      last woken by a dial from test:40002 (Dial at step 18 by test/workload1#4)
  ...

test:
  test/workload3#6 runs this step
      last woken by bytes 0–7 of kv:7000 -> test:40000, written at step 36 by kv/ch6.Serve.func1#8
  ...
```

The same works for datagrams. The heartbeat example's monitor reads
datagrams its workers send; with the planted bug `NoSeq`, its failure
bundle says which send woke it. A datagram is matched by its sender's
address, its size and its payload's hash:

<!-- recorded: examples/mistakes/heartbeat | HEARTBEAT_PLANT=NoSeq go test -run '^TestPlantedDemo$' -dst.corpus=false -->
```text
$ HEARTBEAT_PLANT=NoSeq dst explain /var/folders/…/TestPlantedDemo/36
TestPlantedDemo 36 failed: fail
  zombie: the monitor saw w0 leave, then active again
  ...

goroutines involved:
  monitor.main on monitor: took the failing step
    last woken by a datagram from w0:40001 (23 bytes), sent at step 609 by w0/w0.main#5
  ...
```

What the line can say:

| It names | When |
|---|---|
| **bytes N–M of A -> B, written at step S by G** | a `Read` that waited returned bytes. G is the goroutine whose `Write` held the first byte; "(and k more writes)" if the read got several |
| **the end of A -> B: G closed it at step S** | a `Read` ended in EOF after the peer's `Close` or `CloseWrite` |
| **a reset of A -> B: its peer's call at step S failed with it** | a `Read` ended in a reset, and the peer's `Write` or `Read` failed first. The call fault that fired in it is named (`call fault c4`) |
| **a datagram from A (N bytes), sent at step S by G** | a datagram receive |
| **a dial from A (Dial at step S by G)**, and **the listener on A answering** | an `Accept` or a `Dial` that waited |
| **the end of its own Sync of data/wal (began at step S, took X)** | a file call that waited out its latency. Nobody else wakes a file call |
| **its read deadline, set at step S** | a `Read` that ended in a timeout |

How sure it is is part of the line. **Certain** means the connection paired
by its two addresses and every byte compared equal. Anything less says why:

- "(probably: one of 3 identical datagrams from w2:40000, sent at steps ...)"
  when the sender sent identical payloads (a heartbeat with no counter): a
  duplicate or a dropped one can't be told from the bytes.
- "(probably: the bytes weren't compared ...)" when `io.Copy`'s `ReadFrom`
  or `WriteTo` moved the bytes, which the World never sees, or when a
  connection held more than 64 MiB unread.
- "its call returned 14 bytes (the other side's call isn't known: the bytes
  differ from what was written ...)" when a device changes a stream's bytes,
  or "its network's addresses don't pair up" when an accepted connection
  reports other addresses than its dialer's (`[::]:7000` for `kv:7000`).
  A line like that never names a writer: a wrong cause would send you to
  the wrong code, an unknown one only costs a search.

### `waker` and `wake-step`

Two moments go to a wake, and they answer different questions:

- **`waker`** goes to the cause the links name: just before the other
  side's `Write`, `Close`, datagram send or `Dial` runs, on another host. In
  a debug session, `goto waker` at a goroutine that was woken by a write
  restarts the run to just before the writer's step. When the bundle names
  no cause for the wake, it is the same as `wake-step`.
- **`wake-step`** goes to the step after which the scheduler made the
  goroutine runnable. Either the goroutine that took that step woke it, or
  a timer or a device's callback that ran right after it did. The step
  list records which, and the moment's text says it ("the goroutine that
  took step N woke it", "its own Sleep timer did", "a timer or callback
  did"). A bundle written before the step list recorded it can't say; the
  cluster at that step, with its "last woken by" lines, shows which.

In `where` and in the timeline's panel the cause is the same line, and the
panel's "step N" is a link to the writer's step.

The links are in the bundle (`links.tsv.gz`, one line per wake that has
one), written by the rerun that makes the bundle. A live replay (`-dst.at`,
`-dst.breakat`) has not seen the end of a call that hasn't returned yet, so
the cause of a goroutine that is woken but hasn't run comes from the
bundle. A bundle written before links has none; `dst explain` says so, and
`dst replay` writes a new one. If the rerun with links does not reproduce
the sweep's run (a device's address getter that waits, say), the bundle is
written without them, and its manifest says why under `extra`.

## Moments

A **moment** names a point in the run by what happened, not by a step
number. Every command that takes a moment takes the same forms:

| Moment | Means |
|---|---|
| `fail` | the failing step (the default) |
| `4812` | step 4812 |
| `t=12.4ms` | the first step at or after simulated 12.4 ms |
| `fault 4` | after fault event 4 fired (the number the event log shows: `fault event 1 at 4.28s: link.cut`) |
| `fault c4` | after call fault 4 fired: the 4th firing of a per-call fault (`call fault 4 at 5.92s: disk.power-loss-in-io on kv/root`) |
| `log "applied"` | after the first line that contains the text, among your `dst.Logf` and `h.Logf` lines (kind `user` in `dst trace`, also `-kind log`) and the kit's own (kind `fault`: `inject: restart kv`, the faults' lines) (`#2` after it: the second) |
| `mark "leader elected"` | after the first time the marker was reached (`#2`, and so on) |
| `watch total` | after the first change of the watch named `total` (`#2`, and so on) |
| `prev G`, `next G` | before the step before (or after) the current one that goroutine G took (a name with a space, such as a service's `serve get`, may be in quotes: `prev "serve get"`) |
| `waker` | before what woke the goroutine that runs here: the other side's call, on another host, when the bundle's links name it; else the same as `wake-step` ([above](#waker-and-wake-step)) |
| `wake-step` | before the step after which the scheduler made the goroutine that runs here runnable: that step's goroutine, or a timer or callback right after it, woke it (the text says which) |
| `-1`, `+3` | steps before and after the current one |

Any of them can be followed by an offset after a space, such as
`fault 4 +1` or `fail -2`. A goroutine G is a name (`workload3`) or a full
`host/name#n` (`test/workload3#6`). Write a moment that has spaces in
quotes for your shell: `dst explain DIR 'watch "requests waiting"'`. A
moment that is only an offset (`-1`) is read as a moment, not a flag, after
the bundle:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ KV_PLANT=NoWriteDeadline dst explain /var/folders/…/TestPlanted/6 -1
TestPlanted 6 at step 23121, 21.320847542s simulated
  just before test/workload1#4 runs (-1 step from step 23122)   [moment: -1]
  ...
```

Two words matter:

- **Just after** an event (a fault, a log line, a marker, a watch change)
  means the start of the step after the one the event happened in. The
  cluster has the fault in effect, the line written, the value changed.
- **Just before** a step means the start of that step, so a goroutine that
  you name is about to run.

An event in the run's last step has no step after it. Its moment then
resolves to the start of that last step, which doesn't have the event in
effect yet, and the output says so ("the run ends in this step, so this is
its start"). The commands `dst why` prints work the same way.

Moments resolve from the bundle's events and step list, without running
anything. A moment that names nothing, or that is outside the run, or a
goroutine name that several goroutines have, is an error that lists what
was close, never a nearby step. `log` and `mark` take the first match, or
the one a `#N` picks:

```text
$ dst explain DIR zzz
dst explain: moment "zzz": unknown moment; the kinds are fail, a step number, t=DURATION, fault N, fault cN, log "TEXT", mark "NAME", watch "NAME", prev G, next G, waker, wake-step, and +N or -N
```

Relative moments (`prev`, `next`, `waker`, `wake-step`, `+N`) count from the
failing step in `dst explain` and `dst trace`. In a debug session they
count from the kit's last stop, which is where the last `goto` or the start
put you, not where a breakpoint of yours has taken the program since.
Outside a session there is no way to ask "who woke the goroutine at step
61?" other than `dst explain DIR 61`, which prints it.

## Watches

A **watch** follows a value through the run. `h.Watch` takes a name and a
function that returns the value now:

<<< @/../examples/tutorial/ch6/kv_test.go#watch

The function is called between steps, after each step, and each time its
value differs from the step before's (compared as `fmt.Sprint` shows it),
the run logs an event of kind `watch`: the step, the old and the new value,
and the goroutine that ran the step. The value at the start is the
baseline, not a change. You can use these:

- `dst trace DIR -kind watch` lists every change.
- The moment `watch NAME` (`#2` for the second) is just after a change.
- `dst explain` shows each watch's value at its moment, and the session's
  `watches` shows them at the stop.

[`h.Progress`](/guides/guided-exploration) quantities and
[`h.State`](/guides/guided-exploration) hashes are watches you already
have. They are logged the same way as `progress NAME` and `state #i`.

Rules for the function:

- **It may read the system's state and must not use the World.** It runs
  as an `Always` does.
- **It must be cheap and read-only,** and return the same value each time
  it is read at one step. A watch that doesn't is turned off with a
  warning in the bundle's manifest (a slice built from a map's order is the
  usual cause: sort it).
- **A name is used once.** A second watch of a name, or a name that starts
  with `progress ` or `state #`, fails the run.

A watch costs a sweep nothing. Its function is called only in a run that
records events: a bundle's rerun, `dst explain` and `dst debug`, or a
`-dst.v` replay. A failing seed's bundle therefore holds the changes. A
watch that changes in the run's first step isn't logged ([limits](/limits#time-travel-debugging)).

## What it can't do

Time travel here is a replay, not a reverse execution. The headline limits:

- A `goto` replays from the start of the run, so a far moment of a long run
  takes as long as the run does, forwards or backwards.
- It works on a failing seed whose bundle you have, and on the code that
  wrote the bundle: the drift check stops the rest.
- A debug binary is built without optimisations, so a race or a timing
  that depends on them is not the one you debug. The run's steps are the
  same.
- `dst why`'s curve is a share of 16 futures, so it is rough, and its
  search tries single changes, never two, up to a cap.

The [limits](/limits#time-travel-debugging) list these and the rest, each
with its reason and what to do about it.

## The knobs

| Command or flag | Meaning |
|---|---|
| `dst explain DIR [MOMENT]` | the cluster at a moment (default: the failure) |
| `dst debug DIR [MOMENT]` | a Delve session at a moment |
| `dst debug -print` | print the `dlv test` command, and start nothing |
| `dst debug -script` | print the init file's path, and start nothing |
| `dst debug -vscode` | print a `launch.json` configuration |
| `-dir DIR` | build the test binary from this directory, in the module that has the test |
| `dst trace -at M`, `-from M`, `-to M` | events around, from and until a moment |
| `dst timeline DIR -serve` | the timeline page with a step slider and explain panel |
| `dst why DIR` | when the failure became certain, the faults it needs, and what single change avoids it ([flags](#cost-and-flags)) |
| `DST_DLV` | the `dlv` to use |
| `-dst.at=N`, `-dst.athash` | the test flags `dst explain` uses (internal) |
| `-dst.breakat=M`, `-dst.momentsfrom=DIR`, `-dst.from=STEP` | the test flags `dst debug` uses |
| `-dst.why=FILE` | the test flag `dst why` uses (internal) |

The [flags](/reference/flags) have the rest.

Next: [Finding rare bugs](/guides/guided-exploration).
