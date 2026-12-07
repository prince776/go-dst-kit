# Case study: go-diskqueue

go-diskqueue is NSQ's filesystem-backed FIFO queue, about 700 lines. A
`Put` appends a message to a data file, a reader hands messages to a
consumer, and a small metadata file records how far reading has got.
Files roll when they fill up. It promises that messages come out in
order and that what was synced survives a crash. Upstream does not write
that contract down; the adoption stated it (below) and tested it. It was
the kit's first adoption of a real project.

## 1. How it was put under simulation

**What moved onto the World.** `dstmigrate` rewrote the goroutine, the
channels and `select`, the lock, the ticker, the file calls and the
randomness. The queue's logic is untouched.

- `New(name, dataPath, ...)` keeps its signature and runs on the real
  World, rooted at `dataPath`.
- `NewWorld(w, opts, name, dataPath, ...)` takes a World. `dataPath` is
  relative to the World's file system.
- `ReadChan()` and `PeekChan()` return `dst.Chan[[]byte]`. In
  production, `.Raw()` gives the native `<-chan []byte`.
- `Options.OnSync` is called after each successful sync. The tests use
  it to learn what is durable.

Upstream's own tests pass on the real World as before. On upstream's
726 lines, `dstmigrate` made 57 changes to the queue and 166 to its
tests. It left the constructor's World and two `sync/atomic` counters in
the tests, which `dstlint` then flagged.

**The contract the tests check.**

- Every delivered message is one that was put, byte for byte.
- Messages come out in the order they were put. After a crash, delivery
  may restart from an earlier message, but never skips one.
- A message put before a sync completed survives a crash, unless it was
  consumed before that sync. (`Put` returns before its data is synced.)
- A message whose consumption was synced is never delivered again.
- Close then reopen loses nothing and redelivers nothing.
- With no disk faults, no file is set aside as bad.
- Once faults stop, every surviving message is delivered.

One exemption: after a crash, the message being handed to a consumer at
that moment may be lost. The queue counts a message as consumed when it
hands it over.

**Workloads and faults.** A model of what was put and delivered lives
outside the simulated machine, so it survives crashes.

| Sweep | Workload | Faults |
|---|---|---|
| `TestDSTNoFaults` | one producer and one consumer: puts, receives, clean reopens | scheduling only |
| `TestDSTCrashes` | the same | process crashes with power loss (unsynced writes lost), torn writes, power loss inside I/O calls |
| `TestDSTConcurrentNoFaults`, `TestDSTConcurrentCrashes` | two producers and two consumers, with clean reopens | none, then crashes |
| `TestDSTProducersPeekNoFaults`, `TestDSTProducersPeekCrashes` | two producers and one consumer that also peeks | none, then crashes |
| `TestDSTConcurrentFixedPace` | the concurrent workload at a fixed pace, as a floor | none |

The exact checks on gaps and peeks need one consumer: with two, the
order of handoffs cannot be observed.

**Planted bugs.** Each of the five bugs below can be put back with
`DSTBUG=<name>` (build tag `dstbugs`), and `dstbench.json` lists the
sweeps that should catch each. Bug 5 is held out of the benchmark. With
a bug re-inserted, its sweep first fails at the seed that found it.

## 2. What it found

| # | Bug | Check that caught it | Faults needed | How often | Upstream status |
|---|---|---|---|---|---|
| 1 | No directory fsync after renaming the metadata file into place. Power loss can undo the rename, so consumption that was synced is redelivered | no redelivery of synced consumption, in `TestDSTCrashes` | power loss | seed 1 of the crash sweep; 52% of seeds in the crash sweep | not reported |
| 2 | `Close` persisted metadata without fsyncing the data it covers. Power loss soon after a clean shutdown loses acknowledged messages | close then reopen loses nothing | power loss after a clean close | seed 32 of the crash sweep; 10% of seeds | not reported |
| 3 | A data file left by a crash before the first sync was reused in place. After restart the reader parses the old run's bytes, declares the file corrupt and loses acknowledged messages | no file set aside as bad, and nothing acknowledged lost | a crash in a new queue's first sync interval | seed 236 of the crash sweep; 0.3% of seeds | not reported |
| 4 | Reading past the end of a file the writer just rolled away from: a false corruption report and a `.bad` file. Nothing is lost | no file set aside as bad | none | seed 18 of the no-fault sweep; 1.7% of seeds in `TestDSTNoFaults`, more with concurrency | known upstream (issue #38) |
| 5 | After a read error the writer moves to the next file number at offset 0, over a file a crashed run left there. The reader takes the old run's torn tail for corruption and an acknowledged, synced message is lost | no file set aside as bad, and nothing acknowledged lost | two crashes in a row | seed 4741809724240498 of the concurrent crash sweep; 1 in 3,000 seeds on v0.3.0 | not reported |

Seed counts are from the first sweep that found each bug, on the
previous kit version. The rates in the last two columns are from the
v0.3.0 runs in section 3.

The fork keeps each fix in its own commit, and a branch with the same
five fixes on upstream's `master`, in upstream's style (plain `os`, no
go-dst-kit), for proposing upstream. Nothing has been proposed.

### Notable findings

**Bug 3 needs no power loss.** Any crash in a new queue's first sync
interval (by default its first 2 seconds or 2,500 messages) leaves data
without metadata. A panic or an OOM kill is enough. It reproduces on
upstream `master` with real files, in an ordinary test: the reader hits
`invalid message read size (1094795585)`, which is the old run's `AAAA`,
and the restarted queue's messages are lost. A plain crash sweep found it at seed 236.

**Bug 4 was found without being told where to look.** The no-fault
sweep reached a known upstream issue by itself, on seed 18. Its
upstream test fails on upstream `master` and passes in the fork.

**Bug 5 is bug 3 by another path, and it is rare.** It is the same
mechanism (a file from a crashed run is written over without being
truncated), reached through a read error and a second crash. It was held
out of the benchmark and found once by a plain sweep. In the concurrent
workload, lagging consumers hide one of these bugs and expose another,
so the workloads vary the pace.

## 3. On v0.3.0

Every known bug is still caught. The upgrade ran `dstupgrade`, wired the
coverage markers by hand, and switched the disk fault from
`faults.Disk()` to `faults.PowerLossEffects()`. v0.3's disk defaults
follow real file systems, so `disk.dirs-unordered` is no longer in the
default mix. All seven sweeps pass at 300 seeds with no bug planted.

Failing seeds out of 300, with the previous kit version's rate where the
fork recorded one ("single" is the one-producer crash sweep, "concurrent"
the two-and-two sweep):

| Bug | v0.3.0 | Before |
|---|---|---|
| 1 rename-without-dir-sync | single 52%, concurrent 53% (default faults) | 45% |
| 2 close-without-fsync | single 10.3%, concurrent 5.0% | 9.3% single, 0% concurrent |
| 3 reuse-file-without-metadata | single 0.3%. Concurrent: not caught by default faults, 0.7% with `faults.StrictPOSIX()` | 0.3% single, 0% concurrent |
| 4 read-past-rolled-file | no faults: 1.7%, concurrent 50.7%, fixed pace 100% | 4%, concurrent 100% |
| 5 reuse-file-after-read-error (held out) | single: 1 in 3,000 with `faults.StrictPOSIX()`. Concurrent: 2 in 3,000 by default, 1 in 300 with `StrictPOSIX()` | found once |

The upgrade changed one check. In `TestDSTConcurrentCrashes`, seed 71
failed: a consumer handed a message dies before processing it when the
power goes. The queue counts that message as consumed at handoff. That is
the contract's documented exemption, and the single-consumer model
already had it. The concurrent model now allows up to one lost message
per consumer, the oldest undelivered acknowledged ones of each producer.
Every bug is still caught, with losses well past that bound.

## 4. How to replay

From the fork's checkout, `go-diskqueue`:

```sh
go test -run TestDST                                   # 300 seeds each, a few seconds
go test -run TestDST -dst.seeds=20000 -dst.first=random
go test -run '^TestDSTCrashes$' -dst.seed=32 -dst.v    # replay one seed with its event log
```

With a bug put back:

```sh
DSTBUG=close-without-fsync go test -tags dstbugs -run '^TestDSTCrashes$' -dst.seed=32
```

The benchmark of all five, with go-dst-kit's `dstbench`, reads
`dstbench.json`. The five names are `rename-without-dir-sync`,
`close-without-fsync`, `reuse-file-without-metadata`,
`read-past-rolled-file` and `reuse-file-after-read-error`.
