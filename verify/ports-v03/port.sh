#!/bin/bash
# port.sh DIR [extra module dirs...]: apply port-v03.pl to every Go file importing go-dst-kit, fix dst.Call order, write DIR.work
P=$(cd "$(dirname "$0")" && pwd); d=$1; shift
cd $d
files=$(grep -rl 'prince776/go-dst-kit' --include='*.go' .)
perl -0pi $P/port-v03.pl $files
perl -pi -e 's/dst\.Call(\[[^\]]*\])?\(((?:[^,()]|\([^()]*\))+), ((?:[^,()]|\([^()]*\))+), (?=")/my($g,$a,$b)=($1,$2,$3); $a=~m{\bw\b|\.w$|World} && $b!~m{\.w$|World|^w$} ? "dst.Call$g($a, $b, " : "dst.Call$g($b, $a, "/ge' $files
{ printf 'go 1.25.0\n\nuse (\n\t%s\n' $d; for m in "$@" $P/kit; do printf '\t%s\n' $m; done; printf ')\n'; } > $d.work
git -C $d diff --stat | tail -1
