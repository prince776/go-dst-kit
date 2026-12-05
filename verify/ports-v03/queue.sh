#!/bin/bash
P=$(cd "$(dirname "$0")" && pwd)
$P/runsim.sh raft $P/raft
$P/runsim.sh memberlist $P/memberlist
$P/runsim.sh yamux $P/yamux
$P/runsim.sh llmtor $P/llmtor src/svc
$P/runsim.sh pebble $P/pebble
(cd $P/wal && GOTOOLCHAIN=go1.25.0 GOWORK=$P/wal.work go test -count=1 -timeout 20m ./... > $P/out/wal-plain.txt 2>&1; echo "wal plain exit=$? $(grep -E '^(FAIL|ok|---)' $P/out/wal-plain.txt | tr '\n' ' ')")
(cd $P/wal-guided && GOTOOLCHAIN=go1.25.0 GOWORK=$P/wal-guided.work go test -count=1 -timeout 20m ./... > $P/out/wal-guided-plain.txt 2>&1; echo "wal-guided plain exit=$? $(grep -E '^(FAIL|ok|---)' $P/out/wal-guided-plain.txt | tr '\n' ' ')")
echo QUEUE-DONE
