#!/bin/bash
export CGO_ENABLED=0
H=$(cd "$(dirname "$0")" && pwd); C="$H/cell.sh pb $H/pb"
$C pb.none TestDSTW1 300 VERIFY_FIXES=known DSTBUG=
for f in F1:blob-abort-after-finish F2:checklevels-iter-error F3:blob-rewrite-abort F7:background-backoff F9:checkpoint-flush-wal-after-capture F13:manifest-durable-before-marker,checkpoint-manifest-durable-before-marker; do
  $C pb.${f%%:*} TestDSTW1 300 VERIFY_FIXES=known-minus:${f#*:} DSTBUG=
done
echo PB-DONE
