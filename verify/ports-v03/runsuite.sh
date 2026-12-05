#!/bin/bash
# runsuite.sh NAME DIR [ROOTPKG]: the DST package once at 5 seeds (default and dstbugs builds), the other packages plainly.
P=$(cd "$(dirname "$0")" && pwd); n=$1 d=$2 root=${3:-.}
export GOTOOLCHAIN=go1.25.0 GOFLAGS= GOWORK=$P/$n.work
cd $d
for tg in "" dstbugs; do
  o=$P/out/$n${tg:+-$tg}.txt
  go test ${tg:+-tags $tg} -count=1 -timeout 40m $root -dst.seeds=5 -dst.bundle=off -v > $o 2>&1; e=$?
  echo "$n ${tg:-default} exit=$e fails: $(grep -E '^--- FAIL' $o | sed 's/--- FAIL: //; s/ (.*//' | tr '\n' ' ')"
done
others=$(go list ./... 2>/dev/null | grep -v "^$(go list $root)\$")
[ -n "$others" ] && { go test -count=1 -timeout 20m $others > $P/out/$n-others.txt 2>&1; echo "$n other packages exit=$? $(grep -E '^(FAIL|---)' $P/out/$n-others.txt | head -5 | tr '\n' ' ')"; }
