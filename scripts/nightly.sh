#!/usr/bin/env bash
# nightly.sh: the nightly sweep. Each example's correctness test, from a
# fresh random first seed, with every failing seed listed.
#
# Only these tests, each with its own seed count: -dst.seeds, -dst.first
# and -dst.keepgoing override every Run and Sweep in a package, so
# `go test ./... -dst.seeds=N` would also stretch the planted-bug sweeps
# (which must fail, so they prove nothing more with more seeds), the
# escape tests that wait in real time on purpose, and tests that set
# their own seeds (blobfs's TestMarksSteer). Counts are sized to about
# three and a half minutes each on a GitHub runner, about an hour in all
# (measured 2026-12-03); raise one when its test gets cheaper.
#
#   scripts/nightly.sh            run them all
#   scripts/nightly.sh ch4 wal    run the entries whose package matches
set -u
cd "$(dirname "$0")/../examples"

# package             test                  seeds
entries='
./blobfs              TestSyncedSurvives    20000
./consumer            TestConsumer          13500
./dedupe              TestExactlyOnce       20000
./escapes             TestEscapes           20000
./gcounter            TestGCounter          5500
./heartbeat           TestHeartbeat         16500
./hsm                 TestHSM               10000
./lease               TestLease             9500
./lease               TestLeaseClockSteps   17500
./objstore            TestObjstore          8500
./payments            TestPayments          20000
./quickstart          TestNotes             4500
./sidecar             TestSidecar           10000
./tutorial/ch1        TestStore             20000
./tutorial/ch2        TestStore             4000
./tutorial/ch3        TestStore             6000
./tutorial/ch4        TestStore             3500
./tutorial/ch5        TestStore             2000
./tutorial/ch6        TestStore             1900
./tutorial/ch7        TestStore             2000
./twophase            TestTwoPhase          20000
./wal                 TestWAL               20000
./workerpool          TestMap               20000
'

failed=()
while read -r pkg test seeds; do
	[ -z "$pkg" ] && continue
	if [ $# -gt 0 ]; then
		match=false
		for f in "$@"; do [[ $pkg == *"$f"* ]] && match=true; done
		$match || continue
	fi
	echo "== $pkg $test ($seeds seeds)"
	if ! go test "$pkg" -run "^$test\$" -count=1 -timeout 30m \
		-dst.seeds="$seeds" -dst.first=random -dst.keepgoing; then
		failed+=("$pkg $test")
	fi
done <<<"$entries"

if [ ${#failed[@]} -gt 0 ]; then
	printf 'FAILED: %s\n' "${failed[@]}"
	exit 1
fi
