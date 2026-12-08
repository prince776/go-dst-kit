#!/usr/bin/env bash
# explore.sh: the nightly guided-exploration run. Each example that wires
# exploration features (markers, states, progress quantities), explored
# from a fresh random first seed, with every failing run listed.
#
# Exploration continues runs from rare states, so it reaches the bugs a
# plain sweep needs thousands of seeds for; the nightly sweep
# (tools/nightly.sh) covers the common ones. The flags reach dsttest.Run
# alone. Only examples that give the fork something to steer by are here:
# a progress quantity, an abstract state or markers of their own (the
# runner's built-in fault and crash-loss markers steer the rest, but a
# feature of the system's own is what a fork climbs). Counts are sized
# so the whole run is under ~10 minutes (6 on an M-series laptop).
#
#   tools/explore.sh           run them all
#   tools/explore.sh ch7 wal   run the entries whose package matches
set -u
cd "$(dirname "$0")/../examples"

# package                 test                  guided runs
entries='
./tutorial/ch7            TestStore             1000
./mistakes/gcounter       TestGCounter          2000
./mistakes/wal            TestWAL               2000
./systems/blobfs          TestSyncedSurvives    3000
'

failed=()
while read -r pkg test runs; do
	[ -z "$pkg" ] && continue
	if [ $# -gt 0 ]; then
		match=false
		for f in "$@"; do [[ $pkg == *"$f"* ]] && match=true; done
		$match || continue
	fi
	echo "== $pkg $test ($runs guided runs)"
	if ! go test "$pkg" -run "^$test\$" -count=1 -timeout 30m \
		-dst.explore="$runs" -dst.first=random -dst.keepgoing; then
		failed+=("$pkg $test")
	fi
done <<<"$entries"

if [ ${#failed[@]} -gt 0 ]; then
	printf 'FAILED: %s\n' "${failed[@]}"
	exit 1
fi
