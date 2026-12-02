---
name: triage-seed
description: Decide whether a failing go-dst-kit simulation seed is a bug in the system or in the test, fix it, and keep it fixed - without ever weakening the test.
---

# Triage a failing seed

**Never make a failure go away by weakening the test.** Don't loosen a
check, drop or skip an assertion, narrow the faults, lower the seed count,
shorten the phases, or pin a passing seed to get a green run. A check may
change only when it promised more than the system documents (step 2).
Then the change says so and cites the guarantee. If you're unsure, stop
and report the failure as it is.

1. **Know what happened.** Skill `debug-failure` takes you from the report
   to the first event after which the state is wrong. That event matters,
   not the check that noticed.
2. **Bug or test?** Before calling it a bug, rule out the test, and only by
   showing it's wrong, never by making it quieter. Three ways it can be
   wrong: a client that does what the real one never does; a fake that
   answers what the real service never would; a check stronger than the
   real guarantee. A `dsttest.EscapeError` or a stall warning means code
   ran outside the World (site page `guides/escapes`). That's the harness
   talking, not a bug in your system.
3. **Fix it, and keep it fixed.** A seed is entropy: after the fix, the
   same seed explores a different run. So write a small ordinary test of
   the exact scenario the log showed. It must fail with the fix reverted.
   Keep the sweep. Before the fix, rerun the sweep that found it with
   `-dst.save` added: that saves its failing paths to the corpus
   (`testdata/dst/`), as a head start, not a regression test. If the fix
   isn't obvious, try it behind `dstbugs.Fix` first (skill `write-plant`).
4. **Validate wide.** One seed passing proves little. Rerun the sweep with
   `-dst.seeds=1000 -dst.keepgoing` on the fixed code; site page
   `guides/proving-checks` ("Validating a fix: hunt wide") says how wide
   is enough.
5. **Record it.** Write down the bug, the check, the faults that triggered
   it, how many seeds it took, and the fix.

A seed that fails differently on a second run is a determinism bug, not a
flaky test: site page `guides/debugging`, "A seed that runs differently
twice".
