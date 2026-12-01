#!/usr/bin/env bash
# cockroachdb/pebble (fork, branch dst), at its pinned commit, against the
# go-dst-kit commit under test. All in the dstbugs build.
#
#   verify/pebble.sh COMMIT LABEL [plants] [guided] [rare] [regress]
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
# regress  cells/pebble-regress.tsv: each finding's test with every known
#          fix on (DSTFIX=knownFixes) and with its own off; on=pass off=fail
#          expected (the torn-tail controls pass both ways by design, and F8's
#          second test fails both: it has no fix).
source "$(dirname "$0")/lib.sh"
# cgo off: pebble's manual (C) memory plus the kit's unwinding of crashed tasks lets
# one seed write into another's freed block in parallel sweeps (verify/INVENTORY.md)
export CGO_ENABLED=0
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants guided rare regress} "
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

# rare: the plants plain finds under 2% at the baseline, guided runs to the
# first failure from 3 of §31's first seeds, $BUDGET runs (1000).
RARE=${RCELLS:-checkpoint-wal-unflushed,excise-ignores-efos}
if want rare; then
	for p in ${RARE//,/ }; do
		rm -f "$OUT/raw/guided-rare-$p.rows"
		for root in 801 4601 5601; do
			VERIFY_FIXES=known DSTBUG=$p GOFLAGS="-overlay=$OUT/raw/overlay.json" \
				explore "$A" . dstbugs TestDSTW1 "${BUDGET:-1000}" $root "$OUT/raw/guided-rare-$p" "pebble.$p"
		done
	done
fi

if want regress; then
	known=$(sed -n 's/^const knownFixes = "\(.*\)"$/\1/p' "$A/dst_plants_test.go")
	[ -n "$known" ] || { log "pebble: no knownFixes in dst_plants_test.go"; exit 1; }
	: >"$OUT/raw/regress.rows"
	while IFS=$'\t' read -r test pkg tags fixes; do
		case $test in '#'* | '') continue ;; esac
		bin=$OUT/raw/$(echo "${pkg#./}-$tags" | tr ',./' '___').test
		if [ ! -x "$bin" ]; then
			throttle
			log "pebble: building $pkg with -tags $tags"
			(cd "$A" && go test -tags "$tags" -c -o "$bin" "$pkg")
		fi
		name=$test
		if [ "${fixes#\*:}" != "$fixes" ]; then
			off= name="$test(off=empty)"
		else
			off=$(python3 -I -c 'import sys; k, x = sys.argv[1].split(","), sys.argv[2].split(","); print(",".join(f for f in k if f not in x))' "$known" "$fixes")
		fi
		res=""
		for mode in on off; do
			fix=$known
			[ $mode = off ] && fix=$off
			throttle
			if (cd "$A/$pkg" && DSTFIX=$fix "$bin" -test.run "^$test\$" -test.count=1 -test.timeout 10m >"$OUT/raw/regress-$name-$mode.txt" 2>&1 </dev/null); then
				r=pass
			else
				r=fail
			fi
			grep -q "^testing: warning: no tests to run" "$OUT/raw/regress-$name-$mode.txt" && r=missing
			res="$res $mode=$r"
		done
		log "pebble $name:$res"
		printf 'regression\tpebble.%s\t\t\t%s\t\t\n' "$name" "${res# }" >>"$OUT/raw/regress.rows"
	done <"$VERIFY/cells/pebble-regress.tsv"
	rm -f "$OUT"/raw/*.test
fi
finish "$OUT"
