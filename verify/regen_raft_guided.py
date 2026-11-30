#!/usr/bin/env python3
"""Rebuild raft guided rows (with the find's path) from their phase 4 logs: regen.py LABEL..."""
import glob, os, re, subprocess, sys
V = os.path.dirname(os.path.abspath(__file__))
for label in sys.argv[1:]:
    R = f"{V}/results/{label}/raft/raw"
    cells = {}
    for log in glob.glob(f"{R}/guided-*-*.txt"):
        m = re.match(r"guided-(.+)-(\d+)\.txt$", os.path.basename(log))
        cells.setdefault(m.group(1), []).append((int(m.group(2)), log))
    for c, logs in sorted(cells.items()):
        cell = c.replace("_", ":")
        rows = [subprocess.run(["python3", "-I", f"{V}/raft_guided_rows.py", cell, "1000", str(r), log],
                               capture_output=True, text=True, check=True).stdout for r, log in sorted(logs)]
        open(f"{R}/guided-{c}.rows", "w").write("".join(rows))
        print(label, cell, " ".join(f"{l.split(chr(9))[5]}" for l in rows))
    out = sorted(set(l for p in glob.glob(f"{R}/*.rows") for l in open(p)))
    open(f"{V}/results/{label}/raft/summary.tsv", "w").write("".join(out))
