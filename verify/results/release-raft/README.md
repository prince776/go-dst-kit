# Memory release on raft (phase-3 sweep, fix on): kit main 724f341 vs perf-step-2 de85d90

Adopter: hashicorp/raft fork 718a4a4, mechanically ported to the v0.3.0 API in a scratch copy
(faults.PowerLossEffects, Host.PowerOff/PowerOn, FaultSettings(...).Rate, FaultOn; phase-4 exploration
files left out). Test: TestDSTPhase3Sweep, VERIFY_CELL=none (every fix). "hook" = de85d90 plus a
10-line Harness.OnRelease in the test that empties the transport's pooled connections in place.

| | main 724f341 | perf-step-2 de85d90 | + OnRelease hook |
|---|---|---|---|
| retained heap per seed, sampled (retain.sh, 40 to 160 seeds, GOMAXPROCS=1, in-process) | 11.7 MB (670 to 2110 MB) | 11.5 MB (653 to 2060 MB) | 8.4 MB (463 to 1490 MB) |
| HeapInuse per seed, after GC (zz_count_test.go) | 15.3 MB | 14.7 MB | 11.3 MB |
| stranded goroutines per seed | 98 | 98 | 98 |
| their stacks per seed | 0.63 MB | 0.63 MB | 0.63 MB |
| 300 seeds, workers, default flags: wall | 8.3 s (7.7) | 8.3 s (8.6) | 8.6 s (8.5) |
| peak RSS summed over parent and workers | 2463 MB (2603) | 2544 MB (2574) | 2610 MB (2482) |

Loads (1-minute) were 7 to 19 throughout (other agents' jobs); timings are noisy. No worker-budget replacement is reported in the output.

Top owners at 160 seeds (main and perf-step-2 alike): bufio.NewReaderSize 1049 MB (raft NetworkTransport.handleConn,
256 KB receive buffer per accepted connection, held in a stranded goroutine's frame), bufio.NewWriterSize 865 MB
(NetworkTransport.getConn, 256 KB send buffer per pooled connection), kit channels about 85 MB, the rest under 1% each.
perf-step-2 removes the kit's own shares (sched.spawn 24 MB, simdisk contents 24 MB) but those are about 2% here.
The hook frees the pooled send buffers (865 to 300 MB); the receive buffers sit in stranded handleConn frames, out of reach of any hook.
