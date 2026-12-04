# When a seed fails

A failing seed fails the same way every time you rerun it
([when that holds across machines](/reference/compatibility#determinism-and-replay)).
Read the report, ask `dst explain`, then replay with the event log
([chapter 6](/tutorial/6-a-failing-seed) does this on one failure).

## 1. Read the report

```text
seed 2 failed: final check "every write applied once" failed: 975 writes acknowledged, the store applied 979
    faults: link.cut (every ~1.36s, for ~1.1s, a split of the hosts); link.reset (rate 0.0921%)
    settings: sched uniform, start 2030-05-17T13:54:42.396160576Z, GOMAXPROCS 8, NumCPU 8, net latency 50µs+1.905ms, disk{ordered false, fsync 566µs}
    devices: network: window 2460KiB
    trace: 9d13de7c48480b83
    replay: go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch2 -dst.seed=2 -dst.v
    bundle: /var/folders/…/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch2/TestPlanted/2 (dst explain …)
```

Only cuts and resets here, so the bug is in handling a lost reply, not
crash recovery. A check that powers a host off to read its disk crashes
it as a fault would, so the line says so even with no fault on: `faults:
none; the test itself powered off db (its disk kept only what was
durable)`. `trace:` is the run's fingerprint.

`-dst.keepgoing` lists every failing seed, not just three. Group them by
failed check and direction (more applied than acknowledged, or fewer);
each group is likely one bug.

Without it, a sweep stops starting seeds at its first failure, so its
`N seeds from F` line counts the seeds already started, and which later
failures it lists depends on the worker count (`-dst.parallel`, default
GOMAXPROCS) and timing: a CI runner and a laptop print different ones.
The first failing seed, and its replay, are the same everywhere.

## 2. Ask the bundle

A **bundle** holds the seed's events, goroutine stacks at the failure,
and fault timeline. `dst` reads it
(`go install github.com/prince776/go-dst-kit/cmd/dst@latest`):

| Command | What it does |
|---|---|
| `dst explain DIR` (`-json` for an agent) | the failed check, the faults around it, the goroutines involved (stuck ones first) with their last events, and where in your code to look first |
| `dst trace DIR -host kv -kind fault,net -around 50` | the events, filtered by host, goroutine, kind or time |
| `dst diff A B` | how two bundles' runs differ (fix vs. no fix, two seeds of a bug), and the first diverging event |
| `dst replay DIR` | reruns it with `go test` and checks the fingerprint matches |
| `dst debug DIR -at STEP` | the `dlv` command that stops at that step (`-dst.breakat`) |
| `dst timeline DIR` | writes the bundle's timeline page (it opens from disk) and prints its URL |

The bundle format and `dst` output are experimental in v1.

## 3. Replay with the event log

The replay line logs every scheduling decision, crash, partition,
restart and lost write in simulated time. `dst.Logf` adds your own
state; it prints only in a verbose replay. Logging and a debugger don't
make the bug go away ([an
example](/tutorial/5-faking-a-service#breaking-it)).

Guided exploration finds a **path**: `9014/@3783:6272193282253205629!`
is seed 9014 forked at step 3783 with a new seed, `!` marking an
injected fault. Replay it with `-dst.path='...'`.

## 4. If it's stuck, ask what it's waiting for

For a liveness failure (a workload that never finished, no leader after
the faults), the report and `dst explain` name what each stuck goroutine
waits on. For the rest, ask each host:

<<< @/snippets/reference/reference_test.go#waiting

A goroutine waiting on the same thing in every sample (a dial, a lock,
a reply) is where the liveness bug is.

## 5. Is it the system or the test?

A failure is a bug in the system under test or in the test. Before
fixing the system, check the test:

- **Does the check promise more than the system?** ([Promise only what
  the system promises](/guides/checks#promise-only-what-the-system-promises).)
- **Does the workload do what no real client would?**
- **Is the fault outside the system's contract?** Silent disk corruption
  is fair only to a system that checksums its data.

Then shrink it: `dsttest/shrink` drops fault classes and events
while the run still fails the same way.

## 6. A seed that runs differently twice

The runner reruns the first seeds (`DeterminismChecks`, default 5) and
every failing seed in another process. A difference means something
outside the World decided behaviour, here map iteration order:

<<< @/snippets/debugging/nondet_test.go#nondet

```text
seed 5 is nondeterministic: runs diverged by step ~0 (pass vs pass). Something outside the World decides behaviour: a raw goroutine, time.Now, math/rand, map iteration order, a pointer used as a key, or something made per process (the rerun runs in another process: the environment, files, keys or maps made at init).
      first difference at step 3, in the code that ran (the code just before it decided something the seed didn't):
        run A at 0s: ran app/sync a#2 (resuming at go sync a); before it: app/app.main#1, from go app.main to github.com/prince776/go-dst-kit/site/snippets/debugging.TestNondeterministic.func1.1:24
        run B at 0s: ran app/sync b#2 (resuming at go sync b); before it: app/app.main#1, from go app.main to github.com/prince776/go-dst-kit/site/snippets/debugging.TestNondeterministic.func1.1:24
```

Line 24 is the `w.GoNamed` in the map loop. Causes, most common first:

1. **Map iteration order.** Sort the keys.
2. **A real clock or randomness**: a missed `time.Now` or `math/rand`,
   often passed as a function value.
3. **A goroutine the World didn't start**, where `dst.Current()` is the
   real World.
4. **State shared between seeds**, such as a `sync.Pool`.
5. **Memory reuse**: reading a released buffer, whose contents depend
   on what the process did before, not on the seed.
6. **Something made per process**: keys generated at init, or crypto
   drawing a key-dependent number of random bytes.

## 7. Keep it fixed

A seed reproduces its bug only until the code changes, fix included. So
write a small, ordinary test of the scenario, failing with the fix
reverted. Keep the sweep, `-dst.save` the path to the
[corpus](/guides/ci), and [hunt
wide](/guides/proving-checks#validating-a-fix-hunt-wide) before trusting
the fix.

Next: [Finding rare bugs](/guides/guided-exploration).
