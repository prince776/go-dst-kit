# Worked example: hashicorp/yamux

yamux multiplexes streams over one connection, with flow-control
windows, keepalives, and goroutines and channels throughout. A newcomer
adopted it from these docs alone, on a local branch.

## 1. Prepare (by hand, before the tool)

- `go.mod`: Go 1.25 and a require of go-dst-kit.
- `//dst:simulated` in one file, marking the package for dstlint.
- A `world *dst.World` field on `Session`; `Config.World` comes from the
  tool. The public API is unchanged: `Server(conn, config)` and
  `Client(conn, config)` keep their signatures, and a nil
  `Config.World` is the real World.

## 2. Migrate

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest -tests \
  -test-world 'realworld.Default()' \
  -world-field 'Config.World' \
  -world 'Session=$.world,Stream=$.session.world' .
```

Across 7 files:

- every `go`, channel, `select`, timer, `sync` primitive and clock read
  moved to the World;
- `newSession` starts with `w := config.World` (real when nil) and sets
  `world: w`;
- `newStream` takes `session.world`;
- the notify helpers' one-case `select` with a `default` became
  `ch.TrySend(v)`, which needs no World.

## 3. The two hand edits left

- **A pool of timers.** `timerPool` pools stopped timers package-wide. A
  simulated `dst.Pool` keeps nothing (Get calls New), so only New's
  World was wrong. `Session.writeTimer()` makes the timer in the
  session's World when simulated and uses the pool otherwise (New uses
  `realworld.Default()`). Production keeps its pooling, behind one
  branch.
- **An exported channel.** `Session.CloseChan()` keeps its
  `<-chan struct{}` signature via `shutdownCh.Raw()`; simulated code
  gets the `dst.Chan` from an unexported method.

yamux's own tests pass unchanged on the real World.

## 4. The simulation test

A `server` host echoes every stream. The test host's client opens 8
streams of random sizes, a quarter past the 256KB receive window. Each
writes a self-identifying payload (`check.Value`), half-closes, and
reads the echo within a deadline. Two checks:

- `every echo is exact`: no completed stream came back different.
- `with no faults, every stream completes` (fault-free seeds only).

`h.Sometimes` requires some stream past the window to be echoed. 50 seeds
with resets and latency spikes take under a second.

The plants (`dsttest.Plants`, `go test -tags dstbugs`) are `dstbugs.Bug`
switches in yamux:

| Plant | Caught by | Seeds failing |
|---|---|---|
| `frame-copied-twice`: a frame's first byte is buffered twice | every echo is exact | 48 of 50 |
| `window-update-never-sent`: updates without flags are dropped, so a stream past the window stalls | with no faults, every stream completes | 46 of 50 |

The 5s stream deadline (inside the 10s phases) makes a stall a failed
stream for the named check. Without it, a stall is the runner's
"workload goroutines too slow" (`dsttest.WorkloadFinishes`).

## 5. What it found

The first sweep failed with nothing planted: seed 31 read 262144 of a
stream's 409041 bytes, then `io.EOF`. A connection reset kills the
session, and yamux force-closes its streams as if they had ended, so a
reader takes a cut-short stream for a whole one (6 of 100 seeds).

The harness counts a stream whose session died as failed, as an
application must; the candidate fix below passes without that
workaround.

### The finding, as a record

| Field | |
|---|---|
| **Bug** | A connection reset force-closes the session's streams as if they had ended: `Read` returns `io.EOF`, so a reader takes a cut-short stream for a whole one |
| **Invariant** | `every echo is exact`: a stream that ends delivered every byte written to it |
| **Faults and plants** | network faults (connection resets, latency spikes); plants `frame-copied-twice` and `window-update-never-sent` show the two checks catch their bugs |
| **Seeds to catch** | 6 of 100 seeds |
| **Upstream status** | not reported (a draft is kept with the adoption) |
| **Fix** | candidate: `dstbugs.Fix("reset-is-not-eof")`, such streams read `ErrConnectionReset`; passes the same sweep |

## 6. What a newcomer needed, and the docs now say

- An install line and dstmigrate on the README's first screen; a
  current substitution table.
- The library pattern: a World field in the options a library already
  takes, nil meaning the World the code runs on (`dst.Or`), written by
  `-world-field` ([Migrating](/guides/migrating#if-you-re-a-library)).
- dstmigrate's flags: `-tests`, `-test-world`, `-real-fs`, `-gosched`,
  `-world-param`, `-world-field`.
- A function given a `-world` type takes its World (added after this
  adoption); a one-case select with a default needs no World.
- `dst.Pool` for pooled World-bound values; `Chan.Raw` for an exported
  channel ([Migrating](/guides/migrating#step-3-find-and-fix-what-escaped)).
- A stall plant names the liveness check `dsttest.WorkloadFinishes`.
