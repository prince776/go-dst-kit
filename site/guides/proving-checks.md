# Proving your checks work

A sweep that passes says one of two things: the system is correct, or
the checks can't see the bug. You can't tell which from the pass. The
way to tell is to put a bug in on purpose and watch a check catch it.

## Planting a bug

A planted bug is a known mistake behind a switch:

```go
if !dstbugs.Bug("ack-before-fsync") {
	f.Sync()
}
```

`dstbugs.Bug` is the constant `false` in every build without the
`dstbugs` build tag, so it inlines away. Production never contains the
bug and pays nothing for the switch. With the tag, the switch is on when
its name is listed in `$DSTBUG` (comma-separated, read on each call).

Plant the bug as it really happens, not a stronger version. An easier bug
flatters the sweep.

## Showing each check catches its bug

```go
//go:build dstbugs

func TestChecksCatchTheirBugs(t *testing.T) {
	dsttest.Plants(t, dsttest.Options{Seeds: 50, KeepGoing: true, Faults: dsttest.AllFaults}, cluster, []dsttest.Plant{
		{Bug: "vote-twice", Checks: []string{"one vote per term"}, Why: "a node votes twice in a term"},
		{Bug: "ack-before-fsync", Checks: []string{"acknowledged writes survive"}, Seeds: 300},
	})
}
```

`go test -tags dstbugs` sweeps once with no plant, which must pass, then
once per plant with `$DSTBUG` set to it. Each plant's sweep must fail,
and every failing seed must fail one of the checks the plant names. It
also reports, as problems:

- a plant caught by the **wrong** check: the right one is weaker than it
  looks;
- a plant whose switch the sweep **never reached**: the workload can't
  trigger the bug, so no check could catch it;
- a plant naming a check the test doesn't register.

A bug whose symptom is a stall fails the runner's own liveness check;
name it `dsttest.WorkloadFinishes`.

## Trying a fix before it replaces the code

The same switch, the other way round, is a candidate fix:

```go
if !dstbugs.Fix("deliver-unlocked") {
	deliver(ev)     // the code as it is
} else {
	queueEvent(ev)  // the fix being tried
}
```

`$DSTFIX` turns fixes on. This lets the fix and the original live side
by side while a sweep shows the fix works, and while you check it breaks
nothing else.

::: danger Keep the off path the code exactly as it was
In a simulation, a lock, a channel operation or a clock read is a
scheduling point. Anything added to the switch's *condition* runs even
with the fix off, which changes every run, so the seed that found the bug
stops failing "without" the fix, and the switch proves nothing. Test the
switch first, and do everything else inside its branch:

```go
if !dstbugs.Fix("index-only-advances") {
	setLast(i)                              // the code as it was
} else if last := getLast(); i > last {     // the read happens only when the fix is on
	setLast(i)
}
```

This bit a real fix on raft: its condition read state through a lock, and
the failing seed passed with the fix off.
:::

## Validating a fix: hunt wide

A fix that makes its seed pass has only shown it fixes *that* history.
Before trusting it, run a wide hunt (a thousand seeds or more, every
known fix on) and see that it breaks nothing else. On raft, a fix that
was right for its bug made a long-removed server campaign forever, once
in about a thousand seeds. A 300-seed hunt missed it.

## Run a control

After any change to the harness or the library, run the sweep with every
known bug fixed or switched off. It should find nothing. If it finds
something, classify it before you fix anything. Across the case studies,
control failures were sometimes a check promising too much, sometimes
the harness creating an impossible situation, and sometimes a real
mechanism no one had seen.

## Measuring the sweep itself: dstbench

Every bug you fix is ground truth: a known way the code was wrong. Keep
fixed bugs re-insertable, list them in `dstbench.json`, and
`go run github.com/prince776/go-dst-kit/cmd/dstbench` reports, per bug,
the failure rate per seed with a 95% interval, the seeds and CPU time to
the first failure, and how often the bug's precondition was reached.
That's how you tell whether a change to the workload or the library finds
bugs more often.

Use it as a floor, not a target. Hold a few bugs out and look at them
only at the end; the measure that matters is new bugs found.

Next: [When a seed fails](/guides/debugging).
