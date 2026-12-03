#!/bin/bash
H=$(cd "$(dirname "$0")" && pwd)
export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4
for k in ${KITS:-det 1173c5a}; do
  (cd $H/rd && $H/rdf-$k.test -test.run '^(TestNewSegmentDirSync|TestMergeOutputDurable|TestTornTailOpens|TestIteratorDuringMerge|TestCloseDuringMerge|TestBytesPerSync|TestUnfinishedMergeHint|TestKeyBufferAliasing)$' -test.v -test.timeout 60m -dst.bundle=off -dst.json=$H/out/rd.regress@$k.jsonl > $H/out/rd.regress@$k.txt 2>&1); echo "rd.regress@$k exit=$? $(grep -E '^--- ' $H/out/rd.regress@$k.txt | tr '\n' ' ')"
  (cd $H/rg && $H/rg-$k.test -test.run '^TestScripted' -test.v -test.timeout 60m -dst.bundle=off -dst.json=$H/out/rg.regress@$k.jsonl > $H/out/rg.regress@$k.txt 2>&1); echo "rg.regress@$k exit=$? $(grep -E '^--- ' $H/out/rg.regress@$k.txt | tr '\n' ' ')"
  (cd $H/rd && $H/rdf-$k.test -test.run '^TestDSTChecksCatchBugs$/^without-truncate-torn-tail$' -test.v -test.timeout 60m -dst.seeds=100 -dst.bundle=off -dst.json=$H/out/rd.plant-torn@$k.jsonl > $H/out/rd.plant-torn@$k.txt 2>&1); echo "rd.plant-torn@$k $(grep -E 'caught on|missed in|none by' $H/out/rd.plant-torn@$k.txt | head -2 | tr '\n' ' ')"
  (cd $H/rg && GUIDED_RATES=1 GUIDED_SEEDS=1000 GUIDED_PLANT=unfix:merge-syncs-newer-writes $H/rg-$k.test -test.run '^TestDSTGuidedRates$' -test.v -test.timeout 90m -dst.bundle=off -dst.json=$H/out/rg.G12@$k.jsonl > $H/out/rg.G12@$k.txt 2>&1); echo "rg.G12@$k $(grep -E 'of [0-9]+ failed' $H/out/rg.G12@$k.txt | head -2 | tr '\n' ' ')"
done
C="$H/cell.sh rdf $H/rd"
$C rd.none@crashes TestVerifyFindingSweep 1000 VERIFY_MIX=crashes VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe,merge-install-idempotent
$C rd.fixoff-install@crashes TestVerifyFindingSweep 1000 VERIFY_MIX=crashes VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe
$C rd.fixoff-dirremove@crashes TestVerifyFindingSweep 1000 VERIFY_MIX=crashes VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-install-idempotent
$C rd.none@kills TestVerifyFindingSweep 1000 VERIFY_MIX=kills VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe,merge-install-idempotent
$C rd.fixoff-install@kills TestVerifyFindingSweep 1000 VERIFY_MIX=kills VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe
$C rd.fixoff-dirremove@kills TestVerifyFindingSweep 1000 VERIFY_MIX=kills VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-install-idempotent
$C rd.diskerrors TestVerifyFindingSweep 300 VERIFY_MIX=diskerrors VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe,merge-install-idempotent
echo RD-DONE
