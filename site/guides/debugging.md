# When a seed fails

You need this when a seed fails, or runs differently twice.

A failing seed fails the same way every time you run it, on every
machine with the same CPU architecture. This page is the routine for
turning one into an understood bug: read the report, let `dst explain`
point at the code, replay with the event log, then rule out the harness.
[Chapter 6 of the tutorial](/tutorial/6-a-failing-seed) walks through
one failure with each tool.

## 1. Read the report

```text
seed 2 failed: final check "every write applied once" failed: 975 writes acknowledged, the store applied 979
    faults: link.cut (every ~1.36s, for ~1.1s, a split of the nodes); link.reset (rate 0.0921%)
    settings: sched uniform, start 2030-05-17T13:54:42.396160576Z, GOMAXPROCS 8, NumCPU 8, net latency 50µs+1.905ms, disk{ordered false, fsync 566µs}
    devices: network: window 2460KiB
    trace: 9d13de7c48480b83
    replay: go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch2 -dst.seed=2 -dst.v
    bundle: /var/folders/…/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch2/TestPlanted/2 (dst explain …)
```

It names the promise that broke and the seed's draw. The `faults:` line
is already a clue: this seed had only cuts and resets, so the bug is in
what a lost reply does, not in crash recovery. `settings:` are the
seed's other draws (the scheduler, the clocks' start, the network's
latency), and `trace:` is the run's fingerprint: the same seed on the
same code gives the same one.

With `-dst.keepgoing`, a sweep lists every failing seed instead of the
first three. Group them by the check that failed, and by direction where
there is one (applied more than acknowledged, or fewer). Each group is
usually one bug, and its first seed is the one to trace.

## 2. Ask the bundle

The failing seed's **bundle** holds its events, every goroutine's stack
at the failure, and its fault timeline. The `dst` command reads it
(`go install github.com/prince776/go-dst-kit/cmd/dst@latest`):

| Command | What it does |
|---|---|
| `dst explain DIR` (`-json` for an agent) | the check that failed, the faults active around it, the goroutines involved (stuck ones first) and their last events, and the places in your code to look first |
| `dst trace DIR -host kv -kind fault,net -around 50` | the events, filtered by host, goroutine, kind or time |
| `dst diff A B` | two bundles (a fix and no fix, two seeds of a bug): how their runs differ, and the first event where they diverge |
| `dst replay DIR` | reruns it with `go test` and checks it's the same run (the same fingerprint) |
| `dst debug DIR -at STEP` | the `dlv` command that stops at that step (`-dst.breakat`) |
| `dst open DIR` | the bundle's timeline as a page that opens from disk |

The bundle's format and the command's output are experimental in v1.

## 3. Replay with the event log

The replay line reruns the seed with every scheduling decision, crash,
partition, restart and lost write printed, with simulated timestamps.
Add `dst.Logf` calls to see your own state in the same log: they print
only in a verbose replay, and do nothing in production. Since the seed
decides everything, the extra logging and a debugger don't make the bug
go away. [Chapter 5](/tutorial/5-faking-a-service#breaking-it) shows a
failure explained by three lines of it.

A failure found by guided exploration is a **path**, not a seed:
`9014/@3783:6272193282253205629!` is seed 9014, forked at step 3783 with
a new seed, `!` marking that the fork injected a fault. Replay it with
`-dst.path='...'`.

## 4. If it's stuck, ask what it's waiting for

Liveness failures, such as a workload that never finished or no leader
after the faults ended, are about what *didn't* happen. A stuck run's
report and `dst explain` name what each stuck goroutine waits on. For
the rest of the system, ask each host:

<<< @/snippets/reference/reference_test.go#waiting

On raft, a follower that never caught up was explained by its leader's
goroutines: the replication goroutine kept re-dialing the follower,
27,593 times in one run, sending the same snapshot forever.

## 5. The system, or the harness?

Before calling it a bug, rule out the test:

- **Does the check promise more than the system does?** Read the
  documented guarantee ([Promise only what the system
  promises](/guides/checks#promise-only-what-the-system-promises)).
- **Did the harness create the situation?** A workload that does
  something no real client would, or an operator that races the fault
  injector.
- **Is the fault outside the system's contract?** Silent disk corruption
  is only fair to a system that checksums its data.

Then look for a smaller version of the failure. `experimental/shrink`
switches fault classes off and drops single fault events while the run
still fails the same way, which tells you which few faults it needs.

## 6. A seed that runs differently twice

The runner runs the first seeds (`DeterminismChecks`, default 5) and
every failing seed twice, the second time in another process, and
compares. When the runs differ, something outside the World decided behaviour. Here a map's
iteration order decides which goroutine starts first:

<<< @/snippets/debugging/nondet_test.go#nondet

```text
seed 5 is nondeterministic: runs diverged by step ~0 (pass vs pass). Something outside the World decides behaviour: a raw goroutine, time.Now, math/rand, map iteration order, a pointer used as a key, or something made per process (the rerun runs in another process: the environment, files, keys or maps made at init).
      first difference at step 3, in the code that ran (the code just before it decided something the seed didn't):
        run A at 0s: ran app/sync a#2 (resuming at go sync a); before it: app/app.main#1, from go app.main to github.com/prince776/go-dst-kit/site/snippets/debugging.TestNondeterministic.func1.1:24
        run B at 0s: ran app/sync b#2 (resuming at go sync b); before it: app/app.main#1, from go app.main to github.com/prince776/go-dst-kit/site/snippets/debugging.TestNondeterministic.func1.1:24
```

The report names the first step where the runs differ, what differed
(the scheduling decisions, the code that ran, the random draws or the
time), and the line that ran just before: line 24, the `w.GoNamed`
inside the map loop. The usual causes, roughly in order of frequency:

1. **Map iteration order** deciding what happens next. Sort the keys.
2. **A real clock or real randomness**: a `time.Now` or `math/rand` the
   migration missed, often passed as a function value.
3. **A goroutine the World didn't start**, so `dst.Current()` there is
   the real World.
4. **Shared state between seeds**: a `sync.Pool` or another
   package-level variable.
5. **Memory reuse**: code reading a buffer after releasing it. On pebble
   this showed as two runs with the same schedule and the same draws
   reading different data.
6. **Something made per process**: keys generated at init, or crypto
   that draws a key-dependent number of random bytes.

## 7. Keep it fixed

A seed reproduces its bug only until the code changes, the fix included:
a seed is entropy, not an input. So once you understand a failure, write
a small, ordinary test of the exact scenario the trace showed, which
fails with the fix reverted. Keep the sweep that found it too, and
`-dst.save` the failing path to the corpus ([Running in CI](/guides/ci)).
Before trusting the fix, [hunt
wide](/guides/proving-checks#validating-a-fix-hunt-wide).

Next: [Finding rare bugs](/guides/guided-exploration).
