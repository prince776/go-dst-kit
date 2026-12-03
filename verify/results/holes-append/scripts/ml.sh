#!/bin/bash
H=$(cd "$(dirname "$0")" && pwd); export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4
k=${K:-det2}
for c in none fix-off:fix-random-seq fix-off:fix-node-state fix-off:fix-merge-refusal fix-off:fix-fallback-deadline fix-off:fix-join-after-leave fix-off:fix-retry-self-inc fix-off:fix-user-msg-target fix-off:fix-meta-fits-packet fix-off:fix-join-in-flight; do
  n=ml.${c#fix-off:}@$k; rm -f $H/out/$n.marks $H/out/$n.tsv
  (cd $H/ml && VERIFY_MARKLOG=$H/out/$n.marks DST_COMBINED=1 DST_COMBINED_NOSTOP=1 DST_COMBINED_CELLS=$c DST_COMBINED_SEEDS=200 DST_COMBINED_FIRST=1 DST_COMBINED_OUT=$H/out/$n.tsv $H/ml-$k.test -test.run '^TestDSTCombined$' -test.v -test.timeout 60m -dst.bundle=off > $H/out/$n.txt 2>&1)
  echo "$n marks=$(cat $H/out/$n.marks 2>/dev/null | wc -l | tr -d ' ') $(tail -n +2 $H/out/$n.tsv 2>/dev/null | head -3 | cut -c1-150 | tr '\n' ' ')"
done
n=ml.S7@$k; (cd $H/ml && VERIFY_MARKLOG=$H/out/$n.marks DST_PLANTS=reliable-drops-tail $H/ml-$k.test -test.run '^TestDSTChecksCatchBugs$/^no-ack-no-retry$' -test.v -test.timeout 60m -dst.seeds=300 -dst.bundle=off > $H/out/$n.txt 2>&1); echo "$n marks=$(cat $H/out/$n.marks 2>/dev/null | wc -l | tr -d ' ') $(grep -oE 'reliable-drops-tail: [0-9]+ of [0-9]+ seeds failed; first: seed [0-9]+' $H/out/$n.txt)"
n=ml.regress@$k; (cd $H/ml && VERIFY_MARKLOG=$H/out/$n.marks $H/ml-$k.test -test.run '^(TestNodeStateInEvents|TestRefutationRacesUpdateAndLeave|TestStaleAckAfterRestart|TestReliableLostAfterStall|TestEventAfterShutdownWedgesNodeLock|TestUserMessageToReusedAddress|TestFallbackDialWithoutTimeout|TestFallbackAfterLongProbeTimeout|TestUpdateNodeMetaTooLargeForPacket|TestCreateAgainAfterMetaRefused|TestN6CreatePath|TestJoinInFlightAfterShutdown|TestC19DetectionAtLostIncarnation|TestC8LinksOfMovedNode|TestC19ChainedRevivalOneCycle|TestC19EndMutualSplit|TestN2MetaMasks|TestPushPullRefusedOnlyWhenFull)$' -test.v -test.timeout 30m -dst.bundle=off > $H/out/$n.txt 2>&1); echo "$n marks=$(cat $H/out/$n.marks 2>/dev/null | wc -l | tr -d ' ') $(grep -cE '^--- PASS' $H/out/$n.txt) pass $(grep -E '^--- FAIL' $H/out/$n.txt | tr '\n' ' ')"
echo ML-DONE
