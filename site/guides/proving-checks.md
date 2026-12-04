# Proving your checks work

A pass can mean a correct system or checks that can't see the bug. To
tell which, plant a bug and watch a check catch it.

## Planting a bug

A planted bug is a known mistake behind a switch:

<<< @/snippets/proving/switches.go#plant

Keep the off path the code as it is: test the switch first, and do
anything the bug needs inside its branch. Without the `dstbugs` build tag, `dstbugs.Bug` is the constant `false`
and inlines away: production has no bug and no cost. With it, a switch
is on when `$DSTBUG` lists its name (comma-separated, read on each
call, so a test can `t.Setenv` it). `dstbugs.Hits(name)` says how often
code reached a switch in the process: one the workload never reaches
can't matter to it.

Plant the bug as it really happens; a stronger one flatters the sweep.

## Showing each check catches its bug

<<< @/snippets/proving/plants_test.go#plants

`go test -tags dstbugs` sweeps once with no plant, which must pass, then
once per plant, which must fail, every failing seed on a named check. It
also flags:

- a plant caught by the **wrong** check: the right one is weaker than it
  looks;
- a plant the sweep **never reached**: the workload can't trigger it;
- a plant naming an unregistered check.

For a bug that stalls, name `dsttest.WorkloadFinishes`.

Each sweep runs the seeds its options and `Plant.Seeds` give, whatever
`-dst.seeds` says: a plant must fail, so more seeds prove nothing more.
The flags shape `dsttest.Run`, the test's sweep.

## Trying a fix before it replaces the code

The same switch, inverted, is a candidate fix, turned on by `$DSTFIX`:

<<< @/snippets/proving/switches.go#fix

::: danger Keep the off path the code exactly as it was
A lock, a channel operation or a clock read is a scheduling point.
Anything in the switch's *condition* runs with the fix off too and
changes every run, so the failing seed passes "without" the fix and the
switch proves nothing. Test the switch first, everything else in its
branch:

<<< @/snippets/proving/switches.go#fix-first

A raft fix hit this: its condition read state through a lock.
:::

A test that shows the fix sweeps with the bug on, asserts the sweep
failed, then sweeps with the fix on and asserts it passed: `off :=
dsttest.Sweep(...)` with `$DSTFIX` unset, a `t.Fatal` if `off.OK()`,
then `on := dsttest.Sweep(...)` with it set. A sweep's workers run the
test again up to the sweep they serve, and there the earlier sweep
returns the report it returned in the test's process, so the
assertion between them holds.

## Validating a fix: hunt wide

A fix that makes its seed pass has fixed *that* history. Hunt a
thousand seeds or more, every known fix on. On raft, a correct fix made
a long-removed server campaign forever in about one seed in a thousand;
a 300-seed hunt missed it.

## Run a control

After any harness or library change, sweep with every known bug fixed
or off. It should find nothing. Classify anything it finds before
fixing: in the case studies, these were over-strong checks, impossible
harness situations, and real mechanisms nobody had seen.

## Measuring the sweep itself: dstbench

List re-insertable fixed bugs in `dstbench.json`, and
`go run github.com/prince776/go-dst-kit/cmd/dstbench` reports per bug
the failure rate per seed (with a 95% interval), seeds and CPU time to
first failure, and how often the precondition was reached.

Use it as a floor, not a target. Hold a few bugs out until the end; what
matters is new bugs found.

Next: [When a seed fails](/guides/debugging).
