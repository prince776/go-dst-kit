#!/usr/bin/env bash
# nobug-seeds.sh LABEL ADOPTER-WORKTREE PKG TAGS SEEDS TEST...: every seed
# (1..SEEDS) on which each no-bug TEST fails, from a -dst.json sweep in the
# label's go.work, into results/LABEL/<adopter>/nobug/; prints the union.
# For exclude.sh when a no-bug cell fails more than one seed (dstbench keeps
# only the first). Adopter dir is the worktree's results name: set ADOPTER.
source "$(dirname "$0")/lib.sh"
LABEL=$1 A=$2 PKG=$3 TAGS=$4 N=$5
shift 5
OUT=$VERIFY/results/$LABEL/${ADOPTER:?set ADOPTER}
export GOWORK=$OUT/raw/go.work
mkdir -p "$OUT/nobug"
for t in "$@"; do
	sweep "$A" "$PKG" "$TAGS" "$t" "$N" "$OUT/nobug/$t" baseline "$ADOPTER.$t" >&2
done
python3 -I - "$OUT/nobug" <<-'PY'
	import glob, json, os, sys
	seeds = set()
	for p in glob.glob(os.path.join(sys.argv[1], "*.jsonl")):
	    for l in open(p):
	        r = json.loads(l)
	        if r.get("failed"):
	            seeds.add(r["seed"])
	print(" ".join(map(str, sorted(seeds))))
PY
