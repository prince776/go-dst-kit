---
name: debug-failure
description: Find out what happened in a failing go-dst-kit simulation seed - read the report, query its bundle with dst explain -json and dst trace -json, and replay it with the event log.
---

# Debug a failing seed

Every failing seed leaves a report, a replay command and a bundle (a
directory). Read them in this order and stop when you know the first
event after which the state was wrong. Site page `guides/debugging` is the
long form, with real output.

1. **Get the records.** Rerun the sweep with `-dst.json=-` (or `=FILE`).
   Each `"kind":"seed"` line has `outcome`, `failure` (`kind`, `check`,
   `message`), `replay` and, for the first failing seed, `bundle`. The
   `"kind":"summary"` line ends the call. Check `"schema"` is 1; the
   fields are in site page `reference/flags`.
2. **Install the CLI** once:
   `go install github.com/prince776/go-dst-kit/cmd/dst@latest`.
3. **Ask the bundle.** Run `dst explain -json BUNDLE`. `kind` and `error`
   say what failed, `faults_active` what was injected around it,
   `goroutines` who was involved and why (each with its `recent` events),
   and `look_first` the places in your code to read first (`at`, `func`,
   `why`). For a stuck or deadlocked run, the goroutines say what each
   waits on.
4. **Narrow the trace.** `dst trace -json BUNDLE` prints one event per
   line (`step`, `sim_ns`, `host`, `process`, `goroutine`, `kind`, `msg`).
   Filter it with `-host H`, `-goroutine G`, `-kind K`, `-from D` and
   `-to D`, or take `-around N` events around the failure. Work backwards
   from the failure to the first wrong event.
5. **Replay it.** Run the `replay` command. It reruns the seed with
   `-dst.v`, printing every scheduling decision, message, crash and
   partition with simulated times. Add `dst.Logf` calls to see your own
   state in the same log. A seed replays the same way every time on the
   same code, kit and Go release; `dst replay BUNDLE` checks that it did.
6. **Step through it**, if reading isn't enough: `dst debug BUNDLE -at
   STEP` prints the `dlv` command that stops at that step.
7. **Compare two failures** with `dst diff A B`: the two bundles'
   differences, then the first event at which they diverge.

Then decide what it is: skill `triage-seed`. Don't change a check to make
the failure go away.
