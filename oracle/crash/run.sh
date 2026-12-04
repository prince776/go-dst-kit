#!/bin/bash
# The real-crash oracle, first cut: which crash shapes do real Linux file
# systems produce for unsynced writes? It answers for the kernel it runs
# on, with evidence, the questions the simulated disk's crash faults
# depend on (site/reference/fault-spec.md).
#
# For each file system configuration, and each way of the workload's
# (natural, range, commit: see workload.py), it runs workload.py on a
# file system mounted over dm-log-writes (which records every write the file system
# submits), then replays the log to every point, mounts what a crash
# there would leave (journal recovery included), and classifies it with
# check.py.
#
# The limit of the method: dm-log-writes replays PREFIXES of the block
# writes in the order the file system submitted them. It shows what the
# file system itself orders. It does not show what a drive that reorders
# or drops unflushed writes in its cache would add: a shape absent here
# may still happen on such a drive between two flushes.
#
# Needs root, dm-log-writes, losetup, mkfs.ext4, mkfs.xfs, mkfs.btrfs,
# gcc and git (to build xfstests' replay-log). GitHub's ubuntu-latest has
# all of them. usage: sudo ./run.sh [OUTDIR]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-/tmp/oracle-out}
work=/dev/shm/oracle
size_mb=400
mkdir -p "$out" "$work" /mnt/oracle /mnt/oracle-check
modprobe dm_log_writes

if [ ! -x "$work/replay-log" ]; then
  git clone -q --depth 1 https://git.kernel.org/pub/scm/fs/xfs/xfstests-dev.git "$work/xfstests" ||
    git clone -q --depth 1 https://github.com/kdave/xfstests.git "$work/xfstests"
  gcc -O1 -o "$work/replay-log" "$work/xfstests/src/log-writes/replay-log.c" "$work/xfstests/src/log-writes/log-writes.c" -I"$work/xfstests/src/log-writes"
fi
replay="$work/replay-log"

# How soon the flusher writes dirty pages back: a second, except in
# "commit" mode, where a journal commit must come first.
flusher() { echo "$1" > /proc/sys/vm/dirty_writeback_centisecs; echo "$1" > /proc/sys/vm/dirty_expire_centisecs; }

# name | mkfs command | mount options
settle=${ORACLE_SETTLE:-35}
configs=(
  "ext4-ordered|mkfs.ext4 -q -F|"
  "ext4-writeback|mkfs.ext4 -q -F|data=writeback"
  "ext4-nodelalloc|mkfs.ext4 -q -F|nodelalloc"
  "ext4-writeback-nodelalloc|mkfs.ext4 -q -F|data=writeback,nodelalloc"
  "xfs|mkfs.xfs -q -f|"
  "btrfs|mkfs.btrfs -q -f|"
)

cleanup() {
  umount /mnt/oracle 2>/dev/null || true
  umount /mnt/oracle-check 2>/dev/null || true
  dmsetup remove oracle-log 2>/dev/null || true
  losetup -D 2>/dev/null || true
}
trap cleanup EXIT

: > "$out/points.tsv"
for config in "${configs[@]}"; do
  IFS='|' read -r name mkfs opts <<< "$config"
  for mode in natural range commit; do
    cleanup
    truncate -s ${size_mb}M "$work/data.img"; truncate -s 2G "$work/log.img"
    data=$(losetup -f --show "$work/data.img"); log=$(losetup -f --show "$work/log.img")
    $mkfs "$data"
    sync
    cp --sparse=always "$work/data.img" "$work/base.img"   # mkfs's writes aren't in the log
    sectors=$(blockdev --getsz "$data")
    dmsetup create oracle-log --table "0 $sectors log-writes $data $log"
    mount ${opts:+-o "$opts"} /dev/mapper/oracle-log /mnt/oracle
    if [ "$mode" = commit ]; then flusher 700; else flusher 100; fi
    python3 "$here/workload.py" prep /mnt/oracle "$mode"
    # The page cache forgets the files, so the workload's one-page
    # writes are one-page folios, written back one by one.
    sync; echo 3 > /proc/sys/vm/drop_caches
    dmsetup message oracle-log 0 mark prep
    python3 "$here/workload.py" run /mnt/oracle "$mode" "$settle"
    dmsetup message oracle-log 0 mark end
    umount /mnt/oracle
    dmsetup remove oracle-log
    losetup -d "$data"

    "$replay" --log "$log" --find --end-mark prep | head -2; "$replay" --log "$log" --find --end-mark end | head -2
    first=$("$replay" --log "$log" --find --end-mark prep | awk -F@ '{print $1}' | tr -dc 0-9)
    last=$("$replay" --log "$log" --find --end-mark end | awk -F@ '{print $1}' | tr -dc 0-9)
    echo "$name $mode: log entries $first to $last"
    # The device as it was at "prep", then one entry at a time.
    cp --sparse=always "$work/base.img" "$work/replay.img"
    rdev=$(losetup -f --show "$work/replay.img")
    "$replay" --log "$log" --replay "$rdev" --limit "$first" > /dev/null
    step=$(( (last - first) / 600 + 1 ))   # at most about 600 crash points
    for ((n = first; n <= last; n += step)); do
      if (( n > first )); then
        "$replay" --log "$log" --replay "$rdev" --start-entry $((n - step)) --limit "$step" > /dev/null
      fi
      sync
      cp --sparse=always "$work/replay.img" "$work/crash.img"
      cdev=$(losetup -f --show "$work/crash.img")
      if mount ${opts:+-o "$opts"} "$cdev" /mnt/oracle-check 2> "$work/mount.err"; then
        IFS=$'\t' read -r shapes tree < <(python3 "$here/check.py" /mnt/oracle-check)
        umount /mnt/oracle-check
      else
        shapes="mount-failed"; tree="-"
        echo "$name $mode entry $n: $(head -c 300 "$work/mount.err")" >> "$out/mount-failures.txt"
      fi
      losetup -d "$cdev"
      printf '%s\t%s\t%d\t%s\t%s\n' "$name" "$mode" "$n" "$shapes" "$tree" >> "$out/points.tsv"
    done
    losetup -d "$rdev"; losetup -d "$log"
  done
done

python3 - "$out/points.tsv" > "$out/table.md" <<'PY'
import collections, re, sys
rows = [l.rstrip("\n").split("\t") for l in open(sys.argv[1])]
points, seen = collections.Counter(), collections.Counter()
shapes = ["(some overwrites)", "(some appends)", "(names)", "overwrite-reorder", "append-hole", "append-not-data", "append-not-prefix", "write-torn", "dir-reorder", "dir-rename-split", "synced-lost", "mount-failed"]
cols = []
for name, mode, n, found, tree in rows:
    col = f"{name} ({mode})"
    if col not in cols:
        cols.append(col)
    points[col] += 1
    for s in re.findall(r"\([^)]*\)|\S+", found):
        seen[(s, col)] += 1
print("| shape | " + " | ".join(cols) + " |")
print("|---|" + "---|" * len(cols))
print("| crash points checked | " + " | ".join(str(points[c]) for c in cols) + " |")
for s in shapes:
    print(f"| {s} | " + " | ".join(str(seen[(s, c)]) if seen[(s, c)] else "-" for c in cols) + " |")
PY
# The trees in the order the crash points gave them, repeats folded: one
# letter per 4K page of each file (see check.py).
awk -F'\t' '{k=$1" ("$2")"; if (k!=last) {print ""; print k":"; last=k; prev=""} if ($5!=prev) {print "  from entry "$3": "$5; prev=$5}}' "$out/points.tsv" > "$out/trees.txt"
{ echo "kernel: $(uname -r)"; echo "date: $(date -u +%F)"; echo; cat "$out/table.md"; echo
  echo "Each cell: how many crash points (prefixes of the block writes, in submission order) recovered to a tree with that shape."
  echo "Rows in brackets say how far the crash points got, not shapes: a shape row means little where they are empty."
  echo "Not covered: a drive cache reordering or dropping writes between flushes."
  echo; echo "The recovered trees, in crash-point order:"; echo; echo '```'; cat "$out/trees.txt"; echo '```'; } | tee "$out/result.md"
