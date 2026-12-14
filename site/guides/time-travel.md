# Time-travel debugging

A failing seed tells you that something went wrong, and at which step. It
doesn't tell you what the cluster looked like a second earlier, or which
write left a replica behind. You want to stop in the middle of the run,
look around, and go back.

**Time-travel debugging** does that for a failing seed. The run is
deterministic, so the run is the recording: to be at any moment of it, run
the seed again and stop there. Nothing is recorded during the sweep, and
nothing changes in your program.

Three tools use it:

- `dst explain DIR MOMENT` prints the cluster at a moment.
- `dst debug DIR [MOMENT]` starts [Delve](https://github.com/go-delve/delve)
  there, and lets you `goto` another moment.
- `h.Watch` follows a value through the run, so a moment can be "when it
  changed".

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
| `log "applied"` | after the first `dst.Logf` or `h.Logf` line that contains the text (`#2` after it: the second) |
| `mark "leader elected"` | after the first time the marker was reached (`#2`, and so on) |
| `watch total` | after the first change of the watch named `total` (`#2`, and so on) |
| `prev G`, `next G` | before the step before (or after) the current one that goroutine G took |
| `waker` | before the step that woke the goroutine that runs here |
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
dst explain: moment "zzz": unknown moment; the kinds are fail, a step number, t=DURATION, fault N, log "TEXT", mark "NAME", watch "NAME", prev G, next G, waker, and +N or -N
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
      last woken from its wait on dst.Cond#2 by a callback of network (a timer or a device's delivery or completion) after step 18185
      ch6.ServeReplica (kv.go:260)
      ch6_test.TestPlanted.setup.func1.3 (kv_test.go:51)

test:
  test/inject/ioloss#1290 runs this step
      last woken by its own Sleep timer, armed at step 18212, after step 18214
  test/workload1#4, workload3#6 [waiting] read from kv:7000
      workload1#4 (waits on dst.Cond#2470): last woken from its wait on dst.Cond#2468 by a callback of network (…) after step 18205
      workload3#6 (waits on dst.Cond#2456): last woken from its wait on dst.Cond#2454 by a callback of network (…) after step 18091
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
  channel, a lock, a timer, a callback of a device's delivery). A device's
  wake-up names only the machine, not the goroutine behind it
  ([limits](/limits#time-travel-debugging)).
- **Components** print their `Describe()`. **Watches** print their values.

`-json` gives the same as one object, for an agent or a script.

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
| `DST_DLV` | the `dlv` to use |
| `-dst.at=N`, `-dst.athash` | the test flags `dst explain` uses (internal) |
| `-dst.breakat=M`, `-dst.momentsfrom=DIR`, `-dst.from=STEP` | the test flags `dst debug` uses |

The [flags](/reference/flags) have the rest.

<!-- Why did it fail? `dst why` (M3, M4): the step where the failure became likely, and what changed it. -->

Next: [Finding rare bugs](/guides/guided-exploration).
