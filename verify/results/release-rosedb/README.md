# Memory release on rosedb (TestDSTCrashesFixed, every fix): kit main 724f341 vs ea70936 (perf-step-2 merged)

rosedb dst f4e98d1 with the v0.3.0 renames (scratch copy, nothing pushed). retain15.sh: in-process, GOMAXPROCS=1,
heap profiles (inuse, sampled) at 15 and 45 seeds. Load (1-min) 7.3 before main's run, 4.4 before ea70936's.

| | 724f341 | ea70936 |
|---|---|---|
| retained heap per seed | 28.6 MB (498 MB at 15, 1357 MB at 45) | 1.8 MB (33 MB at 15, 87 MB at 45) |

Top owners at 45 seeds. 724f341: simdisk.writeAt 696 MB + slices.Clone in simdisk resetLive/Crash 563 MB (disk contents,
kit-owned, 93%), wal.openSegmentFile 55 MB. ea70936: wal.openSegmentFile 54 MB (rosedb's WAL segment buffers held by
stranded goroutines), rosedb's test model about 20 MB, the rest small; no simdisk share left.
