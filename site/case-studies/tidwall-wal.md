# Case study: tidwall/wal

tidwall/wal is a write-ahead log for Go, about 1,000 lines. You `Write`
an entry at an index (or `WriteBatch` several), `Read` it back by index,
and truncate from the front or the back. Entries live in segment files
that roll when they fill. The README promises "high durability", and the
default options fsync after every write. So an entry whose `Write`
returned nil must survive a crash, and a reopened log must hold the
entries written, in order, and nothing else. This was a small adoption:
one test file, three planted bugs, two findings.

## 1. How it was put under simulation

**What moved onto the World.** The log takes its World in
`Options.World`. Nil means the World the code runs on (`dst.Or`), which is
the real World in production. Its goroutines, timers, clock and file
operations go through the World. The public API is otherwise unchanged,
and the package's own tests pass on the real World.

**Workload.** One simulated host runs the log with small segments (512
bytes, so segments roll often). After each boot the log is opened and the
recovered state is judged; then a loop appends, one entry or a batch of
up to four, with random sizes up to 200 bytes, and reads back a random
entry. A model outside the host records every entry before it is sent
and marks it acknowledged when the write returns, so it survives crashes.
If a write fails, the boot stops writing until the next restart.

**Faults.** Power loss (`host.power-loss`) and what it does to the disk
(`faults.PowerLossEffects()`), in a 5 second fault phase and a 1 second
recovery phase. Each run ends with a deliberate final power loss, and the
recovered state is judged against the model.

**Checks.**

- `acknowledged writes survive a crash`: what a reopened log holds is
  the entries written, in order. Everything acknowledged is there, and
  nothing else.
- `the log opens after a crash`: `Open` succeeds after a power loss.
- `a read returns the entry written at that index`: `Read(i)` returns
  entry `i`. This check is registered first, so a wrong read is
  reported as itself and not as a wrong recovery.

Coverage markers make a sweep fail if it never reached an acknowledged
append, an acknowledged batch, a reopen after a crash, or a crash that
dropped unacknowledged entries.

**Planted bugs.** Each is a `dstbugs.Bug` switch in `wal.go`. The test
`TestChecksCatchTheirBugs` runs each with the candidate fixes on and
requires the named check to fail:

| Plant | Caught by | What it does |
|---|---|---|
| `write-skips-fsync` | `acknowledged writes survive a crash` | a write is acknowledged before its fsync and lost in a power loss |
| `no-tail-repair` | `the log opens after a crash` | a torn last write makes `Open` fail with `ErrCorrupt` (upstream's behaviour) |
| `read-off-by-one-in-old-segment` | `a read returns the entry written at that index` | a read from a closed segment returns the neighbouring entry |

## 2. What it found

| | Bug | Check that caught it | Faults needed | How often | Upstream status |
|---|---|---|---|---|---|
| A | A power loss during a `Write` leaves part of the entry at the end of the last segment. `Open` then fails with `ErrCorrupt`, and the acknowledged entries before it cannot be read | `the log opens after a crash` | power loss that tears a write (on v0.3.0: `disk.torn-bytes`) | 106 of 2,000 seeds, first at seed 11 (earlier kit version); 19 of 300, first at seed 11 on v0.3.0 | not reported. An open upstream issue (#21) already describes it |
| B | A new segment file is never made durable: `cycle()` creates it and never fsyncs the log directory. After a power loss its name can be gone, and with it every acknowledged entry in it. If a middle segment's name is lost and a later one survives, `Open` succeeds and `Read` of an index in the gap panics | `acknowledged writes survive a crash` (a panic surfaces directly) | a file system that does not commit a directory entry with the file's fsync (`faults.StrictPOSIX()`) | 1,005 of 2,000 seeds with strict POSIX (870 lost writes, 135 `Read` panics); 126 of 300 on v0.3.0 | not reported. An open upstream issue (#43) already describes the missing directory fsync |

Each has a candidate fix behind a `dstbugs.Fix` switch, off by default
and compiled out without the `dstbugs` tag:

- A: `truncate-torn-tail`. Loading the tail segment stops at the first
  entry that does not parse, truncates the file to the end of the last
  whole entry, fsyncs, and continues. The format has no checksum, so this
  repairs a short tail only, not garbage inside the file.
  With it, 2,000 of 2,000 seeds pass.
- B: `sync-dir`. Fsync the log directory after creating a segment, and
  the parent after `MkdirAll`. With it, 0 of 2,000 seeds fail.

Both come with a draft comment for the matching upstream issue; neither
has been posted. Bug A also has an ordinary test with no simulation,
`TestOpenAfterTornLastWrite`, which fails on unfixed code with `Open after
a torn last write: log corrupt`. Bug B needs a crash model, so only the
simulation reproduces it.

### Notable findings

**The disk model decides whether bug B exists.** On the simulated disk's
"ordered" mode (like ext4 `data=ordered`, where any fsync commits earlier
metadata) it does not happen: 0 failures in 2,000 seeds. In strict POSIX
mode it does. POSIX says an fsync of a file need not make its directory
entry durable, and file systems differ. The finding is "this log is not
portable", and it names the fix that makes it so. The same shape exists
in `TruncateFront`, `TruncateBack` and the start and end cleanup of
`load()`, which this test does not exercise.

**A missing gap check hides behind the lost name.** `load()` does not
check that segments are contiguous. A lost middle segment name gives a
log whose `LastIndex` comes from the last segment, so the log looks
whole until a `Read` lands in the gap and panics with `index out of
range`. Both a short log and a panic come from one cause, and the check
`acknowledged writes survive a crash` reports both.

Both findings came from plain sweeps, with no guided exploration.

## 3. On v0.3.0

Every known bug is still caught, with two of them now needing a fault
that v0.3's defaults do not enable. v0.3's disk follows real file
systems, so a plain power loss no longer covers what POSIX merely allows.

| Bug | Default faults | With `faults.StrictPOSIX()` |
|---|---|---|
| A, torn last write | not caught (0 of 300) | 19 of 300 (6.3%), first seed 11 |
| B, segment names not durable | not caught (0 of 300) | 126 of 300 (42%): 93 lost writes, 16 `Read` panics, 6 shortened logs (`first index N, want 1`), 11 that are bug A |
| plant `write-skips-fsync` | 213 of 300 (71%), first seed 1 | |
| plant `read-off-by-one-in-old-segment` | 300 of 300, first seed 1 | |

- **Bug A needs `disk.torn-bytes`.** v0.3's `disk.torn` tears a crashed
  write at a page boundary only, and a write inside one page is whole or
  absent. This workload's appends are 10 to 220 bytes into segments of
  at most about 700 bytes, so they never cross a page. Byte-granular
  tears are what POSIX allows and what the crash oracle did not see on
  default Linux file systems, so they sit in `faults.StrictPOSIX()`. In
  production the segment is 20 MB and entries do span pages, so the
  scenario is real either way. The `no-tail-repair` plant now declares
  `faults.StrictPOSIX()` in its options.
- **Bug B needs `disk.fsync-strict` and `disk.dirs-unordered`**, both in
  `StrictPOSIX()`, as before.
- **Bug A's rate matches the earlier kit version** under strict POSIX:
  6.3% against 5%, with the same first seed (11).
- **The two findings separate cleanly.** With only the `sync-dir` fix
  on, under strict POSIX, bug B disappears (0 lost writes, 0 panics) and
  exactly bug A's 19 seeds remain. With both fixes on, 0 of 300 fail.
  The base sweep with no bug passes 300 of 300.

One check changed shape. The final check used to power the host off and
then open the log on the powered-off host's World. In v0.3 that World is
for its disk only: an `Open` that fsyncs the directory (which the
`sync-dir` fix makes it do) waits on the dead host and fails the run as
misuse. The final check now powers the host off and on, and the new
boot's own `Open` and recovery are judged. That is also what a real
machine does. What is asserted is unchanged: the same three checks, the
same violations, and every run still ends in a power loss judged against
the model. Per-seed identities moved, so the rates above were measured
again.

## 4. How to replay

From the fork's checkout:

```sh
go test -run '^TestSimWAL$'                       # 100 seeds, default faults
go test -run '^TestSimWAL$' -dst.seed=1           # replay one seed
go test -tags dstbugs -run TestChecksCatchTheirBugs   # the three plants
go test -run TestOpenAfterTornLastWrite            # bug A, no simulation: fails on unfixed code
DSTFIX=truncate-torn-tail go test -tags dstbugs -run TestOpenAfterTornLastWrite -count=100
```

To see bug A or bug B on v0.3.0, add `faults.StrictPOSIX()` to the fault
mix in the test's options. A seed replays only on the exact code and kit
version it was found on. With `DSTFIX=sync-dir,truncate-torn-tail` the
base sweep passes.
