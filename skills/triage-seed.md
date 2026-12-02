---
name: triage-seed
description: Triage a failing go-dst-kit simulation seed - replay it, read its event log, decide bug vs test artifact, and keep the fix fixed.
---

# Triage a failing seed

**Never make a failure go away by weakening the test.** Don't loosen an
invariant, drop or skip an assertion, narrow the faults, lower the seed
count, shorten the phases, or pin a passing seed to get a green run. A
check may change only when it promised more than the system documents
(step 3), and then the change says so and cites the guarantee. If
you're unsure, stop and report the failure as it is.

The report names the failed check, the seed (or path) and its fault mix,
and prints a replay command. `docs/writing-a-test.md`, "When a seed
fails" and "Paths and the corpus", is the reference.

1. **Replay it.** Run the printed command, or
   `go test -run TestX -dst.seed=N -dst.v` (`-dst.path='...'` for a path
   with forks; add `-tags dstbugs` if the sweep had it). It fails the
   same way every time on the same code, kit version and Go release
   (`docs/compatibility.md`); if it doesn't, that is a determinism bug:
   the determinism check's report says where the runs differed.
2. **Read the log.** `-dst.v` prints every scheduling decision, message,
   crash and partition with simulated timestamps. Add `dst.Logf` calls to
   see your own state in the same log. Find the first event after which
   the state is wrong, not the check that noticed.
3. **Bug or test?** Before calling it a bug, rule out the test (and
   only this way: by showing the check is wrong, never by making it
   quieter): a client
   that doesn't do what the real one does, a fake that answers what the
   real service never would, a check stronger than the real guarantee.
   See "Sweeps that pass for the wrong reason" for the opposite mistakes.
   An `EscapeError` or a stall warning is the harness telling you code
   ran outside the World (`docs/escapes.md`), not a bug in your system.
4. **Fix it, and keep it fixed.** A seed is entropy: after the fix it
   explores a different run. Write a small ordinary test of the exact
   scenario the log showed (it must fail with the fix reverted), keep the
   sweep, and `-dst.save` the path into the corpus as a head start.
   Try the fix behind `dstbugs.Fix` first if it's not obvious (skill
   `write-plant`).
5. **Record it** with the bug, the invariant, the faults that triggered
   it, how many seeds it took, and the fix.
