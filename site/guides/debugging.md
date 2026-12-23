# When a seed fails

A failing seed fails the same way every time you rerun it
([when that holds across machines](/reference/compatibility#determinism-and-replay)).
To debug it, read the report, ask `dst explain`, look at the run's
moments, and then replay the seed with the event log or in a debugger. [Chapter 6](/tutorial/6-a-failing-seed) walks
through this on one failure.

## 1. Read the report

This is a failing seed's report from the tutorial's chapter 2:

```text
seed 2 failed: final check "every write applied once" failed: 599 writes acknowledged, the store applied 601
    faults: link.cut (every ~1.36s, for ~1.1s, a split of the hosts); link.reset (rate 0.0921%)
    settings: sched uniform, start 2030-05-17T13:54:42.396160576Z, GOMAXPROCS 8, NumCPU 8, net latency 50µs+1.905ms, disk{ordered false, fsync 566µs}
    devices: network: window 2460KiB
    trace: 6f8f21f814d3dcee
    replay: KV_PLANT="${KV_PLANT?}" go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch2 -dst.seed=2 -dst.v
    bundle: /var/folders/…/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch2/TestPlanted/2 (dst explain …)
```

The `faults:` line shows only cuts and resets, so the bug is in how the
system handles a lost reply, not in crash recovery. If a check powers a
host off to read its disk, that crashes the host just as a fault would,
so the line says so even when no fault is on: `faults: none; the test
itself powered off db (its disk kept only what was durable)`. `trace:`
is the run's fingerprint.

With `-dst.keepgoing`, the sweep lists every failing seed, not just the
first three. Group the failures by the check that failed and by the
direction of the error (more writes applied than acknowledged, or
fewer). Each group is likely to be one bug.

Without `-dst.keepgoing`, a sweep stops starting new seeds at its first
failure. Its `N seeds from F` line then counts only the seeds already
started, and the later failures it lists depend on the number of
workers (`-dst.parallel`; the default is GOMAXPROCS, fewer where memory is short) and on timing,
so two machines can list different ones. The first failing seed, and
its replay, are the same everywhere.

## 2. Ask the bundle

A failing seed writes a **bundle** (a sweep's first failing seed, and
any failing replay), a directory that holds the seed's
events, the goroutine stacks at the failure, and the fault timeline. It
records environment variables, your test's own flags and `-ldflags` by
name only, since their values can be secrets ([what a bundle
holds](/internals/determinism#bundles)).
The `dst` command reads it. Install it with
`go install github.com/prince776/go-dst-kit/cmd/dst@latest`.

| Command | What it does |
|---|---|
| `dst explain DIR` (`-json` for an agent) | the failed check, the faults around it, the goroutines involved (stuck ones first) with their last events and wakers, and where in your code to look first |
| `dst explain DIR MOMENT` | the same cluster at a [moment](/guides/time-travel#moments) of the run: `fault 4`, `t=12ms`, `log "applied"`, `watch total`, `prev kv/main#2` |
| `dst trace DIR -host kv -kind fault,net -around 50` | the events, filtered by host, goroutine, kind or time (`-at MOMENT` for the events around a moment) |
| `dst diff A B` | how two bundles' runs differ (fix vs. no fix, two seeds of a bug, a nondeterministic seed's two runs): the first step they differ at, and the first diverging event |
| `dst replay DIR` | reruns it with `go test` and checks the fingerprint matches |
| `dst debug DIR [MOMENT]` | a Delve session that stops at the moment (the failure by default), in your code, with `where`, `goto MOMENT` and `watches` ([time-travel debugging](/guides/time-travel)). `-print` prints the `dlv test` command that stops there and starts nothing |
| `dst why DIR` | when the failure became certain (the run forked at steps, 16 futures each), the events in that window, the numbered faults it needs, and what single change (a swap of goroutines at a step, a fault left out) avoids it ([why did it fail?](/guides/time-travel#why-did-it-fail)) |
| `dst timeline DIR` | writes the bundle's timeline page (it opens from disk) and prints its URL. With `-serve` it serves the page on 127.0.0.1 with a step slider and `dst explain` at each step ([look around](/guides/time-travel#look-around)) |

The bundle format and the output of `dst` are experimental, and may
change in any release.

## 3. Look around, then replay

Start with the [time-travel tools](/guides/time-travel). The run is the
recording, so you can ask what the cluster looked like at any moment, and
stop a debugger there:

```sh
dst explain DIR 'fault 4'    # the cluster just after fault 4
dst debug DIR 'fault 4'      # a Delve session there; goto moves to another moment
dst timeline DIR -serve      # the timeline page with a step slider and explain at each step
```

The `replay:` line carries what decides the run: `-race`, build tags,
`-short`, the `-dst` flags such as `-dst.strict` and `-dst.lockdep`, and,
after `-args`, your test's own flags. It can't carry the values of the
environment variables the test read, which are never recorded:
`NAME="${NAME?}"` takes each from your shell, and fails where it isn't
set.

If you want every event instead, replay with the log. The replay command in the report logs every scheduling decision, crash,
partition, restart and lost write, in simulated time. To add your own
state to the log, call `dst.Logf` in your code. It prints only in a
verbose replay, and does nothing in production. Logging and a debugger
don't make the bug go away, because the run is deterministic ([an
example](/tutorial/5-faking-a-service#breaking-it)).

A failure found by guided exploration is named by a **path** rather
than a seed. For example, `9014/@3783:6272193282253205629!` means seed
9014, forked at step 3783 with a new seed, where `!` marks a fault
injected right after the fork. Replay it with `-dst.path='...'`.

## 4. If it's stuck, ask what it's waiting for

A liveness failure is one where the system stops making progress, for
example a workload that never finishes, or no leader after the faults
end. For these, the report and `dst explain` name what each stuck
goroutine waits on. In other cases, list what each host's
goroutines are waiting on with the host's `Waiting` method (here `m` is
a host):

<<< @/snippets/reference/reference_test.go#waiting

A goroutine that waits on the same thing in every sample, such as a
dial, a lock or a reply, is where the liveness bug is.

## 5. Is it the system or the test?

A failure is either a bug in the system under test or a bug in the
test. Before you fix the system, check the test:

- **Does the check promise more than the system?** ([Promise only what
  the system promises](/guides/checks#promise-only-what-the-system-promises).)
- **Does the workload do what no real client would?**
- **Is the fault outside the system's contract?** Silent disk corruption
  is fair only to a system that checksums its data.

Then shrink the failure: `dsttest/shrink` removes fault classes and
events for as long as the run still fails the same way.

## 6. A seed that runs differently twice

The runner reruns the first few seeds (`DeterminismChecks`, 5 by
default) and every failing seed in another process. If a rerun differs,
something outside the World decided the program's behaviour. In this
test, it is map iteration order:

<<< @/snippets/debugging/nondet_test.go#nondet

```text
seed 4 is nondeterministic: runs diverged by step ~0 (pass vs pass). Something outside the World decides behaviour: ...
      first difference at step 3, in the code that ran, the goroutines woken before it (or their order) (the code just before it decided something the seed didn't):
        run A at 0s: ran app/sync a#2 (resuming at go sync a); before it: app/app.main#1, from go app.main to github.com/prince776/go-dst-kit/site/snippets/debugging.TestNondeterministic.func1.1:24, waking +app/sync a#2
        run B at 0s: ran app/sync c#2 (resuming at go sync c); before it: app/app.main#1, from go app.main to github.com/prince776/go-dst-kit/site/snippets/debugging.TestNondeterministic.func1.1:24, waking +app/sync c#2
      bundles of two runs that played differently: dst diff /tmp/dst-bundles/.../4-nondeterministic/A /tmp/dst-bundles/.../4-nondeterministic/B
```

The runner reran the seed four times, recorded every step, and compared
the runs. The first difference is the step after the one that decided
differently. Each side shows what the goroutine before it did:

- where it resumed, and where it handed off control;
- the lock or channel it handed off at, such as `on dst.Mutex#3`
  (numbered in the order the run first used it);
- the goroutines it woke or started (`+` marks a started one).

Here, line 24 started `sync a` in one run and `sync c` in the other.

The same line locking a different object in each run is the sign of a
loop over a map. The two runs lock the same code's mutexes in a
different order, and the report names that line and both mutexes,
rather than a later line where a goroutine saw the result. For example,
a `Close` method that ranges over a map of connections and closes each
one shows up as `from Server.Close:120 to Conn.close:88 (on
dst.Mutex#17)` in one run and `#36` in the other.

`Run`, `Sweep` (in its log) and `Plants` all report this the same way.
The bundles of two runs that differ are kept next to the seed's bundle,
as `A` and `B`, so even a seed whose reruns only sometimes differ has a
pair to compare. `dst diff A B` prints the same first difference and the
steps before it.

Run `dstlint` on the code you simulate, including its dependencies. Its
`map-order` rule reports a loop over a map whose body reaches a World
operation, even through the package's own functions, so it would report
the `Close` loop above.

Causes, most common first:

1. **Map iteration order.** Sort the keys.
2. **A real clock or real randomness,** such as a `time.Now` or
   `math/rand` call that was missed, often because it was passed as a
   function value, or because a library you call makes it: a constructor
   that stamps its result with `time.Now()` differs only when the two runs
   fall in different seconds, so the seed fails now and then. Set the field
   from `w.Now()`.
3. **A goroutine the World didn't start.** In it, `dst.Current()`
   returns the real World.
4. **State shared between seeds,** such as a `sync.Pool`.
5. **Memory reuse,** such as reading a released buffer whose contents
   depend on what the process did before, not on the seed.
6. **Something made once per process,** such as keys generated at init,
   or crypto code that draws a key-dependent number of random bytes.

## 7. Keep it fixed

A seed reproduces its bug only until the code changes, and the fix is a
change too. So write a small, ordinary test of the scenario, and check
that it fails with the fix reverted. Also keep the sweep, save the
failing path to the [corpus](/guides/ci) with `-dst.save`, and [hunt
wide](/guides/proving-checks#validating-a-fix-hunt-wide) before you
trust the fix.

Next: [Finding rare bugs](/guides/guided-exploration).
