---
name: triage-seed
description: Decide whether a failing go-dst-kit simulation seed is a bug in the system or in the test, with evidence either way; fix it, keep it fixed with a regression test, and validate the fix wide - without ever weakening the test.
---

# Triage a failing seed

**Never make a failure go away by weakening the test.** Don't loosen a
check, drop or skip an assertion, narrow the faults, lower the seed
count, shorten the phases, or pin a passing seed to get a green run. A
check changes only when it promised more than the system documents
(step 3), and then the change cites the guarantee. If you're unsure,
stop and report the failure as it is.

Pages named below are under `$KIT/site/`, where
`KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.

1. **Know what happened.** Skill `debug-failure` takes you from the
   report to the first event after which the state was wrong. That event
   matters, not the check that noticed.

2. **Is it the harness talking?** These are not bugs in the system:
   - a `dsttest.EscapeError`, or a "blocked outside the World" warning:
     code ran outside the simulation (site page `guides/escapes`);
   - a seed that runs differently twice: something outside the World
     decided behaviour (skill `debug-failure`, step 6);
   - a misuse: a goroutine the World didn't start used it, or a dead
     process's file or socket was used after a restart.

3. **Is the test wrong?** Rule it out by showing it, never by making it
   quieter. Three ways, and the evidence for each:
   - **A check stronger than the guarantee.** Find the system's
     documented promise (its docs, the protocol's paper). If the check
     asks for more, narrow the check to the promise and cite it in the
     commit.
   - **A client doing what the real one never does** (gives up, changes a
     retried request, ignores a flag the real client acts on). Compare
     with the real client's code.
   - **A fake answering what the real service never would.** Compare with
     the service's documented errors.
   - **A fault outside the contract.** Every injected fault is modelled
     on real behaviour (site page `reference/fault-spec`); but silent disk
     corruption is fair only to a system that checksums its data, and
     `disk.data-writeback` only to one meant to run on such a file
     system. A kill runs no defers, as SIGKILL doesn't: a cleanup that
     relies on a defer is a real bug.
   Also check what the simulation doesn't model (site page `limits`): a
   behaviour that needs it can't be a finding.

4. **Fix it, and keep it fixed.**
   - If the fix isn't obvious, try it behind `dstbugs.Fix` first, so the
     sweep runs with and without it (skill `write-plant`).
   - A seed is entropy: after the fix, the same seed explores a
     different run, so a passing seed proves nothing about the bug. Write
     a small ordinary test of the exact scenario the trace showed; it
     must fail with the fix reverted.
   - Rerun the sweep that found it with `-dst.save`: its failing paths go
     to `testdata/dst/` and replay before every sweep. That is a head
     start, not a regression test.
   - If the bug was in a check's subject, keep a plant for it (skill
     `write-plant`) so the check is proved to catch it.

5. **Validate wide.** Rerun the sweep on the fixed code with
   `-dst.seeds=1000 -dst.keepgoing` (more for a bug that took thousands of
   seeds), and a control without the fix to know the bug's rate. A fix
   that lowers the rate without ending it is not a fix.

6. **A known bug you can't fix yet** (it's upstream, reported, open):
   the kit has no "known failing" state for `dsttest.Run`, so the sweep
   stays red, and that is the honest state. What it offers today: put
   the proposed fix behind `dstbugs.Fix(name)` and run the sweep in a
   `-tags dstbugs` job with `DSTFIX=name`, so CI keeps exploring
   everything else on the fixed code, while the plain job stays red with
   a link to the report. Don't `t.Skip` the sweep, pin a passing seed,
   or turn the fault off.

7. **Record it.** The bug, the guarantee it broke, the faults that
   triggered it, how many seeds it took, the fix, and the regression
   test. For a bug in someone else's project, skill `report-bug`.

## Read when

- Is it the system or the test: `$KIT/site/guides/debugging.md` (/guides/debugging#_5-is-it-the-system-or-the-test)
- Promising only what the system promises: `$KIT/site/guides/checks.md` (/guides/checks#promise-only-what-the-system-promises)
- Why each fault is real: `$KIT/site/reference/fault-spec.md` (/reference/fault-spec)
- What the simulation doesn't model: `$KIT/site/limits.md` (/limits)
- Hunting wide, controls: `$KIT/site/guides/proving-checks.md` (/guides/proving-checks#validating-a-fix-hunt-wide)
- The corpus and drift: `$KIT/site/guides/ci.md` (/guides/ci#keeping-what-failed-the-corpus)
