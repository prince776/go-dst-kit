#!/bin/bash
H=$(cd "$(dirname "$0")" && pwd); C="$H/cell.sh raft $H/raft"
for c in none fix-off:candidate-check-unless-ahead fix-off:bootstrap-log-first fix-off:snapshot-boundary-fix fix-off:snapshot-fallback-needs-log fix-off:heartbeat-on-main-thread fix-off:transfer-send-stoppable fix-off:pipeline-close-on-abort fix-off:snapshot-install-rule7 fix-off:config-only-if-stored fix-off:snapshot-dir-synced fix-off:truncate-sets-last-log fix-off:removed-voter-campaigns fix-off:snapshot-read-error-fails fix-off:snapshot-index-only-advances; do
  $C raft.${c#fix-off:} TestDSTPhase3Sweep 999 VERIFY_CELL=$c
done
echo RAFT-DONE
