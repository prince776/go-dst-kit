#!/usr/bin/env python3
"""diag/analyze.py BASE.tsv NEW.tsv: the diagnostic's numbers side by side."""
import collections, statistics as st, sys
def summary(p):
    rows = [l.rstrip("\n").split("\t") for l in open(p)][1:]
    k = [int(r[4]) for r in rows]; pw = [int(r[5]) for r in rows]; t = [a + b for a, b in zip(k, pw)]
    mix = collections.Counter("both" if a and b else "kill" if a else "power" if b else "none" for a, b in zip(k, pw))
    gray = collections.Counter(c for r in rows if r[2] for c in r[2].split(","))
    return {"seeds": len(rows), "failed": sum(r[1] == "true" for r in rows), "actions mean": round(st.mean(t), 2),
            "median": st.median(t), "p90": sorted(t)[9 * len(t) // 10], "none": t.count(0),
            "kill-only": mix["kill"], "power-only": mix["power"], "both": mix["both"],
            "gray on": sum(1 for r in rows if r[2]), **{f"{g} on": n for g, n in sorted(gray.items())}}
a, b = summary(sys.argv[1]), summary(sys.argv[2])
for key in a:
    print(f"{key:20} {a[key]!s:>8} {b.get(key, '-')!s:>8}")
