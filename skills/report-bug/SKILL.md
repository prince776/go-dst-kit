---
name: report-bug
description: Turn a bug a go-dst-kit simulation found into something that outlives the seed - a minimal regression test that fails without the fix, and a draft upstream report that a maintainer who has never heard of simulation testing can reproduce. Never posts anything.
---

# From a found bug to a regression test and a report

A failing seed is evidence, not a reproduction: it replays only on the
same code, kit and Go release. To keep the bug fixed and to convince
someone else, turn it into a scenario anyone can run. Pages named below
are under `$KIT/site/`, where
`KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.

**Draft, never post.** Write the report to a file and hand it to the
person you work for. Don't open an issue, comment or pull request on
anyone's project unless they ask you to, in so many words.

1. **Be sure it's the system's bug.** Skill `triage-seed` first: a check
   stronger than the documented guarantee, a client unlike the real one,
   or a fault outside the contract are not upstream bugs. Find the exact
   guarantee the bug breaks, quoted from the project's docs or the
   protocol's paper.

2. **Extract the scenario from the trace.** From `dst trace -json`
   around the first wrong event (skill `debug-failure`), write down the
   minimal sequence: which operations, on which nodes, which fault where
   (a crash after the append and before the fsync; a partition during
   the second phase), and what each side observed. Drop every event the
   bug doesn't need. `dsttest/shrink` (experimental) can drop fault
   classes and events while the run still fails the same way.

3. **Write the regression test as an ordinary test.** It drives the
   scenario directly, with no seed: the operations in order, the fault
   applied by hand at the point the trace showed (close a connection,
   reopen the store from what was synced, call the handler twice). Prefer
   the project's own test style and helpers. Check it:
   - it **fails** on the code with the bug (revert the fix, or switch the
     plant on with `dstbugs.Bug`);
   - it **passes** with the fix;
   - it is deterministic: run it 100 times (`go test -count=100`).

   If the scenario needs the simulation (a precise interleaving), pin it
   with a small simulation test and say in a comment that the seed is a
   head start: `dsttest.RunSeed` replays one seed in this process, but
   only until the code changes.

4. **Draft the report** in a file, for a maintainer who knows their
   system and nothing of this kit:
   - **Title:** the broken guarantee, in their words ("acknowledged write
     lost after power failure between append and fsync").
   - **Guarantee:** the quoted doc or paper sentence it breaks.
   - **Scenario:** the minimal sequence from step 2, as numbered steps.
   - **Reproduction:** the ordinary test from step 3, self-contained,
     against their current release; the command to run it.
   - **Impact:** what a user sees (data lost, double charge, stall), and
     how likely: the seeds it took, the faults involved.
   - **Root cause** if known, pointing at the lines; **a proposed fix**,
     marked as a suggestion, with the test passing on it.
   - **How it was found**, one sentence at the end: a deterministic
     simulation test. Not a sales pitch.

5. **Check the draft against their tracker.** Search their open and
   closed issues for the same symptom; if one exists, the draft becomes a
   comment adding the reproduction. Note that in the hand-off.

6. **Hand off.** Give the person the regression test, the draft, the
   search result, and the fix if any. Wait for them to decide.

## Read when

- Keeping a fix fixed, seeds as entropy: `$KIT/site/guides/debugging.md` (/guides/debugging#_7-keep-it-fixed)
- Shrinking a failing run: `$KIT/site/internals/shrinking.md` (/internals/shrinking)
- How earlier finds were written up: `$KIT/site/case-studies/index.md` (/case-studies/index)
- Validating the fix wide: `$KIT/site/guides/proving-checks.md` (/guides/proving-checks#validating-a-fix-hunt-wide)
