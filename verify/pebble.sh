#!/usr/bin/env bash
# cockroachdb/pebble (fork, branch dst), at its pinned commit, against the
# go-dst-kit commit under test. All in the dstbugs build.
#
#   verify/pebble.sh COMMIT LABEL [plants] [guided] [regress]
#
# plants   the plants of cells/pebble.dstbench.json: W1's sweep (TestDSTW1;
#          the corrupt plant TestDSTW1Corrupt) per plant, every known fix on
#          (VERIFY_FIXES=known: overlay/pebble sets DSTFIX=knownFixes, as
#          TestDSTPlants does), and both sweeps with no plant. $SEEDS seeds
#          (300) from $FIRST (1), the known noisy seeds ($NOISY) left out;
#          CHUNK=i/n, ONLY=a,b.
# guided   the guided-only finds F34, F37, F38 (DST.md 31): guided W1 with
#          their three fixes off and every other on, from the four first
#          seeds of §31's cells, $BUDGET runs (1000), the first run of each
#          finding's failure.
# regress  cells/pebble-regress.tsv: each finding's test with its fix on
#          and off (DSTFIX), on=pass off=fail expected (a few pass both ways
#          by design: the torn-tail controls).
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants guided regress} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
A=$(worktree "$HOME/projects/pebble" "${REF_PEBBLE:-$PIN_PEBBLE}" pebble)
OUT=$(run_dir "$LABEL" pebble)
export GOWORK=$OUT/raw/go.work
gowork "$GOWORK" "$A" "$KIT"
printf '{"Replace":{"%s/zz_verify_test.go":"%s/overlay/pebble/zz_verify_test.go.in"}}' "$A" "$VERIFY" >"$OUT/raw/overlay.json"
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
meta "$OUT" adopter "$(git -C "$A" rev-parse HEAD)"

# Seeds known to fail or vary with no plant (DST.md summary, 30, 31): left
# out of every rate cell, plant and baseline alike. Nondeterministic: 53,
# 113, 150, 365, 430, 703, 956; C1 open: 2130; parked: 1834; C6 strict base
# failures: 724, 4152, 4508, 7291, 8589; C13 [db] (F34, fixed now): 3025, 8874.
NOISY=53,113,150,365,430,703,956,2130,1834,724,4152,4508,7291,8589,3025,8874

if want plants; then
	export VERIFY_FIXES=known GOFLAGS="-overlay=$OUT/raw/overlay.json"
	i=${CHUNK:-1/1}
	if [ "${i%/*}" = 1 ] && [ -z "${ONLY:-}" ]; then
		DSTBUG= sweep "$A" . dstbugs TestDSTW1 "${SEEDS:-300}" "$OUT/raw/base-w1" baseline pebble.TestDSTW1 $NOISY
		DSTBUG= sweep "$A" . dstbugs TestDSTW1Corrupt "${SEEDS:-300}" "$OUT/raw/base-w1corrupt" baseline pebble.TestDSTW1Corrupt $NOISY
	fi
	k=0
	for p in $(python3 -I -c 'import json,sys; [print(b["name"]) for b in json.load(open(sys.argv[1]))["bugs"]]' "$VERIFY/cells/pebble.dstbench.json"); do
		k=$((k + 1))
		[ $(((k - 1) % ${i#*/})) -eq $((${i%/*} - 1)) ] || continue
		[ -n "${ONLY:-}" ] && [[ ",$ONLY," != *",$p,"* ]] && continue
		t=TestDSTW1
		[ "$p" = wal-ignore-sync-offset ] && t=TestDSTW1Corrupt
		DSTBUG=$p sweep "$A" . dstbugs $t "${SEEDS:-300}" "$OUT/raw/plant-$p" plant "pebble.$p@$t" $NOISY
	done
	unset VERIFY_FIXES GOFLAGS
fi

if want guided; then
	rm -f "$OUT"/raw/guided*.rows
	for root in 801 4601 5601 7301; do
		VERIFY_FIXES=known-minus:catalog-open-closes-on-error,catalog-keeps-file-on-marker-error,catalog-checkpoint-closes-marker \
			GOFLAGS="-overlay=$OUT/raw/overlay.json" \
			explore "$A" . dstbugs TestDSTW1 "${BUDGET:-1000}" $root "$OUT/raw/guided" \
			'pebble.F34=^C13: \[?db' \
			'pebble.F37=REMOTE-OBJ-CATALOG.*(does not exist|no such file)' \
			'pebble.F38=^C13: \[?ckpt'
	done
fi

if want regress; then
	throttle
	log "pebble: building the test binaries"
	(cd "$A" && go test -tags dstbugs -c -o "$OUT/raw/pebble.test" . && go test -tags dstbugs -c -o "$OUT/raw/wal.test" ./wal)
	: >"$OUT/raw/regress.rows"
	while IFS=$'\t' read -r test pkg on off; do
		case $test in '#'* | '') continue ;; esac
		bin=$OUT/raw/pebble.test
		[ "$pkg" = ./wal ] && bin=$OUT/raw/wal.test
		res=""
		for mode in on off; do
			fix=$on
			[ $mode = off ] && fix=$off
			throttle
			if (cd "$A/$pkg" && DSTFIX=$fix "$bin" -test.run "^$test\$" -test.count=1 -test.timeout 10m >"$OUT/raw/regress-$test-$mode.txt" 2>&1); then
				r=pass
			else
				r=fail
			fi
			grep -q "^testing: warning: no tests to run" "$OUT/raw/regress-$test-$mode.txt" && r=missing
			res="$res $mode=$r"
		done
		log "pebble $test:$res"
		printf 'regression\tpebble.%s\t\t\t%s\t\t\n' "$test" "${res# }" >>"$OUT/raw/regress.rows"
	done <"$VERIFY/cells/pebble-regress.tsv"
	rm -f "$OUT/raw/pebble.test" "$OUT/raw/wal.test"
fi
finish "$OUT"
