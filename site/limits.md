# Limits

What a passing sweep doesn't tell you.

## Only what goes through the World is simulated

A dependency that starts its own goroutines, sleeps or does I/O escapes
the simulation and needs an adapter like `dsthttp`, or a fake
([Escapes](/guides/escapes)). Many escapes are caught, not all:

- a goroutine blocked outside the World is reported (a failure with
  `-dst.strict`);
- a goroutine started outside the World waiting on a simulated context,
  or a file or socket used after its process died, fails the run;
- runs that differ fail the determinism check;
- `dstlint` flags escapes in your own code.

## Map iteration order

Go randomizes it per process, beyond the simulation's control. If it
decides behaviour, the determinism check reports the seed. Sort the keys.

## Atomics and data races

Goroutines switch only at World operations, including dst's typed
atomics (`dst.Int64`, `dst.Pointer[T]`, ...), so lock-free code using
them is explored. Plain `sync/atomic` and memory accesses are not. A loop
spinning on a `sync/atomic` must call `w.Yield()`, or the goroutine it
waits for never runs.

`-race` can't see races between simulated goroutines, since each
hand-off orders one before the next. It still catches a simulated
goroutine racing a raw one, failing that seed. For the rest, run the
ordinary tests under `-race`.

## Exploration is random, not exhaustive

A sweep samples schedules and fault timings, so a pass is evidence, not
proof. Rare interleavings need many seeds: run a long sweep nightly.
Guided exploration gets there sooner, but still samples.

## Replay needs the same code, kit, Go and architecture

A seed replays exactly only with the same code, go-dst-kit version, Go
release and CPU architecture (arm64 fuses floating-point operations that
amd64 doesn't, so a Mac and Linux CI can disagree). Otherwise the bug
stays real but its seed stops finding it, so give a fixed bug its own
small test. The corpus flags entries that drift after a Go or kit
upgrade ([Compatibility](/reference/compatibility)).

## Goroutine identity reads the runtime's internals

The kit reads the g pointer in assembly on amd64 and arm64 (two
instructions), and elsewhere parses `runtime.Stack`'s first line (about
2µs, under the runtime's print lock). A Go release could break either;
CI tests both on Go 1.25 and the latest stable (`internal/goid`) before
the kit claims support.

## Not modelled yet

- **Bandwidth limits.** Links have latency and loss, not throughput caps.
- **A failed fsync's pages being evicted.** After a failed fsync, reads
  still return the written data until a crash.

## Overhead in production

Each primitive is the standard one behind an inlined branch, with the
same allocations. Uncontended `Mutex`, `RWMutex`, `WaitGroup` and `Once`
are within noise of `sync`; a channel round trip is about 268ns against
247ns. The exceptions:

- a `Timer` or `Ticker` is one small allocation more;
- `Cond.Signal` and `dst.Call` are one call frame more (about 1.3ns);
- `dst.Select` uses reflection (about 290ns against 53ns native); use
  `dst.Select2` or `dst.Select3` (about 61ns) on hot paths.

Details are in [Performance](/reference/performance).
