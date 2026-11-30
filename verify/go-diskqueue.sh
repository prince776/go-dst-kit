#!/usr/bin/env bash
# go-diskqueue (fork, branch master), at its pinned commit, against the
# go-dst-kit commit under test.
#
#   verify/go-diskqueue.sh COMMIT LABEL [plants] [guided] [regress]
#
# plants   cells/go-diskqueue.dstbench.json: each re-inserted bug (dstbugs
#          tag, DSTBUG) on the sweeps that catch it most, $SEEDS seeds (3000)
# guided   the two rare bugs, guided exploration from 3 first seeds
# regress  the default build's whole suite (upstream's tests and the DST
#          sweeps, which must pass on the fixed queue)
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants guided regress} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
A=$(worktree "$HOME/projects/go-diskqueue" "${REF_DISKQUEUE:-$PIN_DISKQUEUE}" diskqueue)
OUT=$(run_dir "$LABEL" go-diskqueue)
export GOWORK=$OUT/raw/go.work
gowork "$GOWORK" "$A" "$KIT"
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
meta "$OUT" adopter "$(git -C "$A" rev-parse HEAD)"

want plants && bench "$A" "$VERIFY/cells/go-diskqueue.dstbench.json" "${SEEDS:-3000}" "$OUT/raw/plants" "diskqueue."

if want guided; then
	rm -f "$OUT"/raw/guided*.rows
	for root in 1 100001 200001; do
		DSTBUG=reuse-file-without-metadata explore "$A" . dstbugs TestDSTCrashes "${BUDGET:-1000}" $root "$OUT/raw/guided-reuse-file-without-metadata" diskqueue.reuse-file-without-metadata
		DSTBUG=reuse-file-after-read-error explore "$A" . dstbugs TestDSTConcurrentCrashes "${BUDGET:-1000}" $root "$OUT/raw/guided-reuse-file-after-read-error" diskqueue.reuse-file-after-read-error
	done
fi

if want regress; then
	throttle
	log "go-diskqueue: the default build's suite"
	(cd "$A" && go test -count=1 -json -timeout 15m . >"$OUT/raw/regress.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "diskqueue." "$OUT/raw/regress.json" | grep -v '/' >"$OUT/raw/regress.rows" || true
fi
finish "$OUT"
