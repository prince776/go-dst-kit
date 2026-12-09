# Performance

This page measures what production code pays for using a World, and how
fast a simulation runs.

Measured at the v0.3.0 release candidate (commit 9293b70) on **Linux,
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
| Uncontended `Mutex` | 15.2ns | 16.1ns (+5.8%) | 0 → 0 |
| Contended `Mutex` | 19.4ns | 19.3ns (~) | 0 → 0 |
| `RWMutex` read | 14.9ns | 15.4ns (+4.0%) | 0 → 0 |
| `WaitGroup` Add/Done/Wait | 20.6ns | 25.6ns (+24%) | 0 → 0 |
| `Once.Do` (done) | 0.62ns | 0.62ns (~) | 0 → 0 |
| `Cond.Signal` | 2.8ns | 4.2ns (+1.4ns: one call frame) | 0 → 0 |
| Spawn a goroutine | 437ns | 449ns (+2.7%) | 1 → 1 |
| Channel round trip | 449ns | 469ns (+4.7%) | 0 → 0 |
| `context.WithTimeout` + cancel | 544ns | 543ns (~) | 4 → 4 |
| `time.Timer` arm + stop | 224ns | 254ns (+14%) | 3 → 4 |
| `rand` Uint64 | 5.6ns | 7.1ns (+1.4ns) | 0 → 0 |
| `dst.Call` around an op (raw: a direct call) | 1.4ns | 3.1ns (+1.7ns) | 0 → 0 |
| `signal.NotifyContext` + stop | 18.5µs | 19.2µs (~) | 9 → 9 |
| File read | 775ns | 767ns (-1.0%) | 0 → 0 |
| `os.Open` + close | 2.31µs | 2.18µs (-5.7%) | 4 → 3 |
| `os.Open` + close (under a root `Dir`) | | 2.38µs | 5 |
| `fsync` | 3.58ms | 3.44ms (~) | 0 → 0 |
| TCP round trip | 5.67µs | 5.68µs (~) | 0 → 0 |
| HTTP request | 19.6µs | 19.6µs (~) | 65 → 65 |
| `dst.Select` (reflection) vs native `select` | 68ns | 420ns | 0 → 8 |
| `dst.Select2` | 68ns | 78ns | 0 → 0 |

(~): no difference at p<0.05. The geomean over all operations is +21%,
dominated by `Select` and the atomics below; an operation's cost in a
real program is the line that matters.

The atomics (`Int32`, `Int64`, `Uint32`, `Uint64`, `Uintptr`, `Bool`,
`Pointer`, `Value`) cost the same as `sync/atomic`, within noise, for
`Add` and `Store`. A `Load` that std inlines to 0.3ns costs 0.6ns, and a
`CompareAndSwap` costs about 2 to 4ns more (8ns against 6ns for the
integers; 11.7ns against 8.1ns for `Pointer`). None allocates.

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
  `dst.Select3` (about 78ns), or `Chan.Raw` with a native `select`.

## The gate: production didn't get slower

`tools/perf.sh -ref OLD` fails if any real-World operation is more than
5% slower than at `OLD` (p<0.05), or allocates more. Run against the
last pre-release tag (v0.2.0) as the baseline, it **passes**: the
geomean over the operations is -3.85%, `Open` allocates two fewer
times, and every other operation is within 5%. From the next release the
baseline is the previous release.

## Simulation speed

Per operation (`Sim` benchmarks, one simulated host):

| Operation | ns/op | Allocations |
|---|---|---|
| Spawn a goroutine | 3.20µs | 6 |
| Contended `Mutex` (a scheduling point) | 794ns | 0 |
| A real `Mutex` beside a simulation | 32.4ns | 0 |
| Channel round trip | 5.57µs | 8 |
| `dst.Select2` | 2.75µs | 4 |
| Make a channel | 907ns | 2 |
| `Sleep` (virtual time) | 902ns | 1 |
| `context.WithTimeout` + cancel | 619ns | 7 |
| Timer arm + stop | 300ns | 3 |
| `Now` | 11.1ns | 0 |
| Atomic `Int64` operation | 44.8ns | 0 |
| File read | 3.68µs | 2 |
| Open + close | 1.45µs | 4 |
| `fsync` | 3.18µs | 4 |
| TCP round trip | 6.96µs | 35 |
| HTTP request | 67.5µs | 261 |
| `rand` Uint64 | 5.9ns | 0 |

The simulation does not make system calls, so `fsync` costs 3µs where a
real one costs milliseconds, and a TCP round trip is within 25% of a
loopback one. Everything that is a scheduling decision, goroutines,
channels, locks that wait, is an order of magnitude slower than the
real one, because each operation is traced.

A whole sweep's cost scales with its steps: a step is one scheduling
decision, and its cost is the system code that runs between two
decisions. A storage engine doing compactions and block encoding runs
fewer steps per second than a gossip library. Seeds run in parallel by
default (`-dst.parallel`: GOMAXPROCS, fewer where a quarter of memory
holds fewer 512 MiB workers), so a sweep's wall time is about CPU time
over workers.
