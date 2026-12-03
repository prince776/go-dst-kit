#!/bin/bash
H=$(cd "$(dirname "$0")" && pwd)
$H/rd2.sh > $H/rd2.log 2>&1
KITS="det2 1173c5a" $H/pb.sh > $H/pb.log 2>&1
KITS="det2 1173c5a" $H/raft.sh > $H/raft.log 2>&1
$H/ml.sh > $H/ml.log 2>&1
$H/lt.sh > $H/lt.log 2>&1
echo ALL-DONE > $H/all.done
