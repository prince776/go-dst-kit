#!/usr/bin/env python3
"""Seed-for-seed identity of two runs (same refs, two kit commits):
identical.py A B -- the fault-count diagnostic (every seed's row), raft's
dstbench cells (failures, first failure, per-feature on/fail counts) and
memberlist's combined-sweep cells (ran, failed, first, caught_by, never_reached)."""
import csv, glob, json, os, sys

a, b = sys.argv[1:3]
diffs = checked = 0

def report(what, x, y):
    global diffs
    diffs += 1
    print(f"DIFF {what}: {x!r} vs {y!r}")

# diagnostic
pa, pb = f"{a}/diag/raft-phase3.tsv", f"{b}/diag/raft-phase3.tsv"
if os.path.exists(pa) and os.path.exists(pb):
    ra, rb = open(pa).read().splitlines(), open(pb).read().splitlines()
    if len(ra) != len(rb):
        report("diag rows", len(ra), len(rb))
    for x, y in zip(ra, rb):
        checked += 1
        if x != y:
            report(f"diag seed {x.split()[0]}", x, y)
    print(f"diag: {len(rb)} rows compared")

# raft dstbench cells
for pb in sorted(glob.glob(f"{b}/raft/raw/plants*.json")):
    pa = pb.replace(b, a, 1)
    if not os.path.exists(pa):
        print(f"skip {os.path.basename(pb)}: not in {a}"); continue
    key = lambda c: (c["Bug"], c["Test"])
    ca = {key(c): c for c in json.load(open(pa))}
    n = 0
    for c in json.load(open(pb)):
        o = ca.get(key(c))
        if o is None:
            report(f"raft cell {key(c)}", None, "present"); continue
        n += 1
        for f in ("Seeds", "Failures", "FirstFailure", "Reached", "Features"):
            checked += 1
            if o.get(f) != c.get(f):
                report(f"raft {key(c)} {f}", o.get(f), c.get(f))
    print(f"raft {os.path.basename(pb)}: {n} cells compared")

# memberlist combined sweep cells
for pb in sorted(glob.glob(f"{b}/memberlist/raw/plants*.tsv")):
    pa = pb.replace(b, a, 1)
    if not os.path.exists(pa):
        print(f"skip {os.path.basename(pb)}: not in {a}"); continue
    rd = lambda p: {r["cell"]: r for r in csv.DictReader(open(p), delimiter="\t")}
    ma, mb = rd(pa), rd(pb)
    for cell, r in mb.items():
        o = ma.get(cell)
        if o is None:
            report(f"memberlist cell {cell}", None, "present"); continue
        for f in ("ran", "failed", "first", "caught_by", "never_reached"):
            checked += 1
            if o.get(f) != r.get(f):
                report(f"memberlist {cell} {f}", o.get(f), r.get(f))
    print(f"memberlist {os.path.basename(pb)}: {len(mb)} cells compared ({len(set(ma) - set(mb))} only in {a})")

print(f"{'IDENTICAL' if not diffs else 'DIFFERENT'}: {checked} values checked, {diffs} differ")
sys.exit(1 if diffs else 0)
