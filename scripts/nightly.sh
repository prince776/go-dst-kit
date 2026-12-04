#!/usr/bin/env bash
# nightly.sh: the nightly sweep. Each example's correctness test, from a
# fresh random first seed, with every failing seed listed.
#
# Each test with its own seed count. The flags reach dsttest.Run alone
# (planted bugs and measurements keep their numbers), but seeds cost from
# milliseconds to seconds, so one -dst.seeds for ./... would leave cheap
# tests short and dear ones hours long. Every test named here calls
# dsttest.Run. Counts are sized to about two and a half minutes each on a
# GitHub runner, from the per-entry times of the first nightly (run
# 47162139362, 2026-12-03: 24 minutes for the old counts), capped at
# 50000 seeds (a cheap test's every result is kept for the report):
# about 35 minutes in all. Raise one when its test gets cheaper.
#
# The tutorial: ch1 and ch7 only. Each chapter's store is the one before
# it plus a step (ch7 holds all of them) and each chapter's faults the
# ones before plus its own (ch7 turns on all of them, per seed in any
# combination), so ch7's sweep runs ch2-ch6's code under their faults
# too; their own tests still run on every push. ch1 is the store with no
# faults and costs seconds.
#
#   scripts/nightly.sh            run them all
#   scripts/nightly.sh ch4 wal    run the entries whose package matches
set -u
cd "$(dirname "$0")/../examples"

# package                 test                  seeds
entries='
./mistakes/dedupe         TestExactlyOnce       50000
./mistakes/escapes        TestEscapes           50000
./mistakes/gcounter       TestGCounter          13000
./mistakes/heartbeat      TestHeartbeat         43000
./mistakes/lease          TestLease             22000
./mistakes/lease          TestLeaseClockSteps   43000
./mistakes/objstore       TestObjstore          19000
./mistakes/twophase       TestTwoPhase          50000
./mistakes/wal            TestWAL               50000
./mistakes/workerpool     TestMap               50000
./systems/blobfs          TestSyncedSurvives    50000
./systems/consumer        TestConsumer          31000
./systems/hsm             TestHSM               22000
./systems/payments        TestPayments          50000
./systems/sidecar         TestSidecar           25000
./tutorial/ch1            TestStore             50000
./tutorial/ch7            TestStore             5300
./tutorial/quickstart     TestNotes             11000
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
