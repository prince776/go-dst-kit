#!/bin/bash
# cell.sh BIN DIR NAME TEST SEEDS [VAR=VAL...]: the cell on each kit in $KITS (default: det 1173c5a)
H=$(cd "$(dirname "$0")" && pwd)
bin=$1 dir=$2 name=$3 test=$4 seeds=$5; shift 5
export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4
for k in ${KITS:-det 1173c5a}; do
	while [ "$(df -g / | awk 'NR==2{print $4}')" -lt 3 ]; do echo "disk low; waiting"; sleep 60; done
	o=$H/out/$name@$k; rm -f $o.jsonl $o.marks; t0=$(date +%s)
	(cd $dir && env VERIFY_MARKLOG=$o.marks "$@" $H/$bin-$k.test -test.run "^$test\$" -test.timeout 120m -dst.seeds=$seeds -dst.first=${FIRST:-1} -dst.keepgoing -dst.corpus=false -dst.bundle=off -dst.json=$o.jsonl >$o.txt 2>&1)
	echo "$name@$k exit=$? seeds=$(grep -c '"kind":"seed"' $o.jsonl) fails=$(grep -c '"outcome":"fail"' $o.jsonl) $(( $(date +%s)-t0 ))s"
done
