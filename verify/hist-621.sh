#!/usr/bin/env bash
# raft 6.21 history check (verification diagnostic): the seventh
# measurement's pair (raft 6b449d5, the commit that recorded "6.21 at run
# 742"; go-dst-kit abface0, main just before it), the original probe (phase
# 4 runner, fix-off:removed-voter-campaigns, root 1, 1000 runs, strike and
# fresh 0.5, steering by markers,states,progress as run24 did). If it finds 6.21, a coarse bisect of kit commits (first
# parent) from abface0 to ae764e5, raft fixed, at most 8 steps.
source "$(dirname "$0")/lib.sh"
OUT=$VERIFY/results/hist-621
mkdir -p "$OUT"
R=$(worktree "$HOME/projects/raft" 6b449d5 raft)
probe() { # kit-commit -> prints the run of the first failure, or "-"
	local k=$1 K w t
	K=$(kit_at "$k")
	w=$OUT/$k.work
	gowork "$w" "$R" "$K"
	t=$OUT/probe-$k${BY:+-$BY}.txt
	throttle
	log "probe at kit $k"
	(cd "$R" && GOWORK=$w DST_PHASE4=1 DST_PHASE4_CELLS=fix-off:removed-voter-campaigns DST_PHASE4_GUIDED_ONLY=1 DST_PHASE4_STOP=1 \
		DST_PHASE4_RUNS=1000 DST_PHASE4_SEED=1 DST_PHASE4_STRIKE=0.5 DST_PHASE4_FRESH=0.5 DST_PHASE4_BY=${BY:-markers,states,progress} \
		go test -tags dstbugs -count=1 -timeout 30m -run '^TestDSTPhase4$' -v . >"$t" 2>&1 || true)
	if grep -q "build failed\|setup failed" "$t"; then echo build; return; fi
	sed -n 's/.*first "\(.*\)": run \([0-9]*\),.*/\2 \1/p' "$t" | head -1 | awk '{print $1}' | grep . || echo -
}
first=$(probe abface0)
printf 'abface0\t%s\n' "$first" | tee -a "$OUT/steps.tsv"
if [ "$first" = - ] || [ "$first" = build ]; then
	log "the era's pair doesn't find 6.21 at root 1 in 1000 runs"
	exit 0
fi
commits=($(git -C "$KIT_REPO" rev-list --first-parent --reverse abface0..ae764e5 | cut -c1-7))
lo=-1 hi=$((${#commits[@]} - 1)) # commits[lo] (abface0 at -1) finds; commits[hi] (ae764e5) doesn't
for step in 1 2 3 4 5 6 7 8; do
	[ $((hi - lo)) -le 1 ] && break
	mid=$(((lo + hi) / 2))
	r=$(probe "${commits[$mid]}")
	printf '%s\t%s\n' "${commits[$mid]}" "$r" | tee -a "$OUT/steps.tsv"
	if [ "$r" = build ]; then log "raft 6b449d5 doesn't build at ${commits[$mid]}: stopping"; break; fi
	if [ "$r" = - ]; then hi=$mid; else lo=$mid; fi
done
last=abface0; [ $lo -ge 0 ] && last=${commits[$lo]}
echo "last found: $last; first not found: ${commits[$hi]}" | tee -a "$OUT/steps.tsv"
