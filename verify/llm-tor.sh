#!/usr/bin/env bash
# LLM-Tor (fork, branch dst; never main or master), at its pinned commit, against the
# go-dst-kit commit under test.
#
#   verify/llm-tor.sh COMMIT LABEL [plants] [guided] [regress]
#
# plants   cells/llm-tor.dstbench.json: each re-inserted bug (dstbugs
#          tag, DSTBUG) on the sweeps that catch it most, $SEEDS seeds (300)
# guided   the rare bugs, guided exploration from 3 first seeds
# regress  the default build's suite of src/svc (the DST sweeps, which must
#          pass on the fixed service)
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2
shift 2
PARTS=" ${*:-plants guided regress} "
want() { [[ $PARTS == *" $1 "* ]]; }

KIT=$(kit_at "$COMMIT")
A=$(worktree "$HOME/projects/LLM-Tor" "${REF_LLMTOR:-$PIN_LLMTOR}" llmtor)
OUT=$(run_dir "$LABEL" llm-tor)
export GOWORK=$OUT/raw/go.work
gowork "$GOWORK" "$A" "$KIT"
meta "$OUT" kit "$(git -C "$KIT" rev-parse HEAD)"
meta "$OUT" adopter "$(git -C "$A" rev-parse HEAD)"

want plants && bench "$A" "$VERIFY/cells/llm-tor.dstbench.json" "${SEEDS:-300}" "$OUT/raw/plants" "llmtor."

if want guided; then
	rm -f "$OUT"/raw/guided*.rows
	for root in 1 100001 200001; do
		DSTBUG=token-spent-after-answer explore "$A" ./src/svc dstbugs TestDSTServiceFaults "${BUDGET:-1000}" $root "$OUT/raw/guided-token-spent-after-answer" llmtor.token-spent-after-answer
		DSTBUG=moderation-chunks-cut explore "$A" ./src/svc dstbugs TestDSTNoFaults "${BUDGET:-1000}" $root "$OUT/raw/guided-moderation-chunks-cut" llmtor.moderation-chunks-cut
	done
fi

if want regress; then
	throttle
	log "llm-tor: the default build's suite"
	(cd "$A" && go test -count=1 -json -timeout 15m ./src/svc >"$OUT/raw/regress.json" 2>&1 || true)
	python3 -I "$VERIFY/rows.py" gotest "llmtor." "$OUT/raw/regress.json" | grep -v '/' >"$OUT/raw/regress.rows" || true
fi
finish "$OUT"
