# Flags and options

## Test flags

Any test that calls `dsttest.Run` accepts these, after the package on the
`go test` command line.

| Flag | Default | Does |
|---|---|---|
| `-dst.seeds=N` | `Options.Seeds` | number of seeds to sweep |
| `-dst.first=N` or `random` | `Options.FirstSeed` | first seed; `random` picks one and prints it |
| `-dst.seed=N` | | run only this seed |
| `-dst.path=P` | | run only this path (a seed with forks or drops, as failures print it) |
| `-dst.v` | off | print the event log (with `-dst.seed` or `-dst.path`) |
| `-dst.keepgoing` | off | sweep every seed, listing every failure (`Options.KeepGoing`) |
| `-dst.parallel=N` | GOMAXPROCS | seeds run at once |
| `-dst.explore=N` | 0 | run N guided runs instead of a sweep (`Options.Explore`) |
| `-dst.explore.by=K` | all | what guided runs steer by (`Options.ExploreBy`) |
| `-dst.save` | off | save failing paths to the corpus (`testdata/dst`), refreshing drifted entries |
| `-dst.corpus` | on | replay the corpus before sweeping |
| `-dst.xprocess` | on | rerun a seed in a fresh process and check it replays the same |
| `-dst.json=FILE` | | append one JSON line per run (for dstbench) |

`-short` lowers the default seed count to 10.

## Options

```go
dsttest.Options{
	Seeds:             100,              // seeds to run (10 with -short)
	FirstSeed:         1,
	Faults:            dsttest.AllFaults, // fault classes; default none
	FaultPhase:        10 * time.Second, // simulated time with faults
	RecoveryPhase:     10 * time.Second, // then without
	MaxSteps:          10_000_000,       // per run
	DeterminismChecks: 5,                // first seeds run twice; -1 for none
	Parallel:          0,                // default GOMAXPROCS
	KeepGoing:         false,            // report every failing seed
	Clock:             dsttest.ClockOptions{},       // machine clock offsets and drift
	Points:            map[string]dsttest.Point{},   // fault-point overrides by name prefix
	Features:          map[string]bool{},            // pin workload features; "*" for all
	Explore:           0,                // guided runs instead of a sweep
	// ExploreFresh, ExploreBudget, ExploreRootBudget, ExploreStrike,
	// ExploreBatch, ExploreBy: see Finding rare bugs
}
```

The guided-exploration options are described in [Finding rare
bugs](/guides/guided-exploration#the-knobs), and the algorithm they tune
in [How guided exploration works](/internals/explorer).

## Fault classes

| `Faults` field | In `AllFaults` | What |
|---|---|---|
| `Crash` | yes | power loss: machines crash and restart; unsynced data may be lost |
| `Disk` | yes | torn writes, holes, power loss inside I/O calls |
| `DiskErrors` | yes | full disks, failed fsyncs that lose data, EIO on reads, writes and directory operations |
| `Partition` | yes | network partitions, symmetric or one way |
| `Network` | yes | connection resets, latency spikes, datagram loss and duplication |
| `Pause` | yes | machines stop and resume (GC pauses, VM stalls) |
| `Points` | yes | fault points and `Buggify` fire |
| `Services` | yes | whole faked services go down for a while |
| `Gray` | yes | slow and lossy links, slow machines, stalling disks, UDP blocked |
| `Kill` | no | process kills that keep the page cache |
| `MassRestart` | no | most machines down at once |
| `Loss` | no | machines lost for good (see `Harness.OnLoss`) |
| `Corrupt` | no | silent bit flips and misdirected writes |

What each does exactly is in [the fault model](/reference/fault-model).
