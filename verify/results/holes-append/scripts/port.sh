#!/bin/bash
# port.sh DIR: mechanical port of a stage-2 harness to the kit API at e81a77f (scratch copies only)
cd "$1"
for f in $(grep -l 'go-dst-kit' *.go internal/*/*.go 2>/dev/null); do
  perl -0pi -e '
    s/faults\.(Disk|Network|Gray)\.\.\./faults.$1()...$2/g;
    s/dsttest\.NeverCrash(?!\()/dsttest.NeverCrash()/g;
    s/(\w+)\.Simulated\(\)/dst.Simulated($1)/g;
    s/dsttest\.Sweep\((?!t, |tb, )/dsttest.Sweep(t, /g;
  ' $f
done
for f in $(grep -l 'go-dst-kit' *.go 2>/dev/null); do
  perl -0pi -e 's/dsttest\.AllFaults/dsttest.DefaultFaults()/g; s/dsttest\.Explore\((?!t, )/dsttest.Explore(t, /g; s/shrink\.Run\((?!t, )/shrink.Run(t, /g;' $f
done
for f in $(grep -l 'go-dst-kit' *.go 2>/dev/null); do
  perl -0pi -e 's/\b(w|world|mw|hw)\.Logf\(/dst.Logf($1, /g;' $f
done
