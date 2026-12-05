#!/bin/bash
# runsim.sh NAME DIR PKGDIR: the simulation tests only (Test funcs in files that import dsttest), at 5 seeds, default and dstbugs builds.
P=$(cd "$(dirname "$0")" && pwd); n=$1 d=$2 pk=${3:-.}
export GOTOOLCHAIN=go1.25.0 GOFLAGS= GOWORK=$P/$n.work
[ "$n" = pebble ] && export CGO_ENABLED=0
cd $d/$pk
for tg in "" dstbugs; do
  files=$(grep -l 'go-dst-kit/dsttest"' *_test.go | while read f; do if [ -z "$tg" ] && head -3 $f | grep -q '^//go:build dstbugs'; then continue; fi; echo $f; done)
  tests=$(grep -h '^func Test' $files | sed 's/^func \(Test[A-Za-z0-9_]*\).*/\1/' | sort -u | paste -sd'|' -)
  o=$P/out/$n${tg:+-$tg}.txt
  echo "$(echo $tests | tr '|' '\n' | wc -l | tr -d ' ') tests" > $o
  go test ${tg:+-tags $tg} -count=1 -timeout 60m -run "^($tests)\$" . -dst.seeds=5 -dst.bundle=off -v >> $o 2>&1; e=$?
  echo "$n ${tg:-default} exit=$e $(sed -n 1p $o) fails: $(grep -E '^--- FAIL' $o | sed 's/--- FAIL: //; s/ (.*//' | tr '\n' ' ') $(grep -E '^(FAIL|ok)\s' $o | tr '\n' ' ')"
done
