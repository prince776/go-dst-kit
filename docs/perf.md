# Performance

Two questions: what does production pay for running on a World (the real
World against the standard library), and how fast does a simulation run.

Every number here was measured on **an Apple M1 (darwin/arm64), Go
1.25.0, at commit d701da2**, with `GOMAXPROCS=4`. Rerun them with:

```sh
scripts/perf.sh -ref <older tag or commit>   # needs benchstat on PATH or $BENCHSTAT
```

Each op runs with `-cpu 1`, so its ns/op is the CPU it takes; 10 runs
per benchmark, compared by benchstat (median, 95% interval, p from a
Mann-Whitney U test). Each tier (std, real World, simulation) runs in a
process of its own, and with `-ref` the two builds alternate run by run.

## Production: the real World against std

`Raw` is the standard library, `Real` the same operation through a real
World (`dst/bench_compare_test.go`, `dst/bench_test.go`,
`dst/zz_bench_signal_test.go`).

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

The exceptions, each measured:

- **A `Timer` is one small allocation more** (the World's timer wraps
  `time.Timer`), about 20ns.
- **`os.Open` under a root directory is one allocation more**: the
  benchmark's real World has `realworld.Options{Dir: ...}`, whose files
  wrap the `*os.File` so `Name` is the name they were opened with. With
  no `Dir`, Open returns the `*os.File` itself. Under 0.5% of an open.
- **`Cond.Signal` and `dst.Call` are one call frame more**, about 1.3ns.
- **`dst.Select` uses reflection.** On a hot path use `dst.Select2` or
  `dst.Select3` (about 61ns), or `Chan.Raw` with a native `select`.

## The gate: production didn't get slower

`scripts/perf.sh -ref OLD` compares the real World at `OLD` with the
working tree and fails if any op is more than 5% slower at p<0.05, or
allocates more. Against `snapshot/pre-redesign-2026-11-30` (before the
components and faults redesign) at d701da2: **passes**. Every op is
within noise of the snapshot's.

Two things this gate caught while it was being built:

- **`Once.Do` had stopped inlining**: 0.53ns → 2.12ns. A nil check added
  in the redesign pushed it over the compiler's inlining budget. The
  check now runs only when the function would run, as `sync.Once`'s
  panic does.
- **A benchmark order effect.** Once `signal.NotifyContext` has run in a
  process, later ops measure slower (`Select` 285ns → 360ns), so its
  benchmarks are in a file Go runs last. Running the Sim benchmarks
  first in the same process had the same effect, so each tier runs in
  its own process.

## Simulation speed

Per operation, simulated (`Sim` benchmarks, one simulated host):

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

The simulated disk and network are faster than the real ones (no
system calls). Goroutines and channels are slower: each operation is a
scheduling decision, recorded in the run's trace.

Whole tests, 20 seeds from seed 1, one at a time (`-dst.seeds=20
-dst.parallel=1`), CPU time from `/usr/bin/time` (user+sys), same machine
and commit:

| Test | Steps | Simulated | CPU | Steps per CPU-second |
|---|---|---|---|---|
| hashicorp/raft `TestDSTEverything` (5 nodes, every fault) | 2,975,995 | 4m44s | 8.81s | 338,000 |
| cockroachdb/pebble `TestDSTW1` (`-tags dstbugs`) | 430,993 | 7m20s | 3.01s | 143,000 |
| hashicorp/memberlist `TestDSTSmoke` (`-tags dstbugs`) | 9,643,599 | 23m20s | 49.1s | 197,000 |

A step is one scheduling decision. What a step costs depends on the code
between decisions: pebble does more work per step (compactions, block
encoding) and takes fewer of them. Seeds run in parallel by default
(`-dst.parallel`, GOMAXPROCS), so the wall time of a sweep is about the
CPU time divided by the cores.
