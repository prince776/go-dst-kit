# Time-travel debugging

A failing seed tells you that something went wrong, and at which step. It
doesn't tell you what the cluster looked like a second earlier, or which
write left a replica behind. You want to stop in the middle of the run,
look around, and go back.

**Time-travel debugging** does that for a failing seed. The run is
deterministic, so the run is the recording: to be at any moment of it, run
the seed again and stop there. Nothing is recorded during the sweep, and
nothing changes in your program.

These tools use it:

- `dst explain DIR MOMENT` prints the cluster at a moment.
- `dst debug DIR [MOMENT]` starts [Delve](https://github.com/go-delve/delve)
  there, and lets you `goto` another moment.
- `h.Watch` follows a value through the run, so a moment can be "when it
  changed".
- `dst why DIR` forks the run to find when the failure became certain,
  which faults it needs, and what single change avoids it
  ([below](#why-did-it-fail)).

It is experimental, and works on any platform Delve runs on, with no
recorder. [Chapter 6](/tutorial/6-a-failing-seed) uses it on one failure.
The examples below are from that chapter's seed 6.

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
| `log "applied"` | after the first `dst.Logf` or `h.Logf` line that contains the text (`#2` after it: the second) |
| `mark "leader elected"` | after the first time the marker was reached (`#2`, and so on) |
| `watch total` | after the first change of the watch named `total` (`#2`, and so on) |
| `prev G`, `next G` | before the step before (or after) the current one that goroutine G took |
| `waker` | before what woke the goroutine that runs here: the other side's `Write`, `Close`, datagram send or `Dial`, on another host, when the bundle's I/O links name it ([wakers across hosts](#who-woke-it-wakers-across-hosts)); else the step that woke it |
| `woken` | before the step that woke the goroutine that runs here (a goroutine, or a timer or callback right after it), whatever the links say |
| `-1`, `+3` | steps before and after the current one |

Any of them can be followed by an offset after a space, such as
`fault 4 +1` or `fail -2`. A goroutine G is a name (`workload3`) or a full
`host/name#n` (`test/workload3#6`). Write a moment that has spaces in
quotes for your shell: `dst explain DIR 'watch "requests waiting"'`.

Two words matter:

- **Just after** an event (a fault, a log line, a marker, a watch change)
  means the start of the step after the one the event happened in. The
  cluster has the fault in effect, the line written, the value changed.
- **Just before** a step means the start of that step, so a goroutine that
  you name is about to run.

Moments resolve from the bundle's events and step list, without running
anything. A moment that names nothing, or that several things match, is an
error that lists what was close. It is never a guess:

```text
$ dst explain DIR zzz
dst explain: moment "zzz": unknown moment; the kinds are fail, a step number, t=DURATION, fault N, fault cN, log "TEXT", mark "NAME", watch "NAME", prev G, next G, waker, woken, and +N or -N
```

## What did the cluster look like?

`dst explain DIR MOMENT` runs the seed to the moment and prints the cluster
there. Here is chapter 6's failure at the first change of its watch
`requests waiting over 1s` from 0 to 3 after the power loss, the fifth
change (`#5`). `dst explain` runs the test again, so it needs what the
test reads, as the seed's replay line does. Chapter 6 plants its bug from
the variable `KV_PLANT`:

<!-- recorded: examples/tutorial/ch6 | KV_PLANT=NoWriteDeadline go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ KV_PLANT=NoWriteDeadline dst explain /var/folders/…/TestPlanted/6 'watch "requests waiting over 1s" #5'
TestPlanted 6 at step 18215, 7.088372562s simulated
  just after watch "requests waiting over 1s" changed (#5) in step 18214: 0 -> 3   [moment: watch "requests waiting over 1s" #5]
  step 18215, which starts here, is taken by test/inject/ioloss#1290
  the run's failure: workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):
  ...

faults active:
  down kv since 5.922345696s (disk.power-loss-in-io, event 0)

kv2:
  kv2/kv2.main#3 [waiting] accept on kv2:7000 on dst.Cond#2
      last woken by a dial from kv:40090 (Dial at step 18180 by kv/ch6_test.TestPlanted.setup.func1.2.1#7)
      ch6.ServeReplica (kv.go:260)
      ch6_test.TestPlanted.setup.func1.3 (kv_test.go:51)

test:
  test/inject/ioloss#1290 runs this step
      last woken by its own Sleep timer, armed at step 18212, after step 18214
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
  Without a moment, `dst explain` shows the failure as before, plus each
  goroutine's waker.
- **Faults active** are the faults in effect at that step, with when each
  began.
- **Groups.** Goroutines that wait at the same code on the same kind of
  object are one entry, with the stack once. Each is shown by host and
  process, and stuck ones come first. Stacks are cut to your program's
  frames, as short sites (`ch6.(*Client).try (kv.go:362)`).
- **Wakers.** Under each goroutine is how it last became runnable: the
  step and goroutine that woke it, and the object it was waiting at (a
  channel, a lock, a timer). When the wake came through the network or a
  disk, the line names the call that caused it, on the other host or in
  the goroutine's own disk call ([below](#who-woke-it-wakers-across-hosts)).
  A wake the kit can't name still says only "a callback of" the machine
  ([limits](/limits#time-travel-debugging)).
- **Components** print their `Describe()`. **Watches** print their values.

`-json` gives the same as one object, for an agent or a script. A waker
with a named cause has it as `waker.cause`.

### Who woke it: wakers across hosts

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
| **the end of its own Sync of data/wal (began at step S, took X)** | a file call that waited out its latency. Nobody else wakes a file call: the old "its own Sleep timer" said less |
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
  the wrong code, an unknown one only costs the same search as before.

The moment `waker` goes there: in a debug session, `goto waker` at a
goroutine that was woken by a write restarts the run to just before the
writer's step, on the other host. Without a link it is where it was, before
the step that woke the goroutine; `woken` is that always. In `where` and in
the timeline's panel the cause is the same line, and the panel's "step N" is a
link to the writer's step.

The links are in the bundle (`links.tsv.gz`, one line per wake that has
one), written by the rerun that makes the bundle. A live replay (`-dst.at`,
`-dst.breakat`) has not seen the end of a call that hasn't returned yet, so
the cause of a goroutine that is woken but hasn't run comes from the
bundle. A bundle written before this has no links; `dst explain` says so,
and `dst replay` writes a new one. If the rerun with links does not
reproduce the sweep's run (a device's address getter that waits, say), the
bundle is written without them, and its manifest says why under `extra`.

### The drift check

The run that `dst explain` makes must play the bundle's run. Before it
prints, it compares the scheduler's decisions up to the moment's step with
the bundle's. If you edited the program since the seed failed, or the
binary is from another Go or kit, it stops and says where the runs part:

```text
$ KV_PLANT=NoWriteDeadline dst explain DIR 'fault 1'
dst explain: this code no longer plays the bundle's run (an edited program, or a binary or toolchain that isn't the one that wrote it):
  first difference at step 75, in the scheduling decisions, the time (the code just before it decided something the seed didn't):
    run A at 17.263347ms: ran test/workload2#5 (resuming at ...setup.func1.4:78); before it: kv/ch6.Serve.func1#10, ...
    run B at 18.263347ms: ran test/workload2#5 (resuming at ...setup.func1.4:78); before it: kv/ch6.Serve.func1#10, ...
```

Here a `Sleep` before the failure was lengthened by 1 ms. Fix the edit, or
run the seed again to get a new bundle.

## Look around in a page

`dst timeline DIR` writes the bundle's timeline page (lanes, faults,
events) as a file that opens from disk. With `-serve` the same page is
served from your machine, and it can ask `dst explain` for any step:

```text
$ KV_PLANT=NoWriteDeadline dst timeline DIR -serve -dir .
http://127.0.0.1:52341/
```

Open the URL. The page now has a **step slider** and a side panel. Move the
slider and the panel shows what `dst explain -json` gives for that step:
the goroutines with their waits and wakers, the faults, the components and
the watches. These also set the panel:

- click an event's tick: the cluster just after it;
- click a fault's band: the cluster at `fault N`;
- click "woken by ... at step N" under a goroutine: the cluster at that step.

Every event row under the timeline has **debug here**: it copies
`dst debug DIR MOMENT`, to paste in a terminal and step through the same
moment in Delve.

Things to know:
- The server listens on 127.0.0.1 only, and answers only requests that
  name it. Stop it with Ctrl-C.
- A replay takes what `dst explain DIR MOMENT` takes (about two seconds
  for the tutorial's seed). Moving the slider again cancels the replay in
  progress; replays never run side by side.
- It replays with this shell's environment and the module in `-dir`. A
  variable the test read that you didn't set, or a program edited since the
  seed failed, shows the same message `dst explain` prints, in the panel.
- Without `-serve`, nothing changes: the page opens from disk and shows
  no slider.

## Step through it

`dst debug DIR [MOMENT]` starts Delve on the seed and stops at the moment
(the failure by default). The first run builds a test binary without
optimisations (`-gcflags=all=-N -l`), so a variable isn't `<optimized
out>`, and keeps it in `DIR/.dst-at`. A later session starts at once.

Install Delve first (`go install github.com/go-delve/delve/cmd/dlv@latest`,
version 1.27.2 or newer). `dst` finds it in `DST_DLV`, on your `PATH`, or
in `$GOBIN`, and says so when it can't.

At every stop, `dst debug` prints where you are, and then stops in your
code: on the line where the step resumes, in the goroutine's own frame, so
`next` and `step` work at once. Only the kit's code between its trap and
that line runs to get there, so the program's state is what it was at the
step's start.

If the replay reads environment variables (the tutorial's chapter 6 plants
its bug from `KV_PLANT`), set them as they were. The bundle records their
names, never their values, and `dst explain` and `dst debug` stop with a
message when one that was set is unset now.

```text
$ KV_PLANT=NoWriteDeadline dst debug DIR
step 23122, 21.33s simulated
moment fail: the failing step
just before test/main#0 runs (on test)
  last woken by its own Sleep timer, armed at step 23120, after step 23121
recent events:
  step 23068 21.27432061s test workload3 watch: requests waiting over 1s: 2 -> 1
  step 23071 21.282345696s   net: keep-alive probe test:40762 -> kv:7000 answered with a reset (the host rebooted)
  ...
> dsttest.(*Harness).unfinished() .../dsttest/checks.go:253 (PC: 0x104fe0a34)
Frame 0: .../dsttest/checks.go:253 (PC: 104fe0a34)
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
  and stops there. It takes the forms above.
- **`watches`** prints each watch's value at this step, and its changes
  before it.

Delve's own commands work as always: `goroutines -l`, `print`, `stack`,
`break`. Each simulated goroutine carries a label with its full name, such
as `test/workload1#4`, so `goroutines -l` reads like the timeline. The
label is set only while you debug.

### A short session

Going back to the moment a watch changed, and then into the code:

```text
(dlv) goto watch "requests waiting over 1s" #5
step 18215, 7.088372562s simulated
moment watch "requests waiting over 1s" #5: watch "requests waiting over 1s" changed (#5) in step 18214: 0 -> 3
just before test/inject/ioloss#1290 runs (on test)
  last woken by its own Sleep timer, armed at step 18212, after step 18214
recent events:
  step 18211 5.922345696s kv ch6.Serve.func1 disk: disk kv/root crashed: 1 unsynced operations lost, torn=false, files with holes=0
  ...
  step 18214 6.948508403s test workload2 watch: requests waiting over 1s: 0 -> 3
> dsttest.(*Harness).restartAfterPowerLoss.func1() .../dsttest/host.go:299 (PC: 0x100c8cfc0)
Frame 0: .../dsttest/host.go:299 (PC: 100c8cfc0)
   298:			w.Sleep(down)
=> 299:			if h.Phase() == Faulty && m.Dead() && m.m.M.Incarnation == inc {
   300:				h.Logf("inject: restart %s", m.Name())
(dlv) next
> dsttest.(*Harness).restartAfterPowerLoss.func1() .../dsttest/host.go:300
(dlv) where
step 18215, 7.088372562s simulated
...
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
and reports the stop there, so `next` and `step` work at once. **`into`**
did this by hand in earlier versions; it stays as a command that does
nothing. A step that has no frame of yours, because the goroutine is the
kit's own (the runner's check phase, as at `fail` above), stops in the
innermost frame outside the scheduler and the World layer.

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
> [Breakpoint 1] ch6.(*Client).try() ./kv.go:349
(dlv) where
stopped in your code, in step 3776 (the kit's last stop was at step 3772; `goto` replays to a moment)
```

A `goto` that names nothing leaves you where you are, with the resolver's
error and its candidates. It costs a replay, because the script can't ask
the running program to resolve it.

### The drift check, in a session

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

What VS Code's Debug Console can't do is run `where`, `goto` or
`watches`. Its Go debugger talks to Delve through the Debug Adapter
Protocol, and the protocol's `evaluate` request accepts only a few Delve
commands (`help`, `config`, `sources`, `types`, `target` and
`examinemem`, after a `dlv ` prefix). It has no Starlark and no
`restart`. What works there is evaluating the plain Go expression
`dsttest.debugWhere`, which holds the same facts as `where`: the step,
the time, the goroutine, its waker, the frames and the last events.

For GoLand and other IDEs, use `dst debug DIR MOMENT -print`, which prints
the `dlv test` command. Start a run configuration with the same arguments,
and add `-dst.momentsfrom=DIR` for a moment.

To start Delve yourself, `dst debug DIR MOMENT -script` prints the path of
the init file that has the kit's commands.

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
  it is read at one step. A watch that doesn't fails the run with a message
  that names it (a slice built from a map's order is the usual cause: sort
  it).
- **A name is used once.** A second watch of a name, or a name that starts
  with `progress ` or `state #`, fails the run.

A watch costs a sweep nothing. Its function is called only in a run that
records events: a bundle's rerun, `dst explain` and `dst debug`, or a
`-dst.v` replay. A failing seed's bundle therefore holds the changes. A
watch that changes in the run's first step isn't logged ([limits](/limits#time-travel-debugging)).

## Events around a moment

`dst trace` takes moments in `-from`, `-to` and `-at`:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/6 -at 'fault 1' -around 3
   15878   4.268721363s  kv         kv.main              sched  spawn kv/ch6.Serve.func1#1126
   15892   4.273297599s  kv         kv.main              sched  spawn kv/ch6.Serve.func1#1127
   15904   4.275550095s  kv         kv.main              sched  spawn kv/ch6.Serve.func1#1128
   15917   4.280847298s  test       main                 fault  inject: fault event 1 at 4.280847298s: link.cut
   15917   4.280847298s  test       main                 net    block test -> kv
   15917   4.280847298s  test       main                 net    block index -> kv
   15917   4.280847298s  test       main                 net    block kv -> test
```

`-at` shows the events of the moment's step, with `-around N` before and
after (10 by default). `-from` and `-to` take a duration or a moment.

## What it can't do

Time travel here is a replay, not a reverse execution:

- A `goto` replays from the start of the run. A far moment of a long run
  takes as long as the run does, and `goto` backwards costs the same as
  forwards. Replaying chapter 6's seed to its end, 23,122 steps, takes
  about two seconds.
- It works on a failing seed whose bundle you have, and on the code that
  wrote the bundle (the drift check stops the rest).
- A device's wake-up (a network delivery, a disk completion) names the
  machine that woke the goroutine, not the goroutine behind it.
- A debug binary is built without optimisations, so a race or a timing
  that depends on them is not the one you debug. The run's steps are the
  same.
- The VS Code Debug Console can't run the session's commands (above).
- `dst why`'s p is a share of 16 futures, so it is rough: about ±0.12 near
  one half. `-k 32` halves the variance, at twice the runs.
- A fork keeps what was already set up at its step: armed timers (the next
  fault's time), messages in flight. The window is where the failure
  became certain, and the event that carries it out can come just after
  it. `dst why` prints the first fault after the window for that reason.
- Fault points (`dst.Inject`, `dst.Buggify`) aren't numbered, so "what it
  needs" can't name one; the per-call faults of devices are.
- A swap changes which goroutine takes a step, not which case a `select`
  with several ready cases takes. Goroutines woken by timers at one
  instant don't race: each runs before the next timer fires, so there is
  no swap between them.
- Under PCT scheduling (half the seeds) a fork keeps every goroutine's
  priority, so the curve rises where the goroutines were started, and a
  future after a swap keeps the order the priorities give.

The [limits](/limits#time-travel-debugging) list them with their
reasons.

## The knobs

| Flag | Meaning |
|---|---|
| `dst explain DIR MOMENT` | the cluster at a moment (default: the failure) |
| `dst debug DIR [MOMENT]` | a Delve session at a moment |
| `dst debug -print` | print the `dlv test` command, and start nothing |
| `dst debug -script` | print the init file's path, and start nothing |
| `dst debug -vscode` | print a `launch.json` configuration |
| `-dir DIR` | build the test binary from this directory, in the module that has the test |
| `dst trace -at M`, `-from M`, `-to M` | events around, from and until a moment |
| `dst why DIR` | when the failure became certain, the faults it needs, and what single change avoids it ([flags](#cost)) |
| `DST_DLV` | the `dlv` to use |
| `-dst.at=N`, `-dst.athash` | the test flags `dst explain` uses (internal) |
| `-dst.breakat=M`, `-dst.momentsfrom=DIR`, `-dst.from=STEP` | the test flags `dst debug` uses |
| `-dst.why=FILE` | the test flag `dst why` uses (internal) |

The [flags](/reference/flags) have the rest.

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
  still fails the same way. What is left is what the failure needs.
- **What single change avoids it?** Where the failure became certain, it
  tries each single change with every other random draw kept: another
  goroutine taking a step (a **swap**), or one fault left out. It reports
  the changes after which the seed passes, and checks each against luck
  ([below](#what-single-change-avoids-it)).

It runs the test binary that `dst explain` uses, and the runs go through
the test's worker processes. Chapter 6's seed 6:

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
next fault after it: step 18376: inject: fault event 2 at 7.603128462s: link.cut
look there: dst explain … 18220; dst debug … 18199

What it needs (6 runs):
1 of its 7 numbered faults; with the other 6 dropped it still fails the same way, and dropping one of these too doesn't:
call fault 4: disk.power-loss-in-io at 5.922s, step 18211 (dst explain … 'fault c4')
replay it with only those: -dst.path=6~1,2,3,c1,c2,c3
per-call faults switched off by class (weaker: it moves every later draw):
without link.reset: fails the same way
without disk.power-loss-in-io: passes

What single change avoids it (steps 18199-23122, rise, then on to the failure (PCT): 645 single changes in them, tried the first 64: drops, then swaps where the curve rose most; -trials 645 for all; 129 runs):
avoids it: without call fault 4 (disk.power-loss-in-io, step 18211)
futures: 3 of 32 fail this way after the change, 32 of 32 without it
replay: -dst.path=6~c4
fails the same way without fault event 2 (link.cut, step 18376)
fails the same way without fault event 3 (link.cut, step 18381)
61 swaps fail the same way

504 runs in …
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
  follow, and the first fault after it.
- **What it needs.** Of the run's 7 numbered faults, only call fault 4 is
  needed: the run with the other six dropped still fails, and also
  dropping call fault 4 passes. `-dst.path=6~1,2,3,c1,c2,c3` replays that
  smaller run.
- **The class probes** switch a per-call fault off for the whole run.
  That changes every later draw, so it says that the class matters, not
  which call. Trust the numbered drops first.
- **What single change avoids it.** Leaving out call fault 4 alone, with
  everything else as it was, passes, and 29 of 32 futures forked just
  after that change pass too: the change avoids the failure, not this
  path's luck. No swap of goroutines does: the bug is a fault's, not an
  order's. This seed is scheduled by PCT, so the search goes on past the
  window ([below](#what-single-change-avoids-it)).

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

There are three verdicts. **Certain after a window** is the one above.

**Certain from the start** means that 9 in 10 futures forked at step 0,
where only the configuration is kept, already fail this way. Almost every
run under this setup fails, so no single moment decides it: the cause is
in the setup, or in a bug that any run hits. Chapter 2's double apply is
like that:

<!-- recorded: examples/tutorial/ch2 | KV_PLANT=NewIDPerAttempt go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ KV_PLANT=NewIDPerAttempt dst why /var/folders/…/TestPlanted/2
...
0  16 of 16     0     0  ####################
...
7922  9 of 16      7     0  ###########
...
certain from the start: almost every run under this setup fails this way, so no single moment decides it
less likely after steps 7203-7922: 1.00 -> 0.56

What it needs (2 runs):
none of its 7 numbered faults: with all of them dropped it still fails the same way (2~1,2,3,4,c1,c2,c3)
```

Even with every fault dropped, the client's retries with a new id apply
some write twice. The dip ("less likely after") is a stretch of the run
after which the failure was less likely for a while.

**Never certain** means that no step had 9 in 10 of its futures fail this
way. The failing step's own draws decided it: a rare, lucky seed. The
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
changes, without it. The change **avoids it** when at most 4 of the 16
futures fail the same way after it, and at least 6 fewer than without it.
A second 16 confirms each such change. Any other pass is **on this path
only**.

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
futures: 1 of 32 fail this way after the change, 22 of 32 without it
replay: -dst.path='2/@653="test/workerpool.Map.func1#39"'
passes on this path only (8: futures fail about as often with the change as without it):
at step 653 test/workerpool.Map.func2#40 runs instead of test/workerpool.Map.func3#41 (futures: 8 of 16 with it, 10 of 16 without; -dst.path='2/@653="test/workerpool.Map.func2#40"')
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
after it still fail, about as many as without it.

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

When no change passes, it says the failure **needs more than one
change**. When some pass but none on more than this path, it says that no
single change avoids it in random futures. A change after which the seed
fails another way is listed apart: it avoids this failure, not every
failure. The [internals](/internals/time-travel#swap-forks) say why it
works this way.

### Call faults

Per-call faults (a power loss inside an I/O call, a reset connection, a
lost datagram, and a fault of your own device's `env.Happens`) are
numbered as they fire, in a sequence of their own: the event log says
`inject: call fault 4 at 5.92s: disk.power-loss-in-io on kv/root`. The
moment `fault c4` is just after it, and a path's `~c4` drops it: at that
call, `Happens` draws as always and answers no. The fault events keep
their numbers (`~3` still drops fault event 3).

### Cost

Chapter 6's seed takes 504 runs, about 8 seconds on 8 cores: 375 to find
when the failure became certain and what it needs, and 129 for the single
changes. The workerpool seed takes 580 runs in a fraction of a second.
The runs are as long as the seed's: a run of 10 million steps makes a
default `dst why` take minutes. Fewer futures (`-k 8`), a coarser grid
(`-grid 8`), fewer single changes (`-trials 16`, or `-trials 0` for none)
or `-when-only` (neither "what it needs" nor single changes) trade
precision for time. The output says how many runs it made and how long
they took.

| Flag | Meaning |
|---|---|
| `-k N` | futures per step (16) |
| `-grid N` | evenly spaced steps measured first (16) |
| `-window N` | halve the biggest jump down to this many steps (32) |
| `-budget N` | halvings at most (12) |
| `-when-only` | only when it became certain |
| `-needs N` | runs "what it needs" may make (100) |
| `-trials N` | single changes to try at most (64; 0: none) |
| `-same sig` | compare by Signature, even a check's failures |
| `-json` | the answer as one object, for an agent |
| `-dir DIR` | build and run the test from this directory |

Next: [Finding rare bugs](/guides/guided-exploration).
