# Time-travel debugging

A failing seed tells you that something went wrong, and at which step. It
doesn't tell you what the cluster looked like a second earlier, or which
write left a replica behind. You want to stop in the middle of the run,
look around, and go back.

**Time-travel debugging** lets you do that. A run is deterministic, so to
be at any moment of it, `dst` runs the seed again and stops there. You
record nothing during the sweep and change nothing in your program.

| You want to | You run |
|---|---|
| [see the cluster at a moment](#see-the-cluster-at-a-moment) | `dst explain DIR MOMENT` |
| [step through your code](#step-through-your-code) | `dst debug DIR MOMENT` |
| [move through the run in a browser](#move-through-the-run-in-a-browser) | `dst timeline DIR -serve` |
| [know why it failed](/guides/why) | `dst why DIR` |

`DIR` is the bundle, the directory a failing seed writes; the report prints
its path. The examples here are from
[chapter 6](/tutorial/6-a-failing-seed) of the tutorial: a key-value store
whose clients wait on it with no deadline.

This is experimental. It works wherever
[Delve](https://github.com/go-delve/delve) runs.

## See the cluster at a moment

The clients in chapter 6 got stuck. The test counts how many requests have
waited for more than a second, so ask what the cluster looked like when
that count last went up:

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

Read it from the top:

- **The failure is still ahead.** This is step 18215, and the run fails at
  step 23122.
- **One fault is active.** `kv` lost power inside a disk call.
- **Each goroutine shows where it waits, and what woke it last.** Two
  workloads wait to read from `kv`, which is down. Goroutines waiting at the
  same place are listed together.
- **Watches show their values.** Three requests are stuck.

So the clients were waiting on a host that had just lost power. Without a
moment, `dst explain DIR` shows the failure itself and where to look first.

`-json` prints the same as one object, for a script or an agent.

## Name a moment

You rarely know a step number. You know what happened, so say that:

| Moment | Where it stops |
|---|---|
| `fail` | the failing step |
| `t=12.4ms` | 12.4 ms into the simulated run |
| `'fault 4'`, `'fault c4'` | just after a fault struck. The log numbers them: `fault event 4`, `call fault 4` |
| `'log "applied"'` | just after a line with that text was logged |
| `'mark "leader elected"'` | just after a marker was reached |
| `'watch total'` | just after a [watched value](#follow-a-value) changed |
| `waker` | just before whatever woke the goroutine that is about to run |
| `4812`, `-1`, `+3` | a step, or steps back and forward from the current one |

Add `#2` for the second match, and an offset to move from there:
`'fault 4 +1'`. A moment that matches nothing is an error that lists what
was close. [All the moments](/reference/time-travel#moments)

## Step through your code

Install Delve 1.27.2 or newer, then start a session. It stops at the
failure unless you name another moment:

```sh
go install github.com/go-delve/delve/cmd/dlv@latest
dst debug DIR
```

You land in your own code, on the line where the goroutine goes on, so
`next`, `step` and `print` work at once. Delve's commands are all there,
and the kit adds three:

- **`goto MOMENT`** goes to another moment, earlier or later.
- **`where`** says which step this is, who runs it, and what woke it.
- **`watches`** lists each watched value and how it changed so far.

Here we go back to the moment the requests got stuck:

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

Going back is a replay from the start, so it takes as long as the run does:
under a second for chapter 6. Your breakpoints stay. They are off during
the replay and on again when it arrives, so `continue` runs on from there to
the next one.

**In VS Code,** `dst debug DIR MOMENT -vscode` prints a configuration for
`.vscode/launch.json`. It stops at the moment, and breakpoints you set in
the editor work. To go to another moment, change it in the configuration and
restart. **In other IDEs,** `-print` gives the `dlv` command, whose arguments
you can copy. [More on sessions and IDEs](/reference/time-travel#debug-sessions)

## Move through the run in a browser

```text
$ KV_PLANT=NoWriteDeadline dst timeline DIR -serve
http://127.0.0.1:52341/
```

The page shows the hosts, the network and the faults over time. Move the
slider, or click an event or a fault, and the panel beside it shows the
cluster at that step, as `dst explain` prints it, with the lines of your
code each goroutine is at.

The arrow keys go one step, `[` and `]` go to the previous and next fault,
and `f` goes to the failure. **debug here** copies the command that opens
the same moment in Delve. The page's address carries the moment too.

Without `-serve` you get the page as a file, with the timeline but not the
panel.

## List the events around a moment

`dst trace` prints the log. `-at` picks a moment, and `-around` how many
events to show on each side:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/6 -at 'fault c4' -around 2
   18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: call fault 4 at 5.922345696s: disk.power-loss-in-io on kv/root
   18211   5.922345696s  kv         ch6.Serve.func1      disk   power loss at disk kv/root inside an I/O call
   18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: kv lost power inside an I/O call; restart in 1.166026866s
   ...
```

`-host`, `-goroutine` and `-kind` narrow it down, and `-from` and `-to` take
moments too. [All its flags](/reference/tools#dst)

## Follow a value

A **watch** logs a value each time it changes. Give it a name and a function
that returns the value now:

<<< @/../examples/tutorial/ch6/kv_test.go#watch

Then `dst trace DIR -kind watch` lists every change, and `'watch NAME'` is a
moment you can go to.

The function runs after every step, so keep it cheap. It may read your
system's state, but it can't use the World, and it must return the same
value when it is called twice. Watches cost a sweep nothing: they run only
when a failing seed is replayed. The quantities you give to
[`h.Progress` and `h.State`](/guides/guided-exploration) are watched
already.

## Find who woke a goroutine

A goroutine that waits on the network is woken by something on another
host. `dst explain` finds it. Here `workload3` is about to run, and the line
under it names the write whose answer it got:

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

To go there, `goto waker` stops the session just before that write, on
`kv`. It works for data, connections, closes, resets, datagrams and disk
calls. When `dst` can't be sure it says "probably" or "unknown", and why.
[What each line means](/reference/time-travel#waker-lines)

## When it refuses

These commands stop rather than show you a different run:

- **A variable is missing.** The test read an environment variable that isn't
  set now. The bundle keeps names, never values, as those can be secrets.
  The message shows the command to use: `KV_PLANT="${KV_PLANT?}" dst explain ...`.
- **The code changed.** You edited the program, or use another Go version,
  and the seed no longer plays the same run. The message names the first
  step that differs. Undo the edit, or run the seed again for a new bundle.
- **You are in another module.** Run `dst` in the module that has the test,
  or pass `-dir`.

[The checks in detail](/reference/time-travel#when-a-command-refuses)

## What it can't do

- It needs a failing seed's bundle, and the code that wrote it.
- Going back takes a replay, so it is slow in a very long run.
- The debug build has no optimisations. The run takes the same steps, but a
  data race that depends on the optimised code can behave differently.

[Limits](/limits#time-travel-debugging) has the full list, with what to do
about each.

Next: [Why did it fail?](/guides/why).
