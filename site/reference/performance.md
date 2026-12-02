# Performance

What production pays for a World, and how fast a simulation runs.

Measured on **an Apple M1 (darwin/arm64), Go 1.25.0, at commit
d701da2**, with `GOMAXPROCS=4`. To rerun:

```sh
scripts/perf.sh -ref <older tag or commit>   # needs benchstat on PATH or $BENCHSTAT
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
| Uncontended `Mutex` | 13.75ns | 13.77ns (~) | 0 → 0 |
| `RWMutex` read | 14.08ns | 14.14ns (~) | 0 → 0 |
| `WaitGroup` Add/Done/Wait | 14.69ns | 15.05ns (+2.5%) | 0 → 0 |
| `Once.Do` (done) | 0.53ns | 0.53ns (+1.4%) | 0 → 0 |
| Contended `Mutex` | 15.3ns | 17.2ns (+12%, ±13% noise) | 0 → 0 |
| `Cond.Signal` | 2.24ns | 3.53ns (+1.3ns: one call frame) | 0 → 0 |
| Spawn a goroutine | 265ns | 279ns (+5.3%) | 1 → 1 |
| Channel round trip | 247ns | 268ns (+8.6%) | 0 → 0 |
| `context.WithTimeout` + cancel | 324ns | 325ns (~) | 4 → 4 |
| `time.Timer` arm + stop | 142ns | 163ns (+15%) | 3 → 4 |
| `rand` Uint64 | 4.73ns | 5.31ns (+0.6ns) | 0 → 0 |
| `dst.Call` around an op (raw: a direct call) | 0.96ns | 2.24ns (+1.3ns) | 0 → 0 |
| `signal.NotifyContext` + stop | 9.02µs | 9.06µs (~) | 9 → 9 |
| File read | 1.51µs | 1.51µs (~) | 0 → 0 |
| `os.Open` + close (under a root `Dir`) | 13.87µs | 13.92µs (~) | 4 → 5 |
| `fsync` | 2.99ms | 3.00ms (~) | 0 → 0 |
| TCP round trip | 17.3µs | 17.4µs (~) | 0 → 0 |
| HTTP request | 29.7µs | 29.8µs (~) | 63 → 63 |
| `dst.Select` (reflection) vs native `select` | 53ns | 289ns | 0 → 8 |

(~): no difference at p<0.05.

The exceptions:

- **`Timer`:** one small allocation more (it wraps `time.Timer`), about
  20ns.
- **`os.Open` under `realworld.Options{Dir: ...}`:** one allocation more
  (a wrapper keeping the opened name), under 0.5% of an open. With no
  `Dir`, Open returns the `*os.File`.
- **`Cond.Signal` and `dst.Call`:** one call frame more, about 1.3ns.
- **`dst.Select`** uses reflection. On a hot path use `dst.Select2` or
  `dst.Select3` (about 61ns), or `Chan.Raw` with a native `select`.

## The gate: production didn't get slower

`scripts/perf.sh -ref OLD` fails if any real-World op is more than 5%
slower than at `OLD` (p<0.05), or allocates more. Against
`snapshot/pre-redesign-2026-11-30` (before the components and faults
redesign), d701da2 **passes**, every op within noise.

While being built, the gate caught:

- **`Once.Do` no longer inlining** (0.53ns → 2.12ns) after a new nil
  check. The check now runs only when the function would, like
  `sync.Once`'s panic.
- **An order effect.** After `signal.NotifyContext` runs, later ops
  measure slower (`Select` 285ns → 360ns), so its benchmarks are in a
  file Go runs last. Sim benchmarks run first did the same, hence one
  process per tier.

## Simulation speed

Per operation (`Sim` benchmarks, one simulated host):

| Operation | ns/op | Allocations |
|---|---|---|
| Spawn a goroutine | 1.73µs | 6 |
| Contended `Mutex` (a scheduling point) | 420ns | 0 |
| A real `Mutex` beside a simulation | 21.9ns | 0 |
| Channel round trip | 3.0µs | 8 |
| `context.WithTimeout` + cancel | 575ns | 8 |
| Timer arm + stop | 296ns | 4 |
| File read | 1.85µs | 2 |
| Open + close | 610ns | 3 |
| `fsync` | 1.63µs | 4 |
| TCP round trip | 3.9µs | 37 |
| HTTP request | 36.7µs | 244 |
| `rand` Uint64 | 4.49ns | 0 |

The simulated disk and network beat the real ones (no system calls);
goroutines and channels are slower (each operation is a traced
scheduling decision).

Whole tests, seeds 1-20 one at a time (`-dst.seeds=20 -dst.parallel=1`),
CPU time (user+sys) from `/usr/bin/time`:

| Test | Steps | Simulated | CPU | Steps per CPU-second |
|---|---|---|---|---|
| hashicorp/raft `TestDSTEverything` (5 nodes, every fault) | 2,975,995 | 4m44s | 8.81s | 338,000 |
| cockroachdb/pebble `TestDSTW1` (`-tags dstbugs`) | 430,993 | 7m20s | 3.01s | 143,000 |
| hashicorp/memberlist `TestDSTSmoke` (`-tags dstbugs`) | 9,643,599 | 23m20s | 49.1s | 197,000 |

A step is one scheduling decision; its cost is the code between
decisions. Pebble does more per step (compactions, block encoding) and
takes fewer. Seeds run in parallel by default (`-dst.parallel`,
GOMAXPROCS), so a sweep's wall time is about CPU time over cores.
