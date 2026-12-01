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

<<< @/snippets/reference/reference_test.go#options

The guided-exploration options are described in [Finding rare
bugs](/guides/guided-exploration#the-knobs), and the algorithm they tune
in [How guided exploration works](/internals/explorer).

## Faults

`Options.Faults` is a `fault.Mix`: `fault.Enable(names...)`, where a
name also enables its family (`disk.errors` is every `disk.errors.*`).

| Name | In `AllFaults` | What |
|---|---|---|
| `host.power-loss` | yes | hosts lose power and restart; unsynced data may be lost |
| `disk.torn`, `disk.holes`, `disk.power-loss-in-io`, `disk.dirs-unordered` (`faults.Disk`) | yes | what a power loss does to a disk |
| `disk.errors.*`, `disk.full` | yes | failed fsyncs that lose data, EIO, full disks |
| `link.cut` | yes | network partitions (one way in half the runs) |
| `link.cut-one-way` | no | only one-way cuts |
| `link.reset`, `link.udp-loss`, `link.udp-dup`, `link.latency-spike` (`faults.Network`) | yes | the network's own faults |
| `host.pause` | yes | hosts stop and resume (GC pauses, VM stalls) |
| `process.pause` | no | one process stops and resumes |
| `points` | yes | fault points fail or slow down |
| `points.latency` | no | fault points only slow down, for a test without `points` (so crashes land mid-request) |
| `service.outage` | yes | a service host goes down for a while |
| `link.slow`, `link.lossy`, `link.heal-reset`, `link.udp-block`, `host.slow`, `disk.slow`, `disk.stall` (`faults.Gray`) | yes | gray failure |
| `process.kill`, `host.crash` | no | process kills that keep the page cache; kills and power loss on one schedule |
| `process.terminate` | no | SIGTERM, a grace period, then a kill |
| `host.mass-restart` | no | most hosts down at once |
| `host.lose` | no | hosts lost for good (see `Harness.OnLoss`) |
| `disk.corrupt` | no | silent bit flips and misdirected writes |
| `clock.step`, `clock.boot-step` | no | the wall clock steps, while running or at boot |

What each does exactly is in [the fault model](/reference/fault-model).
