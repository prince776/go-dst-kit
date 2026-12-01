#!/usr/bin/env bash
# Original findings with no cell in the compare (INVENTORY "Original
# findings"), measured on one side: findings.sh old|new PART...
#   rosedb   12.8, 12.11 fix-off rates and the no-bug rate (crash and kill
#            mixes), and TestDSTDiskErrors (12.9, 12.10: unfixed; failure kinds)
#   pebble   F1, F2, F3, F7, F9, F13 fix-off rates on W1 (noisy seeds out)
#   yamux    finding 1's own test (TestDSTFindingResetReadsAsEOF)
# old: go-dst-kit ae764e5 and the pins; new: KIT_NEW (5fa7b68) and REF_* .
source "$(dirname "$0")/lib.sh"
SIDE=$1
shift
case $SIDE in
old) KC=ae764e5 RR=$PIN_ROSEDB PR=$PIN_PEBBLE YR=e8f6885 MR=$PIN_MEMBERLIST ;;
new) KC=${KIT_NEW:-5fa7b68} RR=${REF_ROSEDB:?} PR=${REF_PEBBLE:?} YR=${REF_YAMUX:?} MR=${REF_MEMBERLIST:?} ;;
esac
KIT=$(kit_at "$KC")
OUT=$VERIFY/results/findings-$SIDE
mkdir -p "$OUT"
N=${SEEDS:-300}
NOISY=53,113,150,365,430,703,956,2130,1834,724,4152,4508,7291,8589,3025,8874
for part in "$@"; do
case $part in
rosedb)
	D=$OUT/rosedb/raw
	mkdir -p "$D"
	R=$(worktree ~/projects/rosedb "$RR" rosedb)
	export GOWORK=$D/go.work
	gowork "$GOWORK" "$R" "$(worktree ~/projects/wal "$PIN_WAL" wal)" "$KIT"
	printf '{"Replace":{"%s/zz_verify_finding_test.go":"%s/overlay/findings/rosedb-%s.go.in"}}' "$R" "$VERIFY" "$SIDE" >"$D/overlay.json"
	known=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe,merge-install-idempotent
	for fx in none merge-dir-remove-safe merge-install-idempotent; do
		fixes=$known
		[ "$fx" = none ] || fixes=$(echo ",$known," | sed "s/,$fx,/,/; s/^,//; s/,\$//")
		for mix in crashes kills; do
			kind=plant id=rosedb.fix-off:$fx@$mix
			[ "$fx" = none ] && kind=baseline id=rosedb.none@$mix
			VERIFY_MIX=$mix VERIFY_DSTFIX=$fixes GOFLAGS="-overlay=$D/overlay.json" \
				sweep "$R" . dstbugs TestVerifyFindingSweep "$N" "$D/$mix-$fx" "$kind" "$id"
		done
	done
	unset GOWORK
	;;
rosedb-de)
	D=$OUT/rosedb/raw
	mkdir -p "$D"
	R=$(worktree ~/projects/rosedb "$RR" rosedb)
	export GOWORK=$D/go.work
	gowork "$GOWORK" "$R" "$(worktree ~/projects/wal "$PIN_WAL" wal)" "$KIT"
	printf '{"Replace":{"%s/zz_verify_finding_test.go":"%s/overlay/findings/rosedb-%s.go.in"}}' "$R" "$VERIFY" "$SIDE" >"$D/overlay.json"
	known=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe,merge-install-idempotent
	VERIFY_MIX=diskerrors VERIFY_DSTFIX=$known GOFLAGS="-overlay=$D/overlay.json" \
		sweep "$R" . dstbugs TestVerifyFindingSweep "$N" "$D/diskerrors" plant rosedb.diskerrors-fails
	unset GOWORK
	;;
memberlist-s7)
	# S7: the plant for upstream's reliable path (reliable-drops-tail),
	# with fix-reliable-ack and fix-retry-self-inc off, as the adopter's
	# own TestDSTChecksCatchBugs/no-ack-no-retry measures it.
	D=$OUT/memberlist/raw
	mkdir -p "$D"
	M=$(worktree ~/projects/memberlist "$MR" memberlist)
	gowork "$D/go.work" "$M" "$KIT"
	throttle
	(cd "$M" && GOWORK=$D/go.work DST_PLANTS=reliable-drops-tail go test -tags dstbugs -count=1 -v -timeout 60m \
		-run '^TestDSTChecksCatchBugs$/^no-ack-no-retry$' . -dst.seeds="$N" >"$D/s7.txt" 2>&1 || true)
	python3 -I - "$D/s7.txt" >"$D/s7.rows" <<-'PY'
		import re, sys
		t = open(sys.argv[1]).read()
		m = re.search(r"reliable-drops-tail: (\d+) of (\d+) seeds failed; first: seed (\d+)", t)
		k, n, f = m.groups() if m else ("0", "?", "0")
		print(f"plant\tmemberlist.S7-reliable-drops-tail@no-ack-no-retry\t{n}\t{k}\t\t\tfirst={f}")
		ok = re.search(r"^--- PASS: TestDSTChecksCatchBugs", t, re.M) is not None
		print(f"regression\tmemberlist.TestDSTChecksCatchBugs/no-ack-no-retry[reliable-drops-tail]\t\t\t{'pass' if ok else 'fail'}\t\t")
	PY
	;;
pebble)
	export CGO_ENABLED=0 # see pebble.sh
	D=$OUT/pebble/raw
	mkdir -p "$D"
	P=$(worktree ~/projects/pebble "$PR" pebble)
	export GOWORK=$D/go.work
	gowork "$GOWORK" "$P" "$KIT"
	printf '{"Replace":{"%s/zz_verify_test.go":"%s/overlay/pebble/zz_verify_test.go.in"}}' "$P" "$VERIFY" >"$D/overlay.json"
	for f in F1:blob-abort-after-finish F2:checklevels-iter-error F3:blob-rewrite-abort F7:background-backoff \
		F9:checkpoint-flush-wal-after-capture F13:manifest-durable-before-marker,checkpoint-manifest-durable-before-marker; do
		VERIFY_FIXES=known-minus:${f#*:} DSTBUG= GOFLAGS="-overlay=$D/overlay.json" \
			sweep "$P" . dstbugs TestDSTW1 "$N" "$D/${f%%:*}" plant "pebble.${f%%:*}-fix-off@TestDSTW1" $NOISY
	done
	unset GOWORK
	unset CGO_ENABLED
	;;
yamux)
	D=$OUT/yamux/raw
	mkdir -p "$D"
	Y=$(worktree ~/projects/yamux-dst "$YR" yamux)
	gowork "$D/go.work" "$Y" "$KIT"
	throttle
	(cd "$Y" && GOWORK=$D/go.work go test -tags dstbugs -count=1 -v -timeout 30m -run '^TestDSTFindingResetReadsAsEOF$' . >"$D/finding1.txt" 2>&1 || true)
	python3 -I - "$D/finding1.txt" >"$D/finding1.rows" <<-'PY'
		import re, sys
		t = open(sys.argv[1]).read()
		m = re.search(r"upstream: (\d+) of (\d+) seeds", t)
		k, n = (m.group(1), m.group(2)) if m else ("0", "100")
		status = "pass" if re.search(r"^--- PASS", t, re.M) else "fail"
		print(f"plant\tyamux.finding1-reset-reads-as-eof\t{n}\t{k}\t\t\t")
		print(f"regression\tyamux.TestDSTFindingResetReadsAsEOF\t\t\t{status}\t\t")
	PY
	;;
esac
done
finish_all() { for a in "$OUT"/*/; do finish "${a%/}"; done; }
finish_all
