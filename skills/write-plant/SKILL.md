---
name: write-plant
description: Plant a known bug behind a dstbugs switch to prove a go-dst-kit simulation check catches it, or try a candidate fix behind one.
---

# Write a planted bug

A plant re-inserts a bug a check is meant to catch. The sweep then shows
that the check fails on it, and only that check. The contract is in
`go doc github.com/prince776/go-dst-kit/dst/dstbugs`. The test side is in site
page `guides/proving-checks`.

1. **Pick the check and the bug.** Name the guarantee the check states
   ("acknowledged writes survive"). Then name the smallest code change
   that breaks it (ack before fsync). Plant at least one per check.
2. **Switch it in the code under test:**

   ```go
   if dstbugs.Bug("ack-before-fsync") {
   	ack() // the bug: acknowledged before it is durable
   }
   f.Sync()
   ```

   Keep the switched-off path exactly the code as it is: test the switch
   first, and do anything the bug needs only inside its branch. A lock or
   a clock read outside the branch changes the schedule of every run.
   Without the `dstbugs` build tag, the switch is the constant false.
3. **List it** in a `//go:build dstbugs` test:

   ```go
   dsttest.Plants(t, opts, setup, []dsttest.Plant{
   	{Bug: "ack-before-fsync", Checks: []string{"acknowledged writes survive"}, Seeds: 300},
   })
   ```

4. **Run** `go test -tags dstbugs -run TestPlants`. `Plants` runs the
   seeds its options and `Seeds` give; `-dst.seeds` doesn't reach it. The plant must be
   reached, fail, and fail only through its `Checks`. If another check
   catches it, or `dsttest.WorkloadFinishes` does when you expected a data
   check, then the intended check is weaker than it looks. Fix the check
   or the workload, not the plant list.

A candidate fix goes behind `dstbugs.Fix` the same way, so the sweep can
try it (`DSTFIX=name go test -tags dstbugs ...`) before it replaces the
code.
