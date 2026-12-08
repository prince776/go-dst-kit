# Worked example: hashicorp/yamux

yamux multiplexes many streams over one connection, with flow-control
windows, keepalives, and goroutines and channels throughout. This page
follows its adoption step by step, done by someone new to the kit,
using only these docs.

## 1. Prepare (by hand, before running the tool)

- In `go.mod`: Go 1.25, and a require of go-dst-kit.
- `//dst:simulated` in one file, which marks the package for dstlint.
- A `world *dst.World` field on `Session`. `Config.World` comes from the
  tool. The public API is unchanged: `Server(conn, config)` and
  `Client(conn, config)` keep their signatures, and a nil
  `Config.World` means the real World.

## 2. Migrate

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest -tests \
  -test-world 'realworld.Default()' \
  -world-field 'Config.World' \
  -world 'Session=$.world,Stream=$.session.world' .
```

Across 7 files, the tool made these changes:

- Every `go` statement, channel, `select`, timer, `sync` primitive and
  clock read moved to the World's replacement.
- `newSession` starts with `w := dst.Or(config.World)` (the World the
  code runs on when nil) and sets `world: w`.
- `newStream` takes `session.world`.
- The notify helpers' one-case `select` with a `default` became
  `ch.TrySend(v)`, which needs no World.

## 3. The two hand edits left

- **A pool of timers.** `timerPool` pools stopped timers across the
  package. In a simulation, a `dst.Pool` keeps nothing (`Get` calls
  `New`), so only the World used by `New` was wrong.
  `Session.writeTimer()` makes the timer in the session's World when
  simulated, and uses the pool otherwise (`New` uses
  `realworld.Default()`). Production keeps its pooling, behind one
  branch.
- **An exported channel.** `Session.CloseChan()` keeps its
  `<-chan struct{}` signature by returning `shutdownCh.Raw()`. Simulated
  code gets the `dst.Chan` from an unexported method.

yamux's own tests pass unchanged on the real World.

## 4. The simulation test

A `server` host echoes every stream. On the test's host, a client opens
8 streams of random sizes, a quarter of them larger than the 256KB
receive window. Each stream writes a self-identifying payload
(`check.Value`), half-closes, and reads the echo within a deadline.
There are two checks:

- `every echo is exact`: no completed stream came back different.
- `with no faults, every stream completes`, checked on fault-free seeds
  only.

`h.Sometimes` requires that some stream larger than the window is
echoed in at least one seed. 50 seeds with resets and latency spikes
take under a second.

The planted bugs (run with `dsttest.Plants` and `go test -tags
dstbugs`) are `dstbugs.Bug` switches in yamux. Measured on upstream
hashicorp/yamux @ `98ba9c9` with go-dst-kit v0.3.0:

| Plant | Caught by | Seeds failing |
|---|---|---|
| `frame-copied-twice`: a frame's first byte is buffered twice | every echo is exact | 48 of 50 (281 of 300) |
| `window-update-never-sent`: updates without flags are dropped, so a stream past the window stalls | with no faults, every stream completes | 46 of 50 (272 of 300) |

The 5s stream deadline, inside the 10s phases, turns a stall into a
failed stream for the named check. Without it, a stall would show up as
the runner's "workload goroutines too slow" failure
(`dsttest.WorkloadFinishes`).

## 5. What it found

The first sweep failed with nothing planted: a reader took 262,144 of a
stream's 409,041 bytes, and then `io.EOF`. A connection reset kills the
session, and yamux force-closes its streams as if they had ended
normally, so a reader takes a cut-short stream for a whole one. On
v0.3.0 this happens in 5 of 100 seeds (29 of 300), first seed 4.

The harness counts a stream whose session died as failed, as an
application must. The candidate fix below passes without that
workaround.

### The finding, as a record

| Field | |
|---|---|
| **Bug** | A connection reset force-closes the session's streams as if they had ended: `Read` returns `io.EOF`, so a reader takes a cut-short stream for a whole one |
| **Invariant** | `every echo is exact`: a stream that ends delivered every byte written to it |
| **Faults and plants** | network faults (connection resets, latency spikes) — the **default** profile; yamux has no disk. The plants `frame-copied-twice` and `window-update-never-sent` show the two checks catch their bugs |
| **Seeds to catch** | 5 of 100 seeds (29 of 300) |
| **Upstream status** | not reported (a draft is kept with the adoption) |
| **Fix** | candidate: `dstbugs.Fix("reset-is-not-eof")`, under which such streams read `ErrConnectionReset`. It passes the same sweep |

## 6. What this adoption relied on

- The library pattern: a World field in the options a library already
  takes, where nil means the World the code runs on (`dst.Or`), written
  by `-world-field` ([Migrating](/guides/migrating#if-you-re-a-library)).
- dstmigrate's flags: `-tests`, `-test-world`, `-world` and
  `-world-field` ([Tools](/reference/tools#dstmigrate)).
- A function without a receiver that is given a value of a `-world`
  type takes its World from that value. A one-case `select` with a
  `default` needs no World.
- `dst.Pool` for pooled values tied to a World, and `Chan.Raw` for an
  exported channel
  ([Migrating](/guides/migrating#step-3-find-and-fix-what-escaped)).
- A planted stall names the liveness check `dsttest.WorkloadFinishes`.
