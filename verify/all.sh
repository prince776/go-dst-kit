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
examples:$V/examples.sh @ plants regress
examples-guided:$V/examples.sh @ guided
diskqueue:$V/go-diskqueue.sh @
llmtor-1:env CHUNK=1/4 $V/llm-tor.sh @ plants
llmtor-2:env CHUNK=2/4 $V/llm-tor.sh @ plants
llmtor-3:env CHUNK=3/4 $V/llm-tor.sh @ plants
llmtor-4:env CHUNK=4/4 $V/llm-tor.sh @ plants
llmtor-rest:$V/llm-tor.sh @ guided regress
raft-1:env CHUNK=1/4 EXCEPT=compact-past-snapshot $V/raft.sh @ plants
raft-2:env CHUNK=2/4 EXCEPT=compact-past-snapshot $V/raft.sh @ plants
raft-3:env CHUNK=3/4 EXCEPT=compact-past-snapshot $V/raft.sh @ plants
raft-4:env CHUNK=4/4 EXCEPT=compact-past-snapshot $V/raft.sh @ plants
raft-compact:env ONLY=compact-past-snapshot SEEDS=500 $V/raft.sh @ plants
raft-rest:$V/raft.sh @ regress guided
raft-rare-1:env GCELLS=commit-previous-term,nonvoter-can-lead,fix-off:config-only-if-stored,fix-off:snapshot-install-rule7 RROOTS='1 5001 9001' $V/raft.sh @ guided
raft-rare-2:env GCELLS=config-change-before-noop,skip-prev-log-term,fix-off:candidate-check-unless-ahead,fix-off:truncate-sets-last-log RROOTS='1 5001 9001' $V/raft.sh @ guided
raft-rare-3:env GCELLS=lease-counts-nonvoters,fix-off:snapshot-boundary-fix,fix-off:snapshot-fallback-needs-log,fix-off:snapshot-index-only-advances RROOTS='1 5001 9001' $V/raft.sh @ guided
raft-rare-4:env GCELLS=two-changes-in-flight,fix-off:transfer-send-stoppable,fix-off:bootstrap-log-first RROOTS='1 5001 9001' $V/raft.sh @ guided
memberlist-1:env CHUNK=1/4 $V/memberlist.sh @ plants
memberlist-2:env CHUNK=2/4 $V/memberlist.sh @ plants
memberlist-3:env CHUNK=3/4 $V/memberlist.sh @ plants
memberlist-4:env CHUNK=4/4 $V/memberlist.sh @ plants
memberlist-regress:$V/memberlist.sh @ regress
memberlist-rare-1:env RCELLS=fix-off:fix-meta-fits-packet $V/memberlist.sh @ rare
memberlist-rare-2:env RCELLS=fix-off:fix-random-seq $V/memberlist.sh @ rare
memberlist-rare-3:env RCELLS=fix-off:fix-retry-self-inc $V/memberlist.sh @ rare
memberlist-rare-4:env RCELLS=fix-off:fix-user-msg-target $V/memberlist.sh @ rare
memberlist-rare-5:env RCELLS=merge-ignores-dead-self $V/memberlist.sh @ rare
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
pebble-rare-1:env RCELLS=checkpoint-wal-unflushed $V/pebble.sh @ rare
pebble-rare-2:env RCELLS=excise-ignores-efos $V/pebble.sh @ rare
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
	# SKIP_DONE=1: leave out jobs that already finished well for LABEL
	# (status "ok"; an older row without one counts if it ran over 5s)
	if [ -n "${SKIP_DONE:-}" ] && awk -F'\t' -v n="$name" '$1 == n && ($3 == "ok" || ($3 == "" && $2 > 5)) { f = 1 } END { exit !f }' \
		"$VERIFY/results/$LABEL/jobs.tsv" 2>/dev/null; then
		log "job $name: done already, skipped"
		continue
	fi
	cmd=${cmd/@/$COMMIT $LABEL} # "@" stands for "COMMIT LABEL"
	start=$(date +%s)
	log "job $name: $cmd"
	status=ok
	eval "$cmd" </dev/null || { status="exit $?"; log "job $name exited ${status#exit }"; }
	printf '%s\t%s\t%s\n' "$name" "$(($(date +%s) - start))" "$status" >>"$VERIFY/results/$LABEL/jobs.tsv"
	log "job $name took $(($(date +%s) - start))s"
done <<<"$JOBS"
