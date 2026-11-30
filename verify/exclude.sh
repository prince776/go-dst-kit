#!/usr/bin/env bash
# Seeds that fail an adopter's no-bug cell are taken out of every rate cell
# of that adopter, on both sides of a compare (as pebble's noisy seeds are):
# compare.py does the arithmetic, and this measures what it needs, each
# excluded seed's outcome in every cell, by running the adopter's plant part
# on that one seed into the label's sibling LABEL-xSEED.
#
#   verify/exclude.sh COMMIT LABEL ADOPTER [SEED...]
#
# Run it for both labels of a compare, with the same seeds (REF_* set as for
# the label's run). With no SEED, the seeds are the label's own no-bug
# failures, read from its dstbench JSON (one failure: its seed; more: name
# them). Adopters whose no-bug cell is not the plant cells' sweep minus the
# plant (rosedb: other tests; pebble: its NOISY list in pebble.sh) are not
# handled here.
source "$(dirname "$0")/lib.sh"
COMMIT=$1 LABEL=$2 ADOPTER=$3
shift 3
case $ADOPTER in
raft | memberlist | llm-tor) script=$VERIFY/$ADOPTER.sh ;;
go-diskqueue | diskqueue) script=$VERIFY/go-diskqueue.sh ADOPTER=go-diskqueue ;;
examples) script=$VERIFY/examples.sh ;;
*)
	echo "exclude.sh: $ADOPTER's no-bug cell is not its plant cells' sweep; not handled" >&2
	exit 2
	;;
esac
seeds=$*
if [ -z "$seeds" ]; then
	seeds=$(python3 -I - "$VERIFY/results/$LABEL/$ADOPTER/raw" <<-'EOF'
		import glob, json, os, sys
		out = set()
		files = glob.glob(os.path.join(sys.argv[1], "plants*.json"))
		if not files:
		    sys.exit(f"no dstbench JSON in {sys.argv[1]}: name the seeds")
		for p in files:
		    for c in json.load(open(p)):
		        if c["Bug"] or not c["Failures"]:
		            continue
		        if c["Failures"] > 1:
		            sys.exit(f"{p}: {c['Test']} fails {c['Failures']} seeds with no bug: name them")
		        out.add(c["FirstFailure"])  # sweeps run seeds 1..n in order
		print(" ".join(map(str, sorted(out))))
	EOF
	) || exit 1
fi
[ -z "$seeds" ] && { log "$ADOPTER at $LABEL: no no-bug failures"; exit 0; }
for s in $seeds; do
	log "$ADOPTER at $LABEL: seed $s in every cell"
	FIRST=$s SEEDS=1 "$script" "$COMMIT" "$LABEL-x$s" plants
done
