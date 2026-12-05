# Proving your checks work

A passing sweep can mean that the system is correct, or that the checks
can't see the bug. To tell which, plant a bug and watch a check catch
it.

## Planting a bug

A planted bug is a known mistake in your production code, behind a
switch that is off unless a test turns it on:

<<< @/snippets/proving/switches.go#plant

With the switch off, the code must be exactly the code as it is. Test
the switch first, and do everything the bug needs inside its branch.

Without the `dstbugs` build tag, `dstbugs.Bug` is the constant `false`
and is compiled away, so production has neither the bug nor any cost.
With the tag, a switch is on when the `$DSTBUG` environment variable
lists its name. The list is comma-separated and is read on each call, so
a test can set it with `t.Setenv`. `dstbugs.Hits(name)` says how often
code reached a switch in the process. A switch that the workload never
reaches can't tell you anything about the workload.

Plant the bug the way it would really happen. A stronger, more obvious
bug makes the sweep look better than it is.

## Showing each check catches its bug

`dsttest.Plants` lists each planted bug with the check that must catch
it. This test sits next to the system's other tests:

<<< @/snippets/proving/plants_test.go#plants

`go test -tags dstbugs` first sweeps once with no bug planted, and that
sweep must pass. It then sweeps once per planted bug, and each of those
sweeps must fail, with every failing seed failing on the named check.
It also reports:

- a bug caught by the **wrong** check, which means the right check is
  weaker than it looks;
- a bug the sweep **never reached**, which means the workload can't
  trigger it;
- a plant that names a check the test never registered.

For a bug that makes the system stall, name the check
`dsttest.WorkloadFinishes`.

Each of these sweeps runs the seeds that its options and `Plant.Seeds`
give, whatever `-dst.seeds` says. A planted bug must be caught, and more
seeds don't make that more certain. The command-line flags change only
sweeps started by `dsttest.Run`.

## Trying a fix before it replaces the code

The same kind of switch, inverted, holds a candidate fix. The
`$DSTFIX` environment variable turns it on:

<<< @/snippets/proving/switches.go#fix

::: danger Keep the off path the code exactly as it was
A lock, a channel operation or a clock read is a scheduling point.
Anything in the switch's *condition* runs even with the fix off, and
changes every run. The failing seed may then pass "without" the fix,
and the comparison tells you nothing. Test the switch first, and put
everything else in its branch:

<<< @/snippets/proving/switches.go#fix-first

A condition that reads state through a lock is the common way to get
this wrong.
:::

A test that shows the fix works sweeps without the fix, asserts that the
sweep failed, then sweeps with the fix and asserts that it passed:

1. `off := dsttest.Sweep(...)` with `$DSTFIX` unset.
2. `t.Fatal` if `off.OK()`.
3. `on := dsttest.Sweep(...)` with `$DSTFIX` set, and assert that it
   passed.

A sweep's worker processes run the test again, up to the sweep they
serve. There, the earlier sweep returns the same report it returned in
the test's own process, so the assertion between the two sweeps
holds.

## Validating a fix: hunt wide

A fix that makes its seed pass has fixed *that* history. Run a thousand
seeds or more, with every known fix on. A fix that is right for its bug
can break something else once in a thousand seeds, and a few hundred
seeds would miss that.

## Run a control

After any change to the test harness or to a library, sweep with every
known bug fixed or switched off. This control sweep should find nothing.
Before fixing anything it does find, decide which of these it is:

- a check that promises more than the system does;
- a situation set up by the test that can't happen in reality;
- a real bug that nobody had seen.

## Measuring the sweep itself: dstbench

List fixed bugs that can be switched back on in `dstbench.json`. Then
`go run github.com/prince776/go-dst-kit/cmd/dstbench` reports, for each
bug, the share of seeds that fail (with a 95% interval), the seeds and
CPU time until the first failure, and how often the bug's precondition
was reached.

Treat these numbers as a minimum to keep, not a target to tune for.
Keep a few bugs out of the benchmark until the end, because what matters
is finding new bugs.

Next: [When a seed fails](/guides/debugging).
