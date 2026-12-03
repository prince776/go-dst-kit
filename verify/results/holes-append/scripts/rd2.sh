#!/bin/bash
H=$(cd "$(dirname "$0")" && pwd)
export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4
k=det2
(cd $H/rd && VERIFY_MARKLOG=$H/out/rd.regress@$k.marks $H/rdf-$k.test -test.run '^(TestNewSegmentDirSync|TestMergeOutputDurable|TestTornTailOpens|TestIteratorDuringMerge|TestCloseDuringMerge|TestBytesPerSync|TestUnfinishedMergeHint|TestKeyBufferAliasing)$' -test.v -test.timeout 60m -dst.bundle=off > $H/out/rd.regress@$k.txt 2>&1); echo "rd.regress@$k exit=$? marks=$(cat $H/out/rd.regress@$k.marks 2>/dev/null | wc -l)"
(cd $H/rg && VERIFY_MARKLOG=$H/out/rg.regress@$k.marks $H/rg-$k.test -test.run '^TestScripted' -test.v -test.timeout 60m -dst.bundle=off > $H/out/rg.regress@$k.txt 2>&1); echo "rg.regress@$k exit=$? marks=$(cat $H/out/rg.regress@$k.marks 2>/dev/null | wc -l)"
(cd $H/rd && VERIFY_MARKLOG=$H/out/rd.plant-torn@$k.marks $H/rdf-$k.test -test.run '^TestDSTChecksCatchBugs$/^without-truncate-torn-tail$' -test.v -test.timeout 60m -dst.seeds=100 -dst.bundle=off > $H/out/rd.plant-torn@$k.txt 2>&1); echo "rd.plant-torn@$k marks=$(cat $H/out/rd.plant-torn@$k.marks 2>/dev/null | wc -l) $(grep -E 'caught on' $H/out/rd.plant-torn@$k.txt | head -1 | cut -c1-120)"
(cd $H/rg && VERIFY_MARKLOG=$H/out/rg.G12@$k.marks GUIDED_RATES=1 GUIDED_SEEDS=1000 GUIDED_PLANT=unfix:merge-syncs-newer-writes $H/rg-$k.test -test.run '^TestDSTGuidedRates$' -test.v -test.timeout 90m -dst.bundle=off > $H/out/rg.G12@$k.txt 2>&1); echo "rg.G12@$k marks=$(cat $H/out/rg.G12@$k.marks 2>/dev/null | wc -l) $(grep -E 'of [0-9]+ failed' $H/out/rg.G12@$k.txt | head -1 | cut -c1-120)"
C="$H/cell.sh rdf $H/rd"
KITS=det2 $C rd.diskerrors TestVerifyFindingSweep 300 VERIFY_MIX=diskerrors VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe,merge-install-idempotent
KITS="det2 1173c5a" $C rd.fixoff-install@crashes TestVerifyFindingSweep 1000 VERIFY_MIX=crashes VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe
KITS="det2 1173c5a" $C rd.fixoff-install@kills TestVerifyFindingSweep 1000 VERIFY_MIX=kills VERIFY_DSTFIX=segment-dir-sync,merge-sync,truncate-torn-tail,iterator-merge-safe,close-waits-merge,bytes-per-sync,merge-unfinished-discarded,merge-dir-remove-safe
echo RD-DONE
