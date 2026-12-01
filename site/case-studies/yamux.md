# Worked example: hashicorp/yamux

yamux multiplexes streams over one connection: sessions, flow-control
windows, keepalives, goroutines and channels throughout. This is its
adoption from this repository's docs alone, as someone new to them
would do it, with what it took and what it found. (Nothing here went to
yamux: it is a local branch.)

## 1. Prepare (by hand, before the tool)

- `go.mod`: Go 1.25 and a require of go-dst-kit.
- A file marking the package for dstlint: `//dst:simulated`.
- The World's home: `Session` gets a field, `world *dst.World`. The
  existing `Config` gets its `World` from the tool (step 2). Nothing in
  yamux's public API changes: `Server(conn, config)` and
  `Client(conn, config)` keep their signatures, and a nil
  `Config.World` is the real World.

## 2. Migrate

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate -tests \
  -test-world 'realworld.Default()' \
  -world-field 'Config.World' \
  -world 'Session=$.world,Stream=$.session.world' .
```

What that did, across 7 files: every `go`, channel, `select`, timer,
`sync` primitive and clock read moved to the World; `newSession(config,
...)` starts with `w := config.World` (the real World when nil) and its
`&Session{...}` literal gets `world: w`; `newStream(session, ...)`
takes `session.world`; the notify helpers' `select { case ch <- v:
default: }` became `ch.TrySend(v)`, which needs no World; yamux's own
tests run on the real World.

## 3. The two hand edits left

- **A pool of timers.** `timerPool` is a package-level pool of stopped
  timers. A `dst.Pool` in a simulation keeps nothing (Get calls New), so
  only New's World was wrong: `Session.writeTimer()` makes the timer in
  the session's World when it's simulated, and takes it from the pool
  otherwise (New uses `realworld.Default()`). Production keeps its
  pooling, behind one branch.
- **An exported channel.** `Session.CloseChan() <-chan struct{}` keeps
  its signature with `shutdownCh.Raw()`; simulated code gets the
  `dst.Chan` from an unexported method.

yamux's own test suite passes unchanged on the real World.

## 4. The simulation test

A `server` host accepts connections and echoes every stream; the
test host's client opens 8 streams of random sizes (a quarter of
them past the 256KB receive window), each writing a self-identifying
payload (`check.Value`), half-closing, and reading the echo back
within a deadline. Two checks, each named for what it guarantees:

- `every echo is exact`: no stream that completed came back different.
- `with no faults, every stream completes` (fault-free seeds only).

`h.Expect` makes sure some stream past the window is echoed. 50 seeds
with network faults (resets, latency spikes) take under a second.

The checks are shown to catch their bugs with `dsttest.Plants` (`go
test -tags dstbugs`), each plant a `dstbugs.Bug` switch in yamux:

| Plant | Caught by | Seeds failing |
|---|---|---|
| `frame-copied-twice`: a frame's first byte is buffered twice | every echo is exact | 48 of 50 |
| `window-update-never-sent`: updates without flags are dropped, so a stream past the window stalls | with no faults, every stream completes | 46 of 50 |

The client bounds each stream with a deadline (5s, inside the 10s
phases), so a stall is a failed stream the named check counts. Without
it the stall is the runner's "workload goroutines too slow", which a
plant names as `dsttest.WorkloadFinishes`.

## 5. What it found

The first sweep failed, with nothing planted: seed 31 read 262144 of a
stream's 409041 bytes, then `io.EOF`. A connection reset killed the
session, and yamux force-closes a dead session's streams as if they had
ended, so `Read` returns `io.EOF`: a reader takes a cut-short stream
for a whole one (6 of 100 seeds). The harness treats a stream whose
session died as failed, as an application must; a candidate fix behind
`dstbugs.Fix("reset-is-not-eof")` (such streams read
`ErrConnectionReset`) passes the same sweep without that workaround. A
draft report is kept with the adoption, not filed.

### The finding, as a record

| Field | |
|---|---|
| **Bug** | A connection reset force-closes the session's streams as if they had ended: `Read` returns `io.EOF`, so a reader takes a cut-short stream for a whole one |
| **Invariant** | `every echo is exact`: a stream that ends delivered every byte written to it |
| **Faults and plants** | the network's faults (connection resets, latency spikes); plants `frame-copied-twice` and `window-update-never-sent` show the two checks catch their bugs |
| **Seeds to catch** | 6 of 100 seeds |
| **Upstream status** | not reported (a draft is kept with the adoption) |
| **Fix** | candidate: `dstbugs.Fix("reset-is-not-eof")`, such streams read `ErrConnectionReset`; passes the same sweep |

## 6. What a newcomer needed, and the docs now say

Each was missing when this started; each is now in the docs or the
tool:

- An install line and dstmigrate on the README's first screen; an
  up-to-date substitution table.
- The library pattern: a World field in the options a library already
  takes, nil meaning the World the code runs on (`dst.Or`) ([Migrating](/guides/migrating#if-you-re-a-library)), and
  `-world-field` to write it.
- dstmigrate's flags: `-tests`, `-test-world`, `-real-fs`, `-gosched`,
  `-world-param`, `-world-field`.
- A function given a `-world` type takes its World (the tool did, after
  this adoption); a one-case select with a default needs no World.
- Pooled World-bound values in a `dst.Pool`, and `Chan.Raw` for an
  exported channel ([Migrating](/guides/migrating#step-3-find-what-escaped)).
- A plant whose bug is a stall names the runner's liveness check,
  `dsttest.WorkloadFinishes`.
