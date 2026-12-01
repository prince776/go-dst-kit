#!/usr/bin/env bash
# The lean check for a stage (about an hour of machine time): plant rates
# only, no guided runs unless a rate cell flags.
#
#   REF_RAFT=... REF_MEMBERLIST=... REF_PEBBLE=... verify/lean.sh KIT LABEL
#
# Rerunning resumes: jobs that finished, the diagnostic and the pebble cell
# are kept (SKIP_DONE).
# LEAN_SERIAL=1 runs the two streams one after the other (one heavy slot);
# LEAN_RAFT_JOBS replaces raft's job list (default chunks 1-4 and compact).
#
# Two streams: examples then memberlist's chunks; the fault-count diagnostic
# then raft's chunks, then pebble's corrupt-mode cell (the one that guards
# disk.corrupt: wal-ignore-sync-offset@TestDSTW1Corrupt at 1500 seeds, into
# LABEL-pebble, against the baseline's own 1500-seed run). Then raft's no-bug failing seeds (with 369) measured on
# both sides for the exclusion, and the compare against the baseline.
source "$(dirname "$0")/lib.sh"
export SKIP_DONE=1
KITC=$1 LABEL=$2
V=$VERIFY
L=$V/results/$LABEL.log
mkdir -p "$V/results/$LABEL"
{
	echo "lean $LABEL: kit $KITC, raft ${REF_RAFT:-pin}, memberlist ${REF_MEMBERLIST:-pin} ($(date +%T))"
	streamb() { $V/all.sh "$KITC" "$LABEL" examples memberlist-1 memberlist-2 memberlist-3 memberlist-4 >"$V/results/$LABEL/stream-b.log" 2>&1; }
	if [ -n "${LEAN_SERIAL:-}" ]; then streamb; else streamb & fi
	(
		KIT=$(kit_at "$KITC")
		RAFT=$(worktree "$HOME/projects/raft" "${REF_RAFT:-$PIN_RAFT}" raft)
		mkdir -p "$V/results/$LABEL/diag"
		[ -s "$V/results/$LABEL/diag/summary.txt" ] || {
		throttle
		VERIFY_DIAG_OUT=$V/results/$LABEL/diag "$V/diag/run-new.sh" "$KIT" "$RAFT" "raft-phase3"
		python3 "$V/diag/analyze.py" "$V/results/stage1-diag/raft-phase3-ae764e5.tsv" "$V/results/$LABEL/diag/raft-phase3.tsv" >"$V/results/$LABEL/diag/summary.txt"
		}
		$V/all.sh "$KITC" "$LABEL" ${LEAN_RAFT_JOBS:-raft-1 raft-2 raft-3 raft-4 raft-compact}
		[ -s "$V/results/$LABEL-pebble/pebble/summary.tsv" ] || ONLY=wal-ignore-sync-offset SEEDS=1500 "$V/pebble.sh" "$KITC" "$LABEL-pebble" plants
	) >"$V/results/$LABEL/stream-a.log" 2>&1 &
	wait
	new=$(python3 -I - "$V/results/$LABEL/raft/raw" <<-'PY'
		import glob, json, os, sys
		out = []
		for p in glob.glob(os.path.join(sys.argv[1], "plants*.json")):
		    for c in json.load(open(p)):
		        if not c["Bug"] and c["Failures"]:
		            out.append(str(c["FirstFailure"]))
		            if c["Failures"] > 1:
		                print(f"WARNING: {c['Test']} fails {c['Failures']} seeds with no bug; only the first is excluded "
		                      "(list the rest with nobug-seeds.sh)", file=sys.stderr)
		print(" ".join(out))
	PY
	)
	seeds=$(echo 369 $new | tr ' ' '\n' | sort -nu | tr '\n' ' ')
	echo "raft excluded seeds: $seeds"
	for s in $seeds; do
		[ -d "$V/results/baseline-x$s/raft" ] || REF_RAFT= "$V/exclude.sh" ae764e5 baseline raft "$s"
		"$V/exclude.sh" "$KITC" "$LABEL" raft "$s"
	done
	python3 "$V/compare.py" --common "$V/results/baseline" "$V/results/$LABEL" examples raft memberlist >"$V/results/$LABEL/compare.txt" || true # exits 1 on a flag
	echo "--- pebble's corrupt-mode cell, 1500 seeds, against the baseline's (results/recheck-pebble-base)" >>"$V/results/$LABEL/compare.txt"
	python3 "$V/compare.py" --common "$V/results/recheck-pebble-base" "$V/results/$LABEL-pebble" pebble >>"$V/results/$LABEL/compare.txt" || true
	echo "LEAN-DONE $(date +%T)"
} >>"$L" 2>&1
