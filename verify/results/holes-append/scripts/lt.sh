#!/bin/bash
H=$(cd "$(dirname "$0")" && pwd); C="$H/cell.sh lt $H/lt/src/svc"
for c in webhook-not-idempotent@TestDSTRedelivery webhook-not-idempotent@TestDSTEverything lost-update@TestDSTCrashesMidRequest lost-update@TestDSTEverything issuance-retry-charged@TestDSTServiceFaults issuance-retry-charged@TestDSTEverything token-spent-after-answer@TestDSTServiceFaults prompt-not-hashed@TestDSTNoFaults prompt-not-hashed@TestDSTEverything hash-covers-abuse-tokens@TestDSTServiceFaults provider-error-saved@TestDSTServiceFaults provider-error-saved@TestDSTEverything rotation-blind-write@TestDSTCrashesMidRequest moderation-chunks-cut@TestDSTNoFaults; do
  KITS=${KITS:-det2} $C lt.$c ${c#*@} 300 DSTBUG=${c%@*}
done
echo LT-DONE
