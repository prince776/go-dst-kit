#!/usr/bin/env bash
# measure-workers.sh SEEDS workers|inprocess: tutorial ch5's TestStore in
# worker processes or in the test's own (-dst.inprocess); prints wall, CPU
# (user+sys of the test and its workers) and the peak of the summed RSS of
# every test process, sampled every 0.2s. Linux (GNU time). The numbers on
# site/internals/execution.md come from it.
set -eu
seeds=$1 mode=$2
cd examples
go test -c -o /tmp/ch5.test ./tutorial/ch5 >/dev/null
extra=""; [ "$mode" = inprocess ] && extra=-dst.inprocess
peak=0
( while :; do s=$(ps -axo rss=,comm= | awk '$2 ~ /ch5.test/ {t+=$1} END {print t+0}'); [ "$s" -gt "$(cat /tmp/peak 2>/dev/null || echo 0)" ] && echo "$s" > /tmp/peak; sleep 0.2; done ) &
mon=$!
echo 0 > /tmp/peak
cd tutorial/ch5
start=$(date +%s.%N)
/usr/bin/time -f "%U %S" -o /tmp/cpu /tmp/ch5.test -test.run '^TestStore$' -test.count=1 -dst.seeds=$seeds -dst.bundle=off $extra > /tmp/out.txt 2>&1 || { tail -20 /tmp/out.txt; }
end=$(date +%s.%N)
kill $mon
read u s < /tmp/cpu
printf '%s seeds, %s: wall %.1fs, cpu %.1fs, peak rss %d MB\n' "$seeds" "$mode" "$(echo "$end - $start" | bc)" "$(echo "$u + $s" | bc)" $(( $(cat /tmp/peak) / 1024 ))
grep "seeds from" /tmp/out.txt | head -1
