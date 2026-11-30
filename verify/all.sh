#!/usr/bin/env bash
# The whole measurement of one go-dst-kit commit, as jobs of under about 15
# minutes each, run one after another (each waits for the machine's heavy
# test slots itself). Later stages run exactly this.
#
#   verify/all.sh COMMIT LABEL [job...]     # every job, or the ones named
#
# Then: python3 verify/compare.py verify/results/baseline verify/results/LABEL
source "$(dirname "$0")/lib.sh"
COMMIT=$(git -C "$KIT_REPO" rev-parse "$1^{commit}") LABEL=$2 # one commit for every job, even if the ref moves
shift 2
V=$VERIFY

JOBS="
examples:$V/examples.sh @
diskqueue:$V/go-diskqueue.sh @
llmtor-1:env CHUNK=1/4 $V/llm-tor.sh @ plants
llmtor-2:env CHUNK=2/4 $V/llm-tor.sh @ plants
llmtor-3:env CHUNK=3/4 $V/llm-tor.sh @ plants
llmtor-4:env CHUNK=4/4 $V/llm-tor.sh @ plants
llmtor-rest:$V/llm-tor.sh @ guided regress
raft-1:env CHUNK=1/3 $V/raft.sh @ plants
raft-2:env CHUNK=2/3 $V/raft.sh @ plants
raft-3:env CHUNK=3/3 $V/raft.sh @ plants
raft-rest:$V/raft.sh @ regress guided
memberlist-1:env CHUNK=1/4 $V/memberlist.sh @ plants
memberlist-2:env CHUNK=2/4 $V/memberlist.sh @ plants
memberlist-3:env CHUNK=3/4 $V/memberlist.sh @ plants
memberlist-4:env CHUNK=4/4 $V/memberlist.sh @ plants
memberlist-regress:$V/memberlist.sh @ regress
memberlist-312-1:env ROOTS312=1 ROOTSN6= $V/memberlist.sh @ guided
memberlist-312-501:env ROOTS312=501 ROOTSN6= $V/memberlist.sh @ guided
memberlist-312-1001:env ROOTS312=1001 ROOTSN6= $V/memberlist.sh @ guided
memberlist-n6-1:env ROOTS312= ROOTSN6=1 $V/memberlist.sh @ guided
memberlist-n6-1001:env ROOTS312= ROOTSN6=1001 $V/memberlist.sh @ guided
memberlist-n6-2001:env ROOTS312= ROOTSN6=2001 $V/memberlist.sh @ guided
pebble-1:env CHUNK=1/2 $V/pebble.sh @ plants
pebble-2:env CHUNK=2/2 $V/pebble.sh @ plants
pebble-regress:$V/pebble.sh @ regress
pebble-guided:$V/pebble.sh @ guided
rosedb-1:env CHUNK=1/2 $V/rosedb.sh @ plants
rosedb-2:env CHUNK=2/2 $V/rosedb.sh @ plants
rosedb-rest:$V/rosedb.sh @ rates regress
rosedb-guided-1:env GPLANTS='install-last-not-idempotent rotate-sync-deferred merged-next-segment-skipped' $V/rosedb.sh @ guided
rosedb-guided-2:env GPLANTS='torn-first-chunk-kept merge-hint-unsynced-multiseg unfix:merge-syncs-newer-writes' $V/rosedb.sh @ guided
perf:$V/perf.sh @
noise:$V/noise.sh @
"

want=" $* "
mkdir -p "$VERIFY/results/$LABEL"
while IFS= read -r line; do
	[ -n "$line" ] || continue
	name=${line%%:*} cmd=${line#*:}
	[ "$want" = "  " ] || [[ $want == *" $name "* ]] || continue
	cmd=${cmd/@/$COMMIT $LABEL} # "@" stands for "COMMIT LABEL"
	start=$(date +%s)
	log "job $name: $cmd"
	eval "$cmd" </dev/null || log "job $name exited $?"
	printf '%s\t%s\n' "$name" "$(($(date +%s) - start))" >>"$VERIFY/results/$LABEL/jobs.tsv"
	log "job $name took $(($(date +%s) - start))s"
done <<<"$JOBS"
