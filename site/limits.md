# Limits

What the library can't do, or doesn't do yet. Knowing these keeps a
passing sweep from meaning more than it does.

## Only what goes through the World is simulated

A dependency that starts its own goroutines, sleeps or does I/O escapes
the simulation. The library notices many escapes, not all of them. A
goroutine blocked outside the World is reported, and fails the run with
`-dst.strict`. A goroutine started outside the World that waits on a
simulated context, and a file or socket used after its process died,
fail the run. Runs that differ fail the determinism check, and
`dstlint` flags escapes in your own code. A library
you call needs an adapter like `dsthttp`, or a fake. See
[Escapes](/guides/escapes).

## Map iteration order

Go randomizes it per process, and the simulation can't control it. If
the order decides behaviour, the determinism check reports the seed, and
the fix is to sort the keys.

## Atomics and data races

The scheduler switches goroutines only at World operations. dst's typed
atomics (`dst.Int64`, `dst.Pointer[T]`, ...) are World operations, so
lock-free code written with them gets its interleavings explored. Plain
`sync/atomic` and plain memory accesses between World operations are
not interleaved, and a loop that spins on a `sync/atomic` must call
`w.Yield()`, or the goroutine it waits for never runs.

Data races between simulated goroutines are invisible to `-race`: only
one runs at a time, and each hand-off orders it before the next. The
race detector still catches a simulated goroutine racing a raw one, and
fails that seed. For the rest, run the code's ordinary tests, in the
real World, under `-race`.

## Exploration is random, not exhaustive

A sweep samples histories; it doesn't enumerate them. It explores many
schedules and fault timings, never all of them, so a pass is evidence,
not proof. Rare interleavings need many seeds, so run a long sweep
nightly. Guided exploration reaches rare states sooner, but it's still
sampling.

## Replay needs the same code, kit, Go and architecture

A seed replays exactly with the same code, the same go-dst-kit version,
the same Go release and the same CPU architecture. Floating-point
arithmetic the compiler fuses on arm64 but not on amd64 can make a seed
run differently on a Mac and on Linux CI. Failures stay real failures;
their seed numbers just stop pointing at them. That's why a fixed bug
deserves its own small test. The corpus records the Go release and kit
version of each saved failure, and says so when a replay drifts after an
upgrade ([Compatibility](/reference/compatibility)).

## Goroutine identity reads the runtime's internals

To tell goroutines apart, the kit reads a goroutine's g pointer with two
instructions of assembly on amd64 and arm64, and parses `runtime.Stack`'s
first line elsewhere (about 2µs, under the runtime's print lock). A Go
release that changes either would break the simulation's identity
checks. Both paths are tested in CI on Go 1.25 and the latest stable
(`internal/goid`), so that would show before the kit claims support for
the release.

## Not modelled yet

- **Bandwidth limits.** Links have latency and loss, not throughput caps.
- **A failed fsync's pages being evicted.** After a failed fsync, reads
  still return the written data until a crash.

## Overhead in production

Each primitive is its standard counterpart behind one inlined branch,
allocating what the standard library does. Uncontended `Mutex`,
`RWMutex`, `WaitGroup` and `Once` are within noise of `sync`'s, and a
channel round trip costs about 268ns against 247ns raw. The measured
exceptions:

- a `Timer` or `Ticker` is one small allocation more;
- `Cond.Signal` and `dst.Call` are one call frame more (about 1.3ns);
- `dst.Select` uses reflection (about 290ns against 53ns native). Use
  `dst.Select2` or `dst.Select3` (about 61ns) on hot paths.

Every number, with the machine and Go release it was measured on, is in
[Performance](/reference/performance).
