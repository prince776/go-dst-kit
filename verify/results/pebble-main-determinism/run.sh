#!/bin/bash
# Pebble on kit origin/main (7a1d888, has fix/halt + 0716f34), cgo, every fix (VERIFY_FIXES=known):
#  A: parked seeds 53 113 150 365 430 703 956 alone, 10x each
#  B: seeds 1-1000 in chunks of <=300, -dst.parallel=4, 10 reps
#  C: same, -dst.parallel=1, 10 reps
#  D: Guard Malloc, F7 off (the stale-release config), seeds 1-300 p1: 3 reps default exec, 3 reps -dst.inprocess
X=/private/tmp/claude-501/-Users-prince-projects/28e7dd8e-5f73-4020-992e-e1ad7c0aa47a/scratchpad/vt/pk
O=$X/out
export GOTOOLCHAIN=go1.25.0 GOMAXPROCS=4 GOFLAGS= GOTRACEBACK=all DSTBUG=
cd /private/tmp/claude-501/-Users-prince-projects/28e7dd8e-5f73-4020-992e-e1ad7c0aa47a/scratchpad/wt/pebble-edf2-main
others() { ps -axo pid=,ppid=,comm= | awk '$3 ~ /\.test$/ {print}' | while read p pp c; do pc=$(ps -o comm= -p $pp 2>/dev/null); case "$pc" in *.test) ;; *) case "$c" in *main.test) ;; *) echo $p;; esac;; esac; done | wc -l; }
throttle() { while [ "$(others)" -ge 2 ]; do sleep 15; done; }
( maxk=0; while [ ! -f $O/STOP ]; do k=$(ps -axo rss=,comm= | awk '$2 ~ /main\.test$/ {s+=$1} END{print s+0}'); [ $k -gt $maxk ] && { maxk=$k; echo $maxk > $O/maxrss_kb; }; sleep 3; done ) &
run() { local name=$1; shift; throttle
	VERIFY_FIXES=${FIXES:-known} $X/main.test -test.run '^TestDSTW1$' -test.timeout 60m -dst.keepgoing -dst.corpus=false -dst.json=$O/$name.jsonl "$@" >$O/$name.txt 2>&1
	echo "$name exit=$? records=$(wc -l <$O/$name.jsonl 2>/dev/null | tr -d ' ') fatal=$(grep -c '^fatal error\|SIGSEGV\|SIGBUS' $O/$name.txt) $(date +%T)"
}
echo "start $(date +%T)"
for s in 53 113 150 365 430 703 956; do for i in $(seq 1 10); do run alone-$s-$i -dst.seed=$s; done; done
for i in $(seq 1 10); do for c in "1 300" "301 300" "601 300" "901 100"; do set -- $c; run p4-$i-$1 -dst.first=$1 -dst.seeds=$2 -dst.parallel=4; done; done
for i in $(seq 1 10); do for c in "1 300" "301 300" "601 300" "901 100"; do set -- $c; run p1-$i-$1 -dst.first=$1 -dst.seeds=$2 -dst.parallel=1; done; done
export DYLD_INSERT_LIBRARIES=/usr/lib/libgmalloc.dylib
for i in 1 2 3; do FIXES=known-minus:background-backoff run gm-exec-$i -dst.first=1 -dst.seeds=300 -dst.parallel=1; done
for i in 1 2 3; do FIXES=known-minus:background-backoff run gm-inproc-$i -dst.first=1 -dst.seeds=300 -dst.parallel=1 -dst.inprocess; done
touch $O/STOP; echo "DONE $(date +%T) maxrss_kb=$(cat $O/maxrss_kb)"
