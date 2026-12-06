---
name: review-sim-test
description: Review a go-dst-kit simulation test for whether its green run means anything - workload, checks, faults, plants, coverage, determinism, worker-process traps, seed budgets - and report findings with evidence, without editing the test to pass.
---

# Review a simulation test

A green sweep means something only if the workload reached the code
that matters, the checks would fail on the bugs they are for, and the
faults could land where bugs hide. Review against that, with evidence
from runs, not from reading alone. Pages named below are under
`$KIT/site/`, where `KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.

Report findings; don't rewrite the test to make it pass. A finding that
needs a judgement about the system's guarantee goes to the person with
the question, not with a guess.

## Gather evidence first

1. Run the sweep with records: `go test -run TestX -dst.json=FILE`.
   From the summary, note `"never_happened"` (behaviours `h.Sometimes`
   declared that no seed reached); from the seed records, `"coverage"`
   (marker counts per seed) and `"features"`.
2. Run the plants, if any: `go test -tags dstbugs -run TestPlantsName`.
   Note plants not reached, caught by the wrong check, or not caught.
3. Run `dstlint ./...` on the test's package and the system's. The
   `setup-state` and `run-order` rules are about the test's own shape.

## Check, in order

1. **Checks state guarantees.** Each `h.Always`/`h.Final` is named for a
   guarantee the system documents; none promises more (quote the doc).
   Liveness bounds allow for faults (`h.Quiet`, `h.Timeline`) in true
   time (`h.Now`). Timed-out writes are `Abandon`ed in a history, not
   `Fail`ed. Inline `h.Failf` checks that a plant should match are named
   checks instead.
2. **Every check is proved.** Each has a plant that fails it, and only
   it (skill `write-plant`). A check with no plant is a finding: it may
   never fail.
3. **The workload acts like real clients.** Retries reuse the request;
   every writer of each checked state is called; several clients per
   identity; every kind of answer; data from `w.Rand()`; requests carry
   deadlines; work continues through the fault phase.
4. **Faults reach the bugs.** `Options.Faults` isn't empty or narrowed
   without a stated reason; crashes come with latency (`points.latency`
   or slow points) so they land mid-request; fakes model the service's
   failure modes (skill `fake-service`); the faults the system can feel
   show non-zero `fault: NAME` markers.
5. **No vacuous pass.** Go through the table in
   [vacuous-passes.md](../write-sim-test/vacuous-passes.md): setup-written
   variables, runs chosen by map order, per-process inputs, pinned dates,
   coverage nobody checked.
6. **Worker processes.** Code before the `Run` call runs once per worker;
   expensive setup belongs in the setup function or behind a
   `sync.Once`. Nothing asserted after a sweep reads state the setup
   wrote (use `h.Note`). Runs are called in an order that doesn't change
   between processes. An error of the test's own crosses as text, so
   `errors.Is` against a sentinel on a `Result.Err` fails: compare
   `Result.Kind` or the message.
   - **Switches set with `os.Setenv`** (fix or bug switches, feature
     flags) leak. They stay set for every later test in the same
     `go test` run. A worker inherits the test process's environment
     when it starts, so the workers of later tests get them too. The
     symptom is order-dependent: a test passes alone and fails after
     another test that set a switch (or the reverse). Set them with
     `t.Setenv` in the test body before the sweep. It is undone when
     the test ends, and the sweep's own workers still see it, because
     they inherit it and rerun the body. A switch the system reads
     through `w.Getenv` belongs on the host instead:
     `dsttest.Env("K=v")`.
     A finding: any `os.Setenv` in a simulation test, or one in a setup
     function that some runs set and others don't (it lingers in that
     worker for its later seeds).
7. **Seeds and budgets.** `Options.Seeds` sized for every push; a
   nightly line with `-dst.first=random`; no pinned passing seed passed
   off as a test (`dsttest.RunSeed` replays only until the code changes).
   Fakes that hold much are emptied with `h.OnRelease`.
   A quick check (a small `-dst.seeds`) needs enough seeds for every
   behaviour `h.Sometimes` declared.
   - **Reach failure:** "no seed ever reached "X": the sweep never
     tested it", with no failing seed. Too few seeds were run; it isn't
     a bug.
   - **Real failure:** it names a seed and a check.
   - **Sizing:** from `-dst.json`'s per-seed `"coverage"`, take the
     fraction `p` of seeds that reach the rarest expected marker. About
     `3/p` seeds reach it at least once 95% of the time; fewer make the
     quick check flaky, not cheaper.
8. **Determinism.** `Options.DeterminismChecks` not turned off; fixed
   keys loaded from testdata, not generated at test start.

9. **Rare bugs.** A sweep alone leaves them unreached: is guided
   exploration run beside it, with features worth steering by (skill
   `explore-rare-bugs`)?

## Report

For each finding: what, where (file:line), the evidence (a count from
the records, a plant result, a dstlint line), why it lets a bug through,
and the smallest change that would close it. Order by how much each
weakens the sweep. Say also what is good: a reviewer that only lists
faults misleads about the test's overall worth.

## Read when

- Workload and the vacuous-pass list: `$KIT/site/guides/workload.md` (/guides/workload#sweeps-that-pass-for-the-wrong-reason)
- What a good check is: `$KIT/site/guides/checks.md` (/guides/checks)
- Proving checks: `$KIT/site/guides/proving-checks.md` (/guides/proving-checks)
- Worker processes, what a setup may depend on: `$KIT/site/internals/execution.md` (/internals/execution)
- CI budgets and things that make results misleading: `$KIT/site/guides/ci.md` (/guides/ci#things-that-make-results-misleading)
