# Performance

This page measures what production code pays for using a World, and how
fast a simulation runs.

Measured at the v0.4.0 release candidate (commit e6b291d4) on **Linux,
an Intel Xeon Platinum 8488C (AWS c7i.4xlarge), Go 1.27.4**. To rerun:

```sh
tools/perf.sh -ref <previous tag>   # needs benchstat on PATH or $BENCHSTAT
```

Ops run with `-cpu 1` (ns/op is CPU cost), 10 times each, compared by
benchstat (median, 95% interval, Mann-Whitney U). Each tier (std, real
World, simulation) gets its own process; `-ref` alternates the builds
run by run.

## Production: the real World against std

The `Raw` and `Real` benchmarks in `dst/bench_compare_test.go`,
`dst/bench_test.go` and `dst/zz_bench_signal_test.go`.

| Operation | std | real World | Allocations (std → real) |
|---|---|---|---|
| Uncontended `Mutex` | 13.7ns | 14.3ns (+3.9%) | 0 → 0 |
| Contended `Mutex` | 18.3ns | 18.3ns (~) | 0 → 0 |
| `RWMutex` read | 13.3ns | 13.9ns (+3.9%) | 0 → 0 |
| `WaitGroup` Add/Done/Wait | 18.7ns | 23.1ns (+23%) | 0 → 0 |
| `Once.Do` (done) | 0.28ns | 0.28ns (~) | 0 → 0 |
| `Cond.Signal` | 2.1ns | 3.5ns (+1.4ns: one call frame) | 0 → 0 |
| Spawn a goroutine | 403ns | 415ns (+3.1%) | 1 → 1 |
| Channel round trip | 398ns | 421ns (+6.0%) | 0 → 0 |
| `context.WithTimeout` + cancel | 488ns | 490ns (~) | 4 → 4 |
| `time.Timer` arm + stop | 205ns | 233ns (+14%) | 3 → 4 |
| `rand` Uint64 | 5.1ns | 6.3ns (+1.3ns) | 0 → 0 |
| `dst.Call` around an op (raw: a direct call) | 1.2ns | 2.5ns (+1.3ns) | 0 → 0 |
| `signal.NotifyContext` + stop | 18.2µs | 17.4µs (~) | 9 → 9 |
| File read | 544ns | 541ns (~) | 0 → 0 |
| `os.Open` + close | 2.15µs | 2.05µs (-5.0%) | 4 → 3 |
| `os.Open` + close (under a root `Dir`) | | 2.23µs | 5 |
| `fsync` (on tmpfs) | 423ns | 426ns (+0.7%) | 0 → 0 |
| TCP round trip | 4.73µs | 4.74µs (~) | 0 → 0 |
| HTTP request | 17.7µs | 17.7µs (~) | 65 → 65 |
| `dst.Select` (reflection) vs native `select` | 62ns | 380ns | 0 → 8 |
| `dst.Select2` | 62ns | 70ns | 0 → 0 |

(~): no difference at p<0.05. The geomean over all operations is +24%,
dominated by `Select` and the atomics below; an operation's cost in a
real program is the line that matters.

The atomics (`Int32`, `Int64`, `Uint32`, `Uint64`, `Uintptr`, `Bool`,
`Pointer`, `Value`) cost the same as `sync/atomic`, within noise, for
`Add` and `Store`. A `Pointer`'s `Load` that std inlines to 0.3ns costs
0.6ns, and a `CompareAndSwap` costs about 2 to 3ns more (7.3ns against
5.3ns for the integers; 10.5ns against 7.3ns for `Pointer`). None allocates.

The exceptions:

- **`Timer`:** one small allocation more (it wraps `time.Timer`), about
  30ns.
- **`os.Open` under `realworld.Options{Dir: ...}`:** two allocations
  more than without `Dir` (a wrapper keeping the opened name). With no
  `Dir`, Open returns the `*os.File`.
- **`Cond.Signal`, `dst.Call` and `rand`:** one call frame more, about
  1.5ns.
- **`WaitGroup`:** about 5ns more per Add/Done/Wait round.
- **`dst.Select`** uses reflection. On a hot path use `dst.Select2` or
  `dst.Select3` (about 70ns), or `Chan.Raw` with a native `select`.

## The gate: production didn't get slower

`tools/perf.sh -ref OLD` fails if any real-World operation is more than
5% slower than at `OLD` (p<0.05), or allocates more. Run against
v0.3.0, it **passes**: no operation is more than 5% slower and none
allocates more. The baseline is always the previous release.

## Simulation speed

Per operation (`Sim` benchmarks, one simulated host):

| Operation | ns/op | Allocations |
|---|---|---|
| Spawn a goroutine | 3.01µs | 6 |
| Contended `Mutex` (a scheduling point) | 738ns | 0 |
| A real `Mutex` beside a simulation | 26.5ns | 0 |
| Channel round trip | 5.12µs | 8 |
| `dst.Select2` | 2.57µs | 4 |
| Make a channel | 869ns | 2 |
| `Sleep` (virtual time) | 861ns | 1 |
| `context.WithTimeout` + cancel | 627ns | 7 |
| Timer arm + stop | 369ns | 3 |
| `Now` | 14.2ns | 0 |
| Atomic `Int64` operation | 42.3ns | 0 |
| File read | 3.46µs | 2 |
| Open + close | 1.33µs | 4 |
| `fsync` | 2.95µs | 4 |
| TCP round trip | 6.64µs | 35 |
| HTTP request | 63.9µs | 261 |
| `rand` Uint64 | 5.3ns | 0 |

The simulation does not make system calls, so `fsync` costs 3µs where a
real one on a disk costs milliseconds, and a TCP round trip is about
40% slower than a loopback one. Everything that is a scheduling decision, goroutines,
channels, locks that wait, is an order of magnitude slower than the
real one, because each operation is traced.

A whole sweep's cost scales with its steps: a step is one scheduling
decision, and its cost is the system code that runs between two
decisions. A storage engine doing compactions and block encoding runs
fewer steps per second than a gossip library. Seeds run in parallel by
default (`-dst.parallel`: GOMAXPROCS, fewer where a quarter of memory
holds fewer 512 MiB workers), so a sweep's wall time is about CPU time
over workers.
