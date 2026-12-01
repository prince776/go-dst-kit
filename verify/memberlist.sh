#!/usr/bin/env bash
# hashicorp/memberlist (fork, branch dst; dst-harness is the same commit),
# at its pinned commit, against the go-dst-kit commit under test. All in
# the dstbugs build (the untagged test build is broken since 71efdd9 and
# isn't used: DST.md runs everything tagged).
#
#   verify/memberlist.sh COMMIT LABEL [plants] [guided] [rare] [regress]
#
# plants   baseline v2's combined sweep through its own cell runner
#          (TestDSTCombined, DST_COMBINED_NOSTOP: the whole budget): each of
#          the 26 plants with every fix on, each of the 9 real bugs with its
#          fix off and its check strict, and the no-bug cell "none" (the
#          hunt's mix). $SEEDS seeds (200) from $FIRST (1); CHUNK=i/n runs a share of cells.
# guided   the two guided-only finds (DST.md 21): #312's mechanism (the
#          counted marker, in guided exploration of the hunt's mix with every
#          fix on), and N6 on the creation path (the join flood's guided arm
#          with fix-meta-fits-packet off). ROOTS312, ROOTSN6 pick first seeds.
# regress  the scripted reproductions of S1-S10, N4-N7 and the model checks
#          (each checks both directions itself), pass/fail.
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants guided rare regress} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
A=$(worktree "$HOME/projects/memberlist" "${REF_MEMBERLIST:-$PIN_MEMBERLIST}" memberlist)
OUT=$(run_dir "$LABEL" memberlist)
export GOWORK=$OUT/raw/go.work
gowork "$GOWORK" "$A" "$KIT"
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
meta "$OUT" adopter "$(git -C "$A" rev-parse HEAD)"

PLANTED="alive-equal-inc suspect-self refute-no-bump pushpull-skips-new dead-as-left confirm-stops-timer pushpull-revives-dead late-silent-suspicion merge-ignores-dead-self meta-truncated reclaim-ignores-state suspicion-early false-deaths join-on-suspect merge-bumps-inc pushpull-no-userstate leave-stale-inc update-stale-inc reliable-acks-undelivered ack-any-seq join-counts-failures merge-ignores-refusal pushpull-handler-leaks fallback-never alive-delegate-ignored keyring-keeps-removed"
REAL="fix-random-seq fix-node-state fix-merge-refusal fix-fallback-deadline fix-join-after-leave fix-retry-self-inc fix-user-msg-target fix-meta-fits-packet fix-join-in-flight"

if want plants; then
	cells="none $PLANTED"
	for f in $REAL; do cells="$cells fix-off:$f"; done
	i=${CHUNK:-1/1}
	k=0 pick=""
	for c in $cells; do
		[ $((k % ${i#*/})) -eq $((${i%/*} - 1)) ] && pick="$pick,$c"
		k=$((k + 1))
	done
	pick=${ONLY:-${pick#,}}
	tsv=$OUT/raw/plants-${i%/*}.tsv
	rm -f "$tsv" "$tsv.coverage"
	throttle
	log "memberlist cells ($i): $pick, ${SEEDS:-200} seeds each"
	(cd "$A" && DST_COMBINED=1 DST_COMBINED_NOSTOP=1 DST_COMBINED_CELLS=$pick DST_COMBINED_SEEDS=${SEEDS:-200} DST_COMBINED_FIRST=${FIRST:-1} DST_COMBINED_OUT=$tsv \
		go test -tags dstbugs -count=1 -timeout ${GOTEST_TIMEOUT:-60m} -run '^TestDSTCombined$' -v . >"${tsv%.tsv}.txt" 2>&1 || true)
	awk -F'\t' 'NR > 1 { kind = ($1 == "none") ? "baseline" : "plant"; printf "%s\tmemberlist.%s\t%s\t%s\t\t\tfirst=%s\n", kind, $1, $2, $3, $4 }' "$tsv" >"$OUT/raw/plants-${i%/*}.rows"
	# The situations of the tests whose recorded paths went stale
	# (TestN2MetaMasks, TestC19ChainedRevivalOneCycle): how many seeds of
	# the no-bug cell reach each marker (a "reach" row, rated like a plant).
	if [ -f "$tsv.coverage" ]; then
		awk -F'\t' '$1 == "none" && ($2 ~ /\(N2\)$/ || $2 ~ /^#312/) { printf "plant\tmemberlist.reach:%s\t%s\t%s\t\t\t\n", $2, $4, $3 }' "$tsv.coverage" >>"$OUT/raw/plants-${i%/*}.rows"
	fi
fi

if want guided; then
	# #312's mechanism: TestDSTCombinedSweep is the hunt's mix with every fix
	# on (TestDSTGuided's control); the find is a run reaching the marker.
	m="#312's mechanism: a process not holding a detected loss learned it alive from a third party (one cycle, counted)"
	for root in ${ROOTS312-1 501 1001}; do
		rm -f "$OUT/raw/guided-312-$root.rows"
		explore "$A" . dstbugs TestDSTCombinedSweep "${BUDGET:-1000}" $root "$OUT/raw/guided-312-$root" "memberlist.#312-mechanism=cov:$m"
	done
	# N6 on the creation path: the join flood's guided arm (markers and
	# progress), with fix-meta-fits-packet off (upstream-meta-fits-packet).
	for root in ${ROOTSN6-1 1001 2001}; do
		throttle
		log "memberlist N6: join flood, guided, from $root, up to ${BUDGET_N6:-200} runs"
		t=$OUT/raw/guided-n6-$root.txt
		(cd "$A" && DST_JOINFLOOD_REPORT=1 DST_JOINFLOOD_GUIDED=1 DST_JOINFLOOD_EACH=1 DST_JOINFLOOD_SEEDS=${BUDGET_N6:-200} \
			DST_JOINFLOOD_FIRST=$root DST_JOINFLOOD_EXTRA=upstream-meta-fits-packet \
			go test -tags dstbugs -count=1 -timeout 60m -run '^TestDSTJoinFlood$' -v . >"$t" 2>&1 || true)
		awk -v root=$root -v b=${BUDGET_N6:-200} '/ run [0-9]+(\/|:)/ && !found { n++ } /FAILED / && !found { found = n } END { printf "guided\tmemberlist.N6-create(join flood)\t%s\t\t\t%s:%s\truns=%d\n", b, root, found ? found : "-", n }' "$t" >"$OUT/raw/guided-n6-$root.rows"
	done
fi

# rare: the cells plain finds under 2% at the baseline, guided runs to the
# first find with memberlist's own runner (TestDSTGuided, guided arm), from
# 3 first seeds, $BUDGET runs (1000). RCELLS=a,b runs those.
RARE=${RCELLS:-fix-off:fix-meta-fits-packet,fix-off:fix-random-seq,fix-off:fix-retry-self-inc,fix-off:fix-user-msg-target,merge-ignores-dead-self}
if want rare; then
	for cell in ${RARE//,/ }; do
		rows=$OUT/raw/guided-rare-${cell//:/_}.rows
		rm -f "$rows"
		for root in ${MROOTS:-1 1001 2001}; do
			t=$OUT/raw/guided-rare-${cell//:/_}-$root.txt
			throttle
			log "memberlist guided $cell from $root, up to ${BUDGET:-1000} runs"
			(cd "$A" && DST_GUIDED_CELLS=$cell DST_GUIDED_FIRSTS=$root DST_GUIDED_ARMS=guided DST_GUIDED_RUNS=${BUDGET:-1000} \
				go test -tags dstbugs -count=1 -v -timeout 30m -run '^TestDSTGuided$' . >"$t" 2>&1 || true)
			awk -v c="$cell" -v root=$root -v b=${BUDGET:-1000} '/find at run [0-9]+/ && !f { match($0, /find at run [0-9]+/); f = substr($0, RSTART + 12, RLENGTH - 12) } / runs \([0-9]+ forks/ { match($0, /: [0-9]+ runs/); n = substr($0, RSTART + 2, RLENGTH - 7) } END { printf "guided\tmemberlist.%s\t%s\t\t\t%s:%s\tran=%s\n", c, b, root, f ? f : "-", n }' "$t" >>"$rows"
		done
	done
fi

if want regress; then
	tests='TestNodeStateInEvents|TestRefutationRacesUpdateAndLeave|TestStaleAckAfterRestart|TestReliableLostAfterStall|TestEventAfterShutdownWedgesNodeLock|TestUserMessageToReusedAddress|TestFallbackDialWithoutTimeout|TestFallbackAfterLongProbeTimeout|TestUpdateNodeMetaTooLargeForPacket|TestCreateAgainAfterMetaRefused|TestN6CreatePath|TestJoinInFlightAfterShutdown|TestC19DetectionAtLostIncarnation|TestC8LinksOfMovedNode|TestC19ChainedRevivalOneCycle|TestC19EndMutualSplit|TestN2MetaMasks|TestPushPullRefusedOnlyWhenFull|TestLogTemplate'
	throttle
	log "memberlist: scripted reproductions"
	(cd "$A" && go test -tags dstbugs -count=1 -json -timeout 15m -run "^($tests)\$" . >"$OUT/raw/regress.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "memberlist." "$OUT/raw/regress.json" | grep -v '/' >"$OUT/raw/regress.rows" || true
fi
finish "$OUT"
