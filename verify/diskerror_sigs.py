#!/usr/bin/env python3
"""rosedb 12.9 / 12.10 failure signatures in a disk-error sweep's records.
12.9: a quiet-run final check that read a key as missing (0) where a value
was due, in a run where a merge failed with a disk error.
12.10: durable writes lost across a crash (D/A) in a run where an fsync
failed with EIO.  Usage: diskerror_sigs.py OLD.jsonl NEW.jsonl"""
import json, re, sys
from compare import fisher_lower

def sigs(path):
    n = s9 = s10 = 0
    for r in map(json.loads, open(path)):
        n += 1
        if not r["failed"]:
            continue
        e, cov = r.get("error", ""), r.get("coverage", {})
        m = re.search(r"quiet run[^:]*: read \[([^\]]*)\], want \[([^\]]*)\]", e)
        if m and "merge failed with a disk error" in cov:
            got, want = m.group(1).split(), m.group(2).split()
            if any(g == "0" and w != "0" for g, w in zip(got, want)):
                s9 += 1
        if e.startswith("D/A after a crash") and "an fsync failed (EIO)" in cov:
            s10 += 1
    return n, s9, s10

o, nw = sigs(sys.argv[1]), sigs(sys.argv[2])
for name, i in (("12.9", 1), ("12.10", 2)):
    print(f"{name}: old {o[i]}/{o[0]}, new {nw[i]}/{nw[0]}, one-sided p={fisher_lower(o[i], o[0], nw[i], nw[0]):.3g}")
