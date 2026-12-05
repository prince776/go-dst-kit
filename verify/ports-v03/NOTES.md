# Adopter ports to go-dst-kit v0.3.0 (main 6da1e02, rechecked on 1e13d88)

Scratch worktrees only; nothing pushed to any fork. Patches in patches/ (base commit in each .base).
port-v03.pl applies the CHANGELOG's rename rows; port.sh runs it and swaps dst.Call's first two arguments.
Each simulation test ran once at -dst.seeds=5 (a Sweep/Plants keeps its own seeds), default and dstbugs builds;
failing ones were rerun alone with the adopter's every-fix list.

| adopter | base | ported | non-mechanical changes | failing at 5 seeds, and why |
|---|---|---|---|---|
| go-diskqueue | c3cc022 | yes | none | none |
| wal, wal-guided | 1963611, 1ae6017 | yes (no change needed) | none | none (no simulation tests; plain suite passes) |
| rosedb (dst) | f4e98d1 | yes | none | TestTornTailOpens (fix on: 15/100 lose every synced put, known); TestDSTCrashesFixed, TestDSTKillsFixed, TestDSTDiskErrors fail seeds 1, 2, 4 with every fix on: "D/A after a crash ... closest is state 0" (all synced data gone), the same symptom; seen on e81a77f and ea70936 too, so not new; E2 had CrashesFixed 16/100 |
| rosedb (guided) | ae3cdd6 | yes | Result.Via (unexported) dropped from the guided measurement's output; ExploreBy string to Explore.By []string | the four above, plus TestCloseDuringMerge: step limit (10M; the dst branch raised it to 40M) |
| raft | 718a4a4 | yes | Result.Via dropped (phase-4 report); TestDSTPhase4Forks skipped: it reads Result.FirstStates (unexported); ExploreBy; dsttest.Explore/shrink.Run take t | none with fixes on, run alone. In one `go test` run, setSwitches (os.Setenv) left by earlier tests turns fixes off for later ones (order-dependent; upstream raft bugs then fail them). Reach checks ("a lost server was removed") need more than 5 seeds |
| pebble | edf2ffef | yes | none beyond renames (dst.Current().Simulated()) | TestDSTPlants: recovery-skips-wal-secondary caught by C3 ("error when replaying WAL: unexpected EOF") at seed 9, crdb-schema-drops-logical and rangekey-unset-ignored by unlisted checks: needs a look (possibly the narrowed holes). W1, W1Corrupt: reach checks at 5 seeds. Default-tag build fails (pre-existing: w1Signals only in the dstbugs build) |
| memberlist | b24ef0a | yes | Result.Via dropped (2 guided tests); TestDSTSignals skipped (Result.FirstStates); ExploreBy multi-assign | 15 scripted, schedule-pinned tests no longer reach their situation (TestFallback*, TestC19*, TestC8*, TestStaleAckAfterRestart, TestReliableLostAfterStall, TestNodeStateInEvents, TestRefutationRacesUpdateAndLeave, TestUserMessageToReusedAddress, TestPushPullRefusedOnlyWhenFull, TestEventAfterShutdownWedgesNodeLock, TestN2MetaMasks, TestN6CreatePath): already so on e81a77f. TestDSTChecksCatchBugs: merge-ignores-dead-self not caught in 100 seeds, merge-bumps-inc caught by C19 instead of its checks. All TestDST* sweeps fail only "message delivered" never reached at 5 seeds (22 of 50 seeds reach it; at 50 seeds TestDSTSmoke passes). Default-tag build fails (pre-existing: c.signals only in dstbugs) |
| yamux | d3f5ad8 | yes | none | TestDSTPlants: window-update-never-sent has a nondeterministic seed in most runs (8/8 on 6da1e02, 7/8 on 1e13d88, 6/6 on e81a77f): pre-existing. The two-sweep TestDSTFindingResetReadsAsEOF now passes |
| LLM-Tor | 037c315 | yes | dst.Call argument order (5 calls; one needed a hand fix) | none |

Skills, checked against these ports:
- migrate-package is for a first migration onto a World; nothing covers upgrading an existing adopter between kit versions (the CHANGELOG's rename tables are the real guide, and the skill doesn't point to them).
- The CHANGELOG gives sed one-liners for faults, dstbugs and check only; experimental/shrink moving to dsttest/shrink has no row of its own (only the older dsttest.Shrink row).
- review-sim-test, item 6 (worker processes), doesn't mention tests that switch behaviour with os.Setenv: in one `go test` run a later test inherits it, and workers inherit it at spawn. raft's setSwitches is the case.
- review-sim-test doesn't warn that -dst.seeds=N small fails h.Expect reach checks; a "tiny run to check the port" needs a seed count above each Expect's rarity.
