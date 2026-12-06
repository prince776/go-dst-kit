---
name: adopt-dst
description: Bring a Go project under deterministic simulation testing with go-dst-kit, end to end - size the work, migrate package by package, write the first simulation test, prove its checks, and set up CI sweeps. The overview that sends each step to its own skill.
---

# Adopt go-dst-kit in a Go project

The kit runs a Go system's real code under a deterministic scheduler with
simulated time, disks and network, injecting faults from a seed; a
failing seed replays exactly. Adoption is: give the code a World, write a
test, prove it. Work one package at a time; each step ends with the
project's own tests green. Pages named below are under `$KIT/site/`,
where `KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`
(after `go get github.com/prince776/go-dst-kit`). `go doc` gives exact
signatures.

1. **Size it.** Read site page `guides/migrating` up to "Step 1". Place
   the project on its L1–L4 scale: the hardest dependency sets the
   level. List what the code does that the simulation must own
   (goroutines, locks, channels, timers, files, the network,
   randomness), and every library that starts goroutines or does I/O
   itself: each needs an adapter (`integration/dsthttp`,
   `integration/dstgrpc`, `integration/x/...`) or a fake (skill
   `fake-service`). Check the faq and site page `limits` for what can't
   be simulated (cgo, a dependency's own threads) before promising
   anything.

2. **Migrate, a package at a time.** Skill `migrate-package`: dstmigrate,
   review, dstlint, then the real-World tests unchanged. Production gets
   `realworld.New(realworld.Options{})`, an exact passthrough to std.
   Don't add logic to the real World's path, and don't leave a `go`
   statement, a sleep or a file call outside the World "because it's only
   in tests".

3. **Write the first test.** Skill `write-sim-test`: servers on hosts,
   clients in the workload, checks named for what the system guarantees.
   Start with no faults (`Options.Faults` defaults to none) and get a
   clean pass, then add one fault family at a time up to
   `dsttest.DefaultFaults()`. Fake the services you don't run (skill
   `fake-service`).

4. **Prove the checks.** One planted bug per check (skill `write-plant`),
   run by `dsttest.Plants` under the `dstbugs` tag. A check no plant
   fails proves nothing.

5. **Rule out a vacuous pass.** Skill `review-sim-test` against your own
   test, before you believe a green sweep.

6. **Set up CI.** Every push: the fixed seeds (`Options.Seeds`, default
   100) as a regression gate, plus the plants as their own job. Nightly:
   `go test ./pkg -run '^TestX$' -dst.seeds=N -dst.first=random -dst.keepgoing`,
   N sized to a few minutes. `-dst.seeds` and `-dst.first` reach
   `dsttest.Run` only, not `dsttest.Sweep` or `dsttest.Plants`. Without
   `-dst.keepgoing` a sweep stops at its first failures, so its report
   can count fewer seeds than asked. Run guided exploration next to the
   sweeps from the start (skill `explore-rare-bugs`).

7. **When a seed fails:** skill `debug-failure`, then `triage-seed`; for
   a bug in someone else's code, `report-bug`.

What to say about the result: a sweep explores many schedules and fault
timings at random; it is evidence, not proof. Say how many seeds ran,
with which faults, and which checks were proved by plants.

## Read when

- Why simulate, and what it costs: `$KIT/site/start/why.md` (/start/why)
- A ten-minute first run: `$KIT/site/start/quickstart.md` (/start/quickstart)
- The tutorial, one example from a store to CI: `$KIT/site/tutorial/1-a-store-on-a-host.md` (/tutorial/1-a-store-on-a-host)
- Questions people ask first: `$KIT/site/start/faq.md` (/start/faq)
- What a pass doesn't tell you: `$KIT/site/limits.md` (/limits)
- Seeds and CI: `$KIT/site/guides/ci.md` (/guides/ci)
- Every page in one file, for reading whole: `$KIT/site/public/llms-full.txt`
