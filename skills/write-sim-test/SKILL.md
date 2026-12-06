---
name: write-sim-test
description: Write a go-dst-kit simulation test for a Go system - servers on hosts, a workload of clients that act like real ones, checks that state what the system guarantees - then grow its faults, prove it with plants, and size its seeds.
---

# Write a simulation test

A simulation finds bugs only in what the workload makes the system do,
and reports them only through checks. Most of a test's power is in those
two choices, not in the runner. Pages named below are under
`$KIT/site/`, where `KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`;
`go doc` gives exact signatures.

The shape to start from:

```go complete
package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

func TestStore(t *testing.T) {
	opts := dsttest.Options{Seeds: 200, Faults: fault.Enable("host.power-loss", "link.cut")}
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		for _, name := range []string{"db1", "db2", "db3"} {
			h.Host(name, func(w *dst.World) { serve(w, name) }) // runs again after each restart
		}
		acked := map[string]string{} // the model: outside every host, so it survives crashes
		writeAcked := h.Sometimes("write acked") // a sweep where no write succeeds tested nothing
		for c := range 2 {
			h.Go(func(w *dst.World) { // clients, on the test's own host, which never fails
				for i := 0; h.Phase() == dsttest.Faulty; i++ {
					k, v := fmt.Sprint("k", w.Rand().IntN(8)), fmt.Sprint(c, "-", i)
					if put(w, k, v) == nil {
						acked[k] = v
						writeAcked()
					}
					w.Sleep(10 * time.Millisecond)
				}
			})
		}
		h.Final("acknowledged writes survive", func(w *dst.World) error { return readBack(w, acked) })
	})
}

// Your system's, in place of these.
func serve(w *dst.World, name string)                      {}
func put(w *dst.World, k, v string) error                  { return nil }
func readBack(w *dst.World, acked map[string]string) error { return nil }
```

## A library that owns a disk

A write-ahead log, an embedded store: no server, no client. The shape
changes (`examples/mistakes/wal` is the worked example; read its
`wal_test.go`):

- The workload runs **inside** `h.Host`: the start function opens the
  library on `w.FS()`, verifies what it recovered, then appends in a loop
  until the power goes. Every boot runs it again.
- The model (what was written, what was acknowledged) lives in the setup
  function, outside the host, so it survives the crash and the next boot
  can judge recovery against it.
- Verify at boot: the recovered records are a prefix of what was written
  and include everything acknowledged (`check.Prefix` does this for you).
  To fail that check by name, see [checks.md](checks.md), "Failing a
  named check from host code".
- A Final powers the host off and reads what its disk kept:
  `m.PowerOff()`, then the library's read function on `m.World().FS()`.
- Opening can fail for a while under disk faults: retry as a service
  retries its startup, and count it with `h.Mark` (or require it with
  `h.Sometimes` if the sweep must reach it).

## Steps

1. **Put each piece where it lives.**
   - Servers go on hosts: `h.Host(name, start)` runs `start` as the
     host's `main`, and again after every restart, on what its disk kept.
     Keep a pointer to the current incarnation if checks need it.
   - Clients are the workload, in `h.Go`, on the test's own host, which
     never fails. Every workload goroutine, and every goroutine it starts,
     must return by the end of the recovery phase, or the seed fails as
     stuck. A loop meant to run forever goes on `h.World().Go`.
   - The model and fakes go in the setup function, outside every host,
     so they survive crashes.
   - A check that needs a host's component reaches it by name:
     `dst.Device[T](m.World(), name)` for a named device (an HSM given
     with `dsttest.Device`), `"root"` for the host's root disk, `"net"`
     for the run's network, each as its factory returned it (by default
     `*simdisk.Disk` and `*simnet.Network`). The code under test keeps
     using `w.FS()` and `w.Net()`. Your own components: skill
     `write-device-or-fault`.
   - Create everything a run uses inside the setup function. Seeds run
     in worker processes: a variable of the test function written by the
     setup changes the worker's copy, and an assertion on it after the
     sweep checks nothing. Report observations with `h.Note` and read
     them with `dsttest.NotesOf` or `dsttest.SumNotes`.
   - Check: the test passes with `Faults` left unset before you add any.
     That is not a crash-free run if a check powers a host off
     (`m.PowerOff()` in a Final): every power loss applies the disk's
     crash model, so unsynced data and directory entries are lost even
     then, and a durability bug fails here already. That is a real
     failure, not noise.

2. **Make the clients act like real ones.** Doing less misses bugs; doing
   more reports bugs that aren't.
   - Retry the same request (same ID, same body) after an error or a
     timeout, and expect the same answer to a resend.
   - Call every writer of shared state, often: lost updates need two
     writers in the same window. Run several clients per identity.
   - Cover every kind of answer (not found, refused, quota), sizes near
     the code's boundaries, and misuse a real client can send (a replay,
     a stale version), checked to be refused.
   - Draw data from `w.Rand()` so seeds vary the data too; keep going
     for the whole fault phase.
   - Record what a client sent *before* sending it: a request whose reply
     is lost may still take effect.
   - A fixed amount of work stops starting operations when
     `h.Phase()` leaves `dsttest.Faulty`, so it fits the run.
   - Give every request a deadline. A read with none can hang after a
     power loss: only TCP keep-alive, 15 seconds later, ends it, and not
     always (site page `tutorial/6-a-failing-seed`, "`dst trace`").

3. **Write checks that mean something.** The reference
   [checks.md](checks.md) has the details; the judgement in short:
   - Name each check for the guarantee it states: `h.Always` for what
     holds after every step (no World use, cheap), `h.Final` for what
     holds once faults stop. A `h.Failf` inline has no name, so a plant
     can't be matched to it: use `h.FailCheck(name, err)`.
   - Promise only what the system documents. Read its contract before
     writing the check; on raft, two of three new failures in one round
     were checks promising more than raft does.
   - Check only what's observable: with two consumers, the recorded order
     isn't the handoff order.
   - Allow for the faults in liveness bounds ("leader within 2s of the
     cluster being quiet": `h.Quiet`, `h.Timeline`), in true time
     (`h.Now`), never a host's skewed `w.Now`.
   - For linearizability record a `check.History` and use
     `check.Linearizable`; mark a timed-out write `Abandon`, not `Fail`.
     For crash recovery of an ordered log, `check.Prefix`.
   - Declare what must happen with `h.Sometimes` in setup and call its
     marker where it happens, so a sweep that never reached it fails
     instead of passing.

4. **Add faults one family at a time.** `Options.Faults` defaults to
   none. Enable one family (`host.power-loss`, then `link.cut`, then
   `disk.torn`, ...), get it green, then move to
   `dsttest.DefaultFaults()`. Some faults are left out of the default on
   purpose and are enabled by name when the system expects them:
   `process.kill`, `host.crash`, `host.lose`, `clock.step`,
   `disk.corrupt`, `disk.data-writeback` (ext4 `data=writeback`: zeros
   inside a file after a crash). A kill halts every goroutine of the
   process at its next World operation and runs no defers, as a real
   SIGKILL does; don't treat a missing deferred cleanup as a bug.

5. **Rule out a vacuous pass.** Go through [vacuous-passes.md](vacuous-passes.md)
   before trusting a green sweep. The usual one: instant fakes, so
   crashes land only between requests. Pair crashes with latency
   (`points.latency`).

6. **Prove each check.** Plant the bug each check is for and show it
   fails, and fails through that check (skill `write-plant`).

7. **Size the seeds.** `-dst.seeds` and `-dst.first` shape `dsttest.Run`
   alone, not `dsttest.Sweep` or `dsttest.Plants`. Every push: a fixed
   range (`Options.Seeds`, default 100) as a regression gate. Nightly:
   `-dst.seeds=N -dst.first=random -dst.keepgoing`, N sized to a few
   minutes per test. Read the coverage table: a marker few seeds reach is
   barely tested. The report's count ("8 seeds from 1") can be smaller
   than `-dst.seeds`: without `-dst.keepgoing` a sweep stops at its first
   failures, and the seeds already running in parallel finish.

8. **Keep memory bounded.** A goroutine blocked at a run's end stays
   parked for good, holding what it references; a worker is replaced
   after its budget (`-dst.budget`). A fake that holds a lot is emptied
   with `h.OnRelease`.

To reach rare bugs, run guided exploration next to the sweeps: skill
`explore-rare-bugs`.

Never make a failure pass by weakening a check, narrowing the faults or
lowering the seeds: skill `triage-seed`.

## Read when

- Designing the workload, phases, features: `$KIT/site/guides/workload.md` (/guides/workload)
- Writing checks, bounds, oracles: `$KIT/site/guides/checks.md` (/guides/checks)
- The whole path on one example: `$KIT/site/tutorial/1-a-store-on-a-host.md` to `4-checks.md` (/tutorial/1-a-store-on-a-host)
- Every fault and what it does: `$KIT/site/reference/fault-model.md` (/reference/fault-model)
- Worker processes, budgets, what a setup may depend on: `$KIT/site/internals/execution.md` (/internals/execution)
- Seed counts and CI: `$KIT/site/guides/ci.md` (/guides/ci)
- What a pass doesn't tell you: `$KIT/site/limits.md` (/limits)
