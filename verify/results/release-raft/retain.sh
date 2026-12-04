#!/bin/zsh
# retain.sh BIN DIR TEST: in-process retained heap per seed (inuse, sampled) between 40 and 160 seeds.
N=/private/tmp/claude-501/s/449177889581/scratchpad
bin=$1 dir=$2 test=$3
typeset -A v
for n in 40 160; do
  (cd $dir && GOMAXPROCS=1 $bin -test.run "^$test\$" -test.memprofile $N/prof/R_${test}_$(basename $dir)_$n.mem -test.memprofilerate 65536 -dst.inprocess -dst.parallel=1 -dst.seeds=$n -dst.keepgoing >/dev/null 2>&1)
  v[$n]=$(cd $N/perf && GOTOOLCHAIN=go1.25.0 go tool pprof -sample_index=inuse_space -top -nodecount=1 $bin $N/prof/R_${test}_$(basename $dir)_$n.mem 2>/dev/null | grep -o 'of [0-9.]*[kMG]B total' | awk '{x=$2; u=substr(x,length(x)-1); n=x+0; if(u=="kB")n/=1000; if(u=="GB")n*=1000; print n}')
done
python3 -c "print('%s: %.0f KB/seed (%.1f MB at 40, %.1f MB at 160)' % ('$test@$dir'.split('/')[-1], ($v[160]-$v[40])*1000/120, $v[40], $v[160]))"
