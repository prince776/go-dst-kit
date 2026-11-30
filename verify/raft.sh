#!/usr/bin/env bash
# hashicorp/raft (fork, branch dst), at its pinned commit, against the
# go-dst-kit commit under test. Everything is in the dstbugs build.
#
#   verify/raft.sh COMMIT LABEL [plants] [guided] [regress]
#
# plants   cells/raft.dstbench.json: phase 3's combined sweep
#          (TestDSTPhase3Sweep: every fault class, cluster shape drawn per
#          seed) per cell: each of the 16 plants with every fix on, and each
#          of the 14 real bugs with its fix off (DST.md 10b). VERIFY_CELL
#          picks the cell (overlay/raft: raft's phase3Switches). $SEEDS
#          seeds (1000); CHUNK=i/n runs a share of the cells.
# guided   phase 4's runner (TestDSTPhase4, guided arm only, stopping at
#          the first failure): the guided-only finds 6.21 and 6.22 and the
#          plants plain finds under 2%, runs to the first find from 4 first
#          seeds, $BUDGET runs (1000). GCELLS=a,b runs those cells only.
# regress  the scripted and negative tests (dst-check.sh's scripted list,
#          TestDSTPlants, the upstream reproductions of 6.20-6.23, the store
#          contracts and their negative cases): each checks both directions
#          itself (the bug with its fix off, none with it on), pass/fail.
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants guided regress} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
A=$(worktree "$HOME/projects/raft" "${REF_RAFT:-$PIN_RAFT}" raft)
OUT=$(run_dir "$LABEL" raft)
export GOWORK=$OUT/raw/go.work
gowork "$GOWORK" "$A" "$KIT"
printf '{"Replace":{"%s/zz_verify_test.go":"%s/overlay/raft/zz_verify_test.go.in"}}' "$A" "$VERIFY" >"$OUT/raw/overlay.json"
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
meta "$OUT" adopter "$(git -C "$A" rev-parse HEAD)"

if want plants; then
	GOFLAGS="-overlay=$OUT/raw/overlay.json" bench "$A" "$VERIFY/cells/raft.dstbench.json" "${SEEDS:-1000}" "$OUT/raw/plants" "raft."
fi

# The guided cells: 6.21 and 6.22 (found only by guided exploration, DST.md
# 10c), and the cells plain finds under 2% of seeds at the baseline.
GUIDED_CELLS=${GCELLS:-fix-off:removed-voter-campaigns,fix-off:snapshot-read-error-fails}
if want guided; then
	for cell in ${GUIDED_CELLS//,/ }; do
		rows=$OUT/raw/guided-${cell//:/_}.rows
		rm -f "$rows"
		strike=0.5
		[ "$cell" = fix-off:snapshot-read-error-fails ] && strike=0.9 # as 6.22 was found (DST.md 6.22)
		for root in ${RROOTS:-1 5001 9001 13001}; do
			throttle
			log "raft guided $cell from $root, up to ${BUDGET:-1000} runs (strike $strike)"
			log_=$OUT/raw/guided-${cell//:/_}-$root.txt
			(cd "$A" && DST_PHASE4=1 DST_PHASE4_CELLS=$cell DST_PHASE4_GUIDED_ONLY=1 DST_PHASE4_STOP=1 \
				DST_PHASE4_RUNS=${BUDGET:-1000} DST_PHASE4_SEED=$root DST_PHASE4_STRIKE=$strike \
				go test -tags dstbugs -count=1 -timeout 30m -run '^TestDSTPhase4$' -v . >"$log_" 2>&1 || true)
			# "first <kind>: run N" lines; the cell's own bug is the first failure
			# not inconclusive (phase 4 counts those apart).
			python3 -I - "$cell" "${BUDGET:-1000}" "$root" "$log_" >>"$rows" <<-'EOF'
				import re, sys
				cell, budget, root, path = sys.argv[1:]
				found, ran = "-", ""
				for line in open(path):
				    m = re.search(r'first "(.*)": run (\d+)', line)
				    if m and found == "-":
				        found, kind = m.group(2), m.group(1)
				    m = re.search(r"guided \(by .*\): (\d+) runs", line)
				    if m:
				        ran = m.group(1)
				print("\t".join(["guided", "raft." + cell, budget, "", "", f"{root}:{found}", f"ran={ran}" + (f" kind={kind[:80]}" if found != "-" else "")]))
			EOF
		done
	done
fi

if want regress; then
	tests='TestDSTChecksCatchBugs|TestDSTStaleConfigStall|TestDSTQuorumOffByOneScripted|TestBootstrapCrash|TestSnapshotBoundaryScripted|TestSnapshotFallbackGap|TestRemovedServerCampaigns|TestDSTManualRecovery|TestDSTCatchesEntryAppliedTwice|TestFailedConfigWrite|TestDSTPlants|TestRaft_FailedAppendAfterTruncationKeepsLastLogStored|TestRaft_RemovedVoterWithNewestLogLetsClusterElect|TestRaft_LocalSnapshotDoesNotRewindInstalledOne|TestFileSS_UnreadableMetaIsNotMissing'
	throttle
	log "raft: scripted and negative tests"
	(cd "$A" && go test -tags dstbugs -count=1 -json -timeout 15m -run "^($tests)\$" . >"$OUT/raw/regress.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "raft." "$OUT/raw/regress.json" | grep -v '/' >"$OUT/raw/regress.rows" || true
	# The store contracts and their negative cases, as dst-check.sh quick
	# runs them: the default build, 50 seeds.
	throttle
	log "raft: store contracts (default build)"
	(cd "$A" && go test -count=1 -json -timeout 15m -run '^TestDST(LogStoreContract|SnapshotStoreContract|CatchesUnsyncedStore|CatchesNaiveReadIndex)$' . -dst.seeds=50 >"$OUT/raw/regress-default.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "raft." "$OUT/raw/regress-default.json" | grep -v '/' >"$OUT/raw/regress-default.rows" || true
fi
finish "$OUT"
