# Limits

What the library can't do, or doesn't do yet. Knowing these keeps a
passing sweep from meaning more than it does.

## Only what goes through the World is simulated

A dependency that starts its own goroutines, sleeps or does I/O escapes
the simulation. The library notices some escapes for you. The watchdog
flags a goroutine blocked outside the World. The determinism check flags
runs that differ. `dstlint` flags escapes in your own code. A library you
call needs an adapter like `dsthttp`, or a fake.

## Map iteration order

Go randomizes it per process, and the simulation can't control it. If
the order decides behaviour, the determinism check reports the seed, and
the fix is to sort the keys.

## Atomics and data races

The scheduler switches goroutines only at World operations. Code that
synchronizes through `sync/atomic` (lock-free queues, published flags)
gets no interleavings between its atomic operations, and data races
aren't explored at all. Run `-race` for races. Typed World atomics, each
operation a scheduling point, are planned.

## Exploration is random, not exhaustive

A sweep samples histories; it doesn't enumerate them. Rare interleavings
need many seeds, so run a long sweep nightly. Guided exploration reaches
rare states sooner, but it's still sampling.

## Replay needs the same code

A seed replays exactly with the same code (your code and the library
version) and, for now, on the same CPU architecture: floating-point
arithmetic the compiler fuses on arm64 but not on amd64 can make a seed
run differently on a Mac and on Linux CI. Failures stay real failures;
their seed numbers just stop pointing at them. That's why a fixed bug
deserves its own small test.

## Not modelled yet

- **Wall-clock jumps.** An NTP step or a VM restored from a snapshot moves
  the wall clock while the monotonic clock goes on. Machines have clock
  offsets and drift, but no jumps.
- **Bandwidth limits.** Links have latency and loss, not throughput caps.
- **A failed fsync's pages being evicted.** After a failed fsync, reads
  still return the written data until a crash.

## Overhead in production

Each primitive is its standard counterpart behind one inlined branch,
allocating what the standard library does. Uncontended `Mutex`,
`RWMutex`, `WaitGroup` and `Once` are within noise of `sync`'s, and a
channel round trip costs about 295ns against 266ns raw. The measured
exceptions:

- a `Timer` or `Ticker` is one small allocation more;
- `Cond.Signal` is one call frame more (about 2ns);
- `dst.Select` uses reflection (about 250ns against 54ns native). Use
  `dst.Select2` or `dst.Select3` (about 61ns) on hot paths.
