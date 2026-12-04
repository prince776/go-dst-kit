---
name: adopt-dst
description: Bring a Go project under deterministic simulation testing with go-dst-kit - thread a World through it, substitute std calls, write the first simulation test, and prove its checks with planted bugs.
---

# Adopt go-dst-kit in a Go project

Work one package at a time. Each step ends with the project's own tests
green. Page names below are the site's (`llms-full.txt` holds them all);
`go doc` gives exact signatures.

1. **Size it.** Read site page `guides/migrating` up to "Do it a package
   at a time". List what the code does that the simulation must own:
   goroutines, locks, channels, timers, files, the network, randomness.
   List too every library that starts goroutines or does I/O itself. Each
   needs an adapter (`dsthttp`, `dstgrpc`, `integration/x/...`) or a fake (skill
   `fake-service`).
2. **Thread the World.** `dstmigrate -world 'Server=$.w' ./pkg` does the
   mechanical part (`-n` prints instead of writing). Review its diff; don't
   trust it blind. In production pass `realworld.New(realworld.Options{})`,
   an exact passthrough to std.
3. **Lint.** Run `dstlint ./...` (`-json` for a machine-readable report)
   until it's clean. It checks every package whose code imports dst;
   `dstlint -scope ./...` says which it checked and why. Each finding is
   an escape the simulation can't see: fix it, or excuse a deliberate
   line with `//dst:ok rule: why` (`//dst:real` for a package that only
   wires up the real World). Site page `guides/escapes` says how each
   kind is caught.
4. **Write the test.** Skill `write-sim-test`: servers on hosts, clients in
   the workload, checks named for what they guarantee.
5. **Prove the checks.** Plant one bug per check behind `dstbugs` (skill
   `write-plant`) and run them with `dsttest.Plants`. A check that no plant
   fails proves nothing.
6. **Sweep.** Run `go test -run TestX -dst.seeds=2000`, TestX being the
   test that calls `dsttest.Run` (the flag doesn't reach `Sweep`). Before believing a
   pass, read "Sweeps that pass for the wrong reason" in site page
   `guides/workload`.

For each failing seed, use skill `debug-failure`, then `triage-seed`.

Don't add logic to the real World's path. Don't leave a `go` statement, a
sleep or a file call outside the World "because it's only in tests". Don't
claim the sweep explored everything: it explores many schedules, at
random.
