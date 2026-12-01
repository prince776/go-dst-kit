---
name: write-plant
description: Plant a known bug behind a dstbugs switch to prove a go-dst-kit simulation check catches it, or try a candidate fix behind one.
---

# Write a planted bug

A plant re-inserts a bug a check is meant to catch, so the sweep shows
the check fails on it, and only it. The contract is in the `dstbugs`
package doc; the test side in `docs/writing-a-test.md`, "Proving the
checks: planted bugs".

1. **Pick the check and the bug.** Name the guarantee the check states
   ("acknowledged writes survive") and the smallest code change that
   breaks it (ack before fsync). One plant per check, at least.
2. **Switch it in the code under test:**

   ```go
   if dstbugs.Bug("ack-before-fsync") {
   	ack() // the bug: acknowledged before it is durable
   }
   f.Sync()
   ```

   Keep the switched-off path the code as it is, exactly: test the
   switch first, and do anything the bug needs only inside its branch (a
   lock or clock read outside it changes the schedule of every run).
   Without the `dstbugs` build tag the switch is the constant false.
3. **List it** in a `//go:build dstbugs` test:

   ```go
   dsttest.Plants(t, opts, setup, []dsttest.Plant{
   	{Bug: "ack-before-fsync", Checks: []string{"acknowledged writes survive"}, Seeds: 300},
   })
   ```

4. **Run** `go test -tags dstbugs -run TestPlants`. The plant must be
   reached, fail, and fail only through its `Checks`. Caught by another
   check, or by `dsttest.WorkloadFinishes` when you expected a data
   check, means the intended check is weaker than it looks: fix the check
   or the workload, not the plant list.

A candidate fix goes behind `dstbugs.Fix("name")` the same way, so the
sweep can try it (`DSTFIX=name`) before it replaces the code.
