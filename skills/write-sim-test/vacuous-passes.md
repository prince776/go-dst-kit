# Sweeps that pass for the wrong reason

Each of these made a real sweep pass while bugs were there. Go through
the list before trusting a green run; skill `review-sim-test` uses it
too.

| Trap | How to tell | Fix |
|---|---|---|
| **Crashes with nothing slow.** Instant fakes take no simulated time, so crashes land only between requests. | No crash marker happens mid-request; latency faults off. | Enable `points.latency` (or `Options.Points` with `Slow`) beside the crashes. One service passed 1,000 crash-only seeds and failed most once calls were slow. |
| **Clients unlike the real ones.** A client that gives up, changes a retried request, or ignores a flag the real one acts on. | Compare the test client with the real client's retry and renewal code. | Retry the same request, renew credentials, resend after a lost reply. |
| **A workload that skips writers.** A fix to two of three writers passes. | List every writer of the state a check covers. | Call them all. |
| **Coverage nobody checked.** The workload quietly stopped doing the thing. | The coverage table shows a marker at 0 or a handful of seeds. | `h.Sometimes` in setup for what must happen, its marker where it does. |
| **Assertions on what the setup wrote.** Seeds run in worker processes; `runs++` on a test-function variable changes the worker's copy. | dstlint's `setup-state` rule. | `h.Note` and `dsttest.NotesOf`/`SumNotes`, `h.Count`, or check inside the run. |
| **Runs decided by what differs per process.** A worker finds its run by test name and the order of `Run`/`Sweep`/`Explore`/`Plants` calls. | dstlint's `run-order` rule; the worker fails saying which run differed. | Don't choose runs by a map's order, the time, randomness or the environment. |
| **Inputs that change per process.** Keys generated at test start; crypto drawing a key-dependent number of bytes. | The determinism rerun in another process reports the seed. | Load fixed keys from testdata. |
| **Dates.** Code that buckets by day, month or year. | Seeds start at a random 2030 instant or just before a midnight, month or new year; `Options.Start` pinned hides it. | Leave the start drawn. |
| **A check stronger than nothing fails.** A Final check that never runs because the workload never finishes, or an Always that returns nil on every path. | Plant the bug it is for (skill `write-plant`): a check no plant fails proves nothing. | Fix the check, not the plant list. |
| **Faults that never fired.** A fault enabled whose target the system doesn't have (UDP faults on a TCP-only system). | Run with `-v`: a passing sweep lists the enabled faults that fired in no seed (the coverage table leaves them out). | Enable faults the system can feel; `h.Sometimes("fault: NAME")` the ones that matter. |
