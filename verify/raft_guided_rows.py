#!/usr/bin/env python3
"""One guided row from a raft phase 4 log: raft_guided_rows.py CELL BUDGET ROOT LOG.

The find is the first failure not inconclusive ('first "<kind>": run N,
path P'); its path goes into the note, so compare.py can tell a find on an
excluded seed (one that fails the no-bug cell) from the cell's own."""
import re
import sys

cell, budget, root, log = sys.argv[1:]
found, ran, kind, path = "-", "", "", ""
for line in open(log):
    m = re.search(r'first "(.*)": run (\d+)(?:, path (\S+?),)?', line)
    if m and found == "-":
        found, kind, path = m.group(2), m.group(1), m.group(3) or ""
    m = re.search(r"guided \(by .*\): (\d+) runs", line)
    if m:
        ran = m.group(1)
note = f"ran={ran}"
if found != "-":
    note += (f" path={path}" if path else "") + f" kind={kind[:80]}"
print("\t".join(["guided", "raft." + cell, budget, "", "", f"{root}:{found}", note]))
