---
name: write-plant
description: Plant a known bug behind a dstbugs switch to prove a go-dst-kit simulation check catches it (and only it), try a candidate fix behind one, and validate a fix with a wide hunt.
---

# Plant a bug, prove a check

A check that never fails proves nothing. A plant re-inserts the bug a
check is for; the sweep must fail on it, through that check. Pages
named below are under `$KIT/site/`, where
`KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.
The contract is `go doc github.com/prince776/go-dst-kit/dst/dstbugs`.

1. **Pick the check and the bug.** Name the guarantee ("acknowledged
   writes survive") and the smallest code change that breaks it (ack
   before fsync). At least one plant per check. Plant the bug as it
   really happens, not a stronger version: an easier bug flatters the
   sweep. If it was a real bug once, re-insert it exactly; a good sign
   is that the sweep first fails at the seed that originally found it.

2. **Switch it in the code under test.**

   ```go
   if dstbugs.Bug("ack-before-fsync") {
   	ack() // the bug: acknowledged before it is durable
   }
   f.Sync()
   ```

   Keep the switched-off path exactly the code as it is: test the switch
   first, and do anything the bug needs only inside its branch. In a
   simulation a lock, a channel operation or a clock read is a
   scheduling point; one added outside the branch changes every run, so
   the "fixed" sweep is no longer the one you had. Without the `dstbugs`
   build tag, `dstbugs.Bug` is the constant false and compiles away:
   production pays nothing. A bug that needs two switches is
   `Bug: "a,b"`.

3. **List it** in a test behind the tag:

   ```go
   //go:build dstbugs

   func TestChecksCatchTheirBugs(t *testing.T) {
   	dsttest.Plants(t, opts, setup, []dsttest.Plant{
   		{Bug: "ack-before-fsync", Checks: []string{"acknowledged writes survive"}, Seeds: 300,
   			Why: "an ack before the fsync loses the write in a power loss"},
   	})
   }
   ```

   `Plants` sweeps once with no plant (it must pass), then once per plant
   with `$DSTBUG` set. `Seeds` replaces the options' count for that plant;
   `-dst.seeds` doesn't reach `Plants`.

4. **Run** `go test -tags dstbugs -run TestChecksCatchTheirBugs`, and
   read what it reports:
   - the plant must be **reached**: `dstbugs.Hits(name)` counts how often
     code reached the switch, and a plant the workload never reaches is
     reported. Fix the workload so it reaches that code.
   - the sweep must **fail**, and every failing seed must fail one of the
     plant's `Checks`. Caught by **another** check (or by
     `dsttest.WorkloadFinishes`, the liveness check, when you expected a
     data check) means the intended check is weaker than it looks: fix
     the check or the workload, not the plant list.
   - a stall bug is planted against `dsttest.WorkloadFinishes`.
   - a check named in `Checks` that the setup doesn't register is
     reported: names must match `h.Always`, `h.Final` or `h.FailCheck`
     exactly.

5. **When the base sweep is red on a real bug.** `Plants` first sweeps
   with no plant, which must pass. If the system has a real, unfixed bug
   (one you found and reported), that sweep fails and no plant is
   judged. Two ways through, both in `go doc
   github.com/prince776/go-dst-kit/dsttest Plants`:
   - put the fix (yours, or upstream's proposed one) behind
     `dstbugs.Fix(name)` and `t.Setenv("DSTFIX", name)` before calling
     `Plants`: every sweep then runs with the fix on;
   - or, for a few seeds where a plant's schedule happens to reach the
     real bug, list them in the plant's `KnownBase` with why: they are
     reported, not counted as the plant's catches, and flagged as stale
     once they stop failing that way.
   Don't drop the check or the faults to get the base sweep green.

6. **Run it in CI** as its own job, so a check that stops catching its
   bug fails the build:
   `go test -tags dstbugs -run TestChecksCatchTheirBugs ./...`.

## Trying a fix, and validating it

- A candidate fix goes behind `dstbugs.Fix(name)` the same way (on when
  `$DSTFIX` lists it), so the sweep that found the bug can run with and
  without it before it replaces the code. `$DSTBUG` and `$DSTFIX` are
  read on each call, so a test can `t.Setenv` them.
- One seed passing proves little: a seed is entropy, and after the fix
  it explores a different run. Validate wide: rerun the sweep with
  `-dst.seeds=1000 -dst.keepgoing` (or more for a rare bug) with the fix,
  and run a control without it to see the bug's rate.
- To measure whether a change to the workload or the library finds bugs
  more often, list the plants in `dstbench.json` and run
  `go run github.com/prince776/go-dst-kit/cmd/dstbench -seeds 300`. Keep a
  few `"held_out": true` and look at them only at the end.

## Read when

- Planting, Plants' report, fixes, hunting wide, dstbench: `$KIT/site/guides/proving-checks.md` (/guides/proving-checks)
- Plants in CI: `$KIT/site/guides/ci.md` (/guides/ci#proving-the-checks-in-ci)
- dstbench's flags and file format: `$KIT/site/reference/tools.md` (/reference/tools#dstbench)
