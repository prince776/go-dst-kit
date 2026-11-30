#!/usr/bin/env bash
# The fault-count diagnostic on a kit/raft pair: raft phase 3, known fixes,
# no plant, seeds 1-1000; per seed the gray kinds on, the crash mix, kills
# and power-offs (from the nemesis log) and the fault log's classes.
#   VERIFY_DIAG_OUT=DIR diag/run-new.sh KITDIR RAFTDIR NAME   (writes DIR/NAME.tsv)
D=$(cd "$(dirname "$0")" && pwd)
OUT=${VERIFY_DIAG_OUT:?set VERIFY_DIAG_OUT}
export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4
printf 'go 1.25.0\n\nuse (\n\t%s\n\t%s\n)\n' "$2" "$1" >"$OUT/$3.work"
printf '{"Replace":{"%s/zz_verify_gray_test.go":"%s/check.go.in"}}' "$2" "$D" >"$OUT/$3.overlay.json"
(cd "$2" && VERIFY_OUT=$OUT/$3.tsv GOWORK=$OUT/$3.work go test -tags dstbugs -overlay="$OUT/$3.overlay.json" -count=1 -timeout 30m -run '^TestVerifyGray$' -v . 2>&1 | grep -E "GRAY|FAIL|ok |error|undefined|cannot" | head -20)
