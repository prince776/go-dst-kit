#!/bin/bash
# workers.sh BIN DIR LABEL: 300 seeds, default flags (worker processes); wall, peak summed RSS of BIN's processes (0.2s samples), load.
bin=$1 dir=$2 label=$3; out=$(dirname "$0")/res/workers-$label
name=$(basename $bin)
echo 0 > $out.peak
( while :; do s=$(ps -axo rss=,comm= | awk -v n="$name" '$2 ~ n"$" {t+=$1} END {print t+0}'); [ "$s" -gt "$(cat $out.peak)" ] && echo "$s" > $out.peak; sleep 0.2; done ) &
mon=$!
l0=$(uptime | sed 's/.*averages: //')
t0=$(python3 -c 'import time;print(time.time())')
(cd $dir && VERIFY_CELL=none $bin -test.run '^TestDSTPhase3Sweep$' -test.v -dst.seeds=300 -dst.bundle=off -dst.corpus=false > $out.txt 2>&1)
t1=$(python3 -c 'import time;print(time.time())')
kill $mon
printf '%s: wall %.1fs, peak summed rss %d MB, load at start %s, at end %s\n' "$label" "$(python3 -c "print($t1-$t0)")" $(( $(cat $out.peak) / 1024 )) "$l0" "$(uptime | sed 's/.*averages: //')"
grep -iE 'replaced|recycl|budget|worker' $out.txt | head -3
grep -E 'seeds from' $out.txt | head -1
