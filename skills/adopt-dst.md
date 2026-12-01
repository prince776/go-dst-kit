---
name: adopt-dst
description: Bring a Go project under deterministic simulation testing with go-dst-kit - thread a World through it, substitute std calls, write the first simulation test, and prove its checks with planted bugs.
---

# Adopt go-dst-kit in a Go project

Work a package at a time; each step ends with the project's own tests
green.

1. **Size it.** Read `docs/migrating.md` (start to "4. Do it a package
   at a time"). List what the code does that the simulation must own:
   goroutines, locks, channels, timers, files, network, randomness, and
   any library that starts goroutines or does I/O itself (those need an
   adapter: `dsthttp`, `dstgrpc`, `contrib/...`, or a fake).
2. **Thread the World.** `dstmigrate` does the mechanical part
   (`docs/migrating.md`, "dstmigrate"); review its diff, don't trust it
   blind. In production pass `realworld.New(...)`: an exact passthrough
   to std.
3. **Lint.** `dstlint ./...` until clean. Each finding is an escape the
   simulation can't see; `docs/escapes.md` says how each is caught.
4. **Write the test.** `docs/writing-a-test.md`: hosts and processes in
   the setup, a workload, `h.Always`/`h.Final` checks named for what they
   guarantee, `h.Sometimes`+`h.Expect` for coverage. `docs/worked-example.md`
   is a whole one.
5. **Prove the checks.** One planted bug per check, behind `dstbugs`
   (skill `write-plant`), run with `dsttest.Plants`. A check no plant
   fails proves nothing.
6. **Sweep.** `go test -run TestX -dst.seeds=2000`. Read "Sweeps that
   pass for the wrong reason" in `docs/writing-a-test.md` before
   believing a pass.

Each failing seed: skill `triage-seed`.

Don't: add logic to the real World path; leave a `go` statement, sleep
or file call outside the World "because it's only in tests"; claim the
sweep explored everything (it explores many schedules, at random).
