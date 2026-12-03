#!/bin/bash
H=$(cd "$(dirname "$0")" && pwd); C="$H/cell.sh dq $H/dq"
$C dq.base@TestDSTCrashes TestDSTCrashes 3000 DSTBUG=
$C dq.base@TestDSTConcurrentCrashes TestDSTConcurrentCrashes 3000 DSTBUG=
$C dq.rename-without-dir-sync@TestDSTCrashes TestDSTCrashes 3000 DSTBUG=rename-without-dir-sync
$C dq.rename-without-dir-sync@TestDSTConcurrentCrashes TestDSTConcurrentCrashes 3000 DSTBUG=rename-without-dir-sync
$C dq.close-without-fsync@TestDSTCrashes TestDSTCrashes 3000 DSTBUG=close-without-fsync
$C dq.reuse-file-without-metadata@TestDSTCrashes TestDSTCrashes 3000 DSTBUG=reuse-file-without-metadata
$C dq.reuse-file-after-read-error@TestDSTConcurrentCrashes TestDSTConcurrentCrashes 3000 DSTBUG=reuse-file-after-read-error
echo DQ-DONE
