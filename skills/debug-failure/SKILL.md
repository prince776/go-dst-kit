---
name: debug-failure
description: Find out what happened in a failing go-dst-kit simulation seed - read the JSON records, ask its bundle with dst explain and dst trace, replay it with the event log, tell a stuck run from a slow one and a nondeterministic seed from a flaky test.
---

# Debug a failing seed

Every failing seed leaves a report, a replay command and, for the first
failing seed, a bundle (a directory). The goal is the **first event
after which the state was wrong**: that is the bug, not the check that
noticed later. Pages named below are under `$KIT/site/`, where
`KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.

1. **Get the records.** Rerun the sweep with `-dst.json=-` (or
   `-dst.json=FILE`). Each JSON line `{"kind":"seed",...}` has
   `"outcome"`, `"failure"` (`"kind"`, `"check"`, `"message"`),
   `"replay"`, `"features"`, `"coverage"` and, for the first failing seed,
   `"bundle"`. The `{"kind":"summary",...}` line ends each `Run` call;
   its `"never_happened"` lists the behaviours `h.Sometimes`
   declared that no seed reached.
   Check `"schema"` is 2. Add `-dst.keepgoing` to get every failing seed,
   not just the first.

2. **Read the failure's kind** before anything else:
   - `always` / `final`: a named check failed; its name says the
     guarantee.
   - `stuck` / `unfinished`: a workload goroutine still ran at the end of
     the recovery phase, and the runner gave the fault-free system one
     more phase. `stuck`: some were still blocked then (a deadlock, a
     leak, lost liveness). `unfinished`: all finished, late (the phases
     are too short, or progress is too slow). The report says what each
     waits on, and how late. Step 4.
   - `deadlock`: every goroutine blocked, each with what it waits for.
   - `escape`: code ran outside the World. Not a bug in the system:
     site page `guides/escapes`.
   - `panic`: your stack. `misuse`: the World was used wrongly (a
     goroutine it didn't start, a dead process's file).
   - Nondeterminism ("seed N is nondeterministic"): step 6.

3. **Ask the bundle.** Install the CLI once
   (`go install github.com/prince776/go-dst-kit/cmd/dst@latest`; for a
   local checkout or a `replace`d kit, `(cd "$KIT" && go install ./cmd/dst)`
   instead, so the CLI reads the bundles that kit writes), then:
   - `dst explain -json BUNDLE`: `"kind"`, `"check"` and `"message"` say
     what failed; `"faults_active"` what was injected around it (each
     with `"what"`, `"target"`, `"from"`, `"to"`); `"goroutines"` who was
     involved and why, with `"recent"` events; `"look_first"` the places
     in your code to read first (`"at"`, `"func"`, `"why"`).
   - `dst trace -json BUNDLE` prints one event per line (`"step"`,
     `"sim_ns"`, `"host"`, `"goroutine"`, `"kind"`, `"msg"`). Filter with
     `-host H`, `-goroutine G`, `-kind K` (`sched`, `fault`, `disk`,
     `net`, `point`, `check`, `user`), `-from D` and `-to D`, or take
     `-around 50` events around the failure. Work backwards from the
     failure to the first wrong event.
   - `dst timeline BUNDLE` writes the fault timeline as a page.
   - `dst why -json BUNDLE` (with the replay's environment, e.g.
     `KV_PLANT=...`) forks the run to find when the failure became
     certain: `"curve"."verdict"`, `"curve"."window"` (`"from"`, `"to"`:
     the steps after `from` up to `to` decided it) with
     `"window_events"`, and `"needs"."needed"`, the numbered faults it
     needs (`"kind"` `event` or `call`, `"n"`: the moments `fault N`,
     `fault cN`). Then `dst explain -json BUNDLE STEP` at the window's
     end. "certain from the start" means no single moment decides it.
     `"changes"` is what single change avoids it: `"verdict"`
     (`avoids it`, `passes on this path only`, `needs more than one
     change`), and each change tried in `"changes"` (`"kind"` `swap` or
     `drop`, `"step"`, a swap's `"goroutine"` that ran instead of
     `"instead"` with each one's `"goroutine_at"`/`"instead_at"` site, a
     drop's `"fault"`, `"outcome"`, `"label"`, `"after"` and
     `"without"` of `"k"` futures, and `"path"`, which replays it with
     `-dst.path`). A change labelled `avoids it` names the cause; one
     `passes on this path only` may be luck.

4. **If it's stuck, ask what it's waiting for.** The report and
   `dst explain` name what each stuck goroutine waits on; a host's
   `m.Waiting()` lists its own. Before blaming the system, ask whether
   the test made the hang:
   - a client request with no deadline, waiting on a host that lost
     power: only TCP keep-alive (15 seconds) ends it, and not after a
     write the dead host never acknowledged; nor against a peer whose
     process stays paused, since its kernel answers every probe;
   - a workload loop with no end, which belongs on `h.World().Go`;
   - a fixed amount of work too large for the phases (slow, not stuck).
   A killed process runs no defers: a lock its deferred unlock would
   have released stays held, as in production.

5. **Replay it.** Run the record's `"replay"` command. It reruns the seed
   with `-dst.v`, printing every scheduling decision, message, crash and
   partition with simulated times. To see your own state in the same
   log, add `dst.Logf` calls where the code writes what the check reads.
   `dst replay BUNDLE` checks the rerun is the same run (the same
   fingerprint). `dst debug BUNDLE -at STEP` prints the `dlv` command
   that stops at a step. `dst diff A B` compares two bundles (a fix and
   no fix, two seeds of one bug) and shows the first event where they
   diverge.

6. **A seed that runs differently twice** is a determinism bug, not a
   flaky test. The runner reruns the first seeds and every failing seed
   in another process (`Options.DeterminismChecks`) and names the first
   differing step. Causes, most common first: map iteration order (sort
   the keys); a missed `time.Now` or `math/rand`; a goroutine the World
   didn't start; state shared between seeds; reading a released buffer;
   something made per process (keys generated at init).

7. **Many failures.** With `-dst.keepgoing`, group the failing seeds by
   which guarantee failed, and by direction where there is one (paid
   more or less than charged): each group is usually one bug, and its
   first seed is the one to trace.

8. **Saved paths drift.** A path saved with `-dst.save` replays exactly
   only on the code that saved it. After a change it is *drifted*: a
   drifted failure is still real, a drifted pass proves nothing.

Then decide what it is: skill `triage-seed`. Don't change a check to
make the failure go away.

## Read when

- The whole procedure with real output: `$KIT/site/guides/debugging.md` (/guides/debugging)
- A worked failing seed, keep-alive and deadlines: `$KIT/site/tutorial/6-a-failing-seed.md` (/tutorial/6-a-failing-seed)
- Every `dst` command and flag: `$KIT/site/reference/tools.md` (/reference/tools#dst)
- The JSON records' fields: `$KIT/site/reference/flags.md` (/reference/flags)
- Escapes, warnings, the watchdog: `$KIT/site/guides/escapes.md` (/guides/escapes)
- Bundles, the corpus, drift: `$KIT/site/internals/determinism.md` (/internals/determinism)
