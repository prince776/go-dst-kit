#!/usr/bin/env python3
"""Compare a stage's verification run against the baseline.

    python3 verify/compare.py [--common] verify/results/<baseline> verify/results/<stage> [adopter...]

Reads every <adopter>/summary.tsv under both directories (rows as rows.py
writes them) and flags, per row id:

  plant       the new 95% Wilson interval lies entirely below the baseline's
              (bug-finding lost); also reported, not flagged: entirely above
  baseline    a sweep with no bug that passed every seed now fails some
  regression  any change of status (a test that showed its bug, or passed
              with its fix, no longer does; or a test that went missing)
  guided      runs to the find, averaged over the first seeds (a root not
              found counts as its budget), over twice the baseline's; or
              found from no root where the baseline found one
  perf        a value over 1.25 times the baseline's (reported for review:
              timing is noisy)

A row only in the baseline is flagged as missing (with --common, skipped:
for the noise floor, a few cells against the full baseline); a row only in the new run
is listed. Exit status 1 if anything is flagged.
"""

import math
import os
import sys
from collections import defaultdict


def wilson(k, n):
    if n == 0:
        return 0.0, 1.0
    z = 1.96
    p = k / n
    d = 1 + z * z / n
    mid = (p + z * z / (2 * n)) / d
    half = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / d
    return max(0.0, mid - half), min(1.0, mid + half)


def load(root, adopters):
    rows = {}
    for a in sorted(os.listdir(root)):
        p = os.path.join(root, a, "summary.tsv")
        if not os.path.isfile(p) or (adopters and a not in adopters):
            continue
        for line in open(p):
            f = line.rstrip("\n").split("\t")
            if len(f) < 7:
                f += [""] * (7 - len(f))
            kind, ident = f[0], f[1]
            key = (a, kind, ident)
            if kind == "guided":
                rows.setdefault(key, []).append(f)
            else:
                rows[key] = f
    return rows


def guided_mean(fs):
    total, found, n = 0.0, 0, 0
    for f in fs:
        budget = int(f[2] or 0)
        _, _, r = f[5].partition(":")
        n += 1
        if r and r != "-":
            total += int(r)
            found += 1
        else:
            total += budget
    return (total / n if n else 0.0), found, n


def pct(x):
    return f"{100 * x:.1f}%"


def main():
    args = [a for a in sys.argv[1:] if a != "--common"]
    common = "--common" in sys.argv
    base_dir, new_dir, adopters = args[0], args[1], set(args[2:])
    base, new = load(base_dir, adopters), load(new_dir, adopters)
    flags, notes, ok = [], [], 0
    for key in sorted(base):
        a, kind, ident = key
        b = base[key]
        if key not in new:
            if common:
                continue
            flags.append(f"MISSING     {a} {kind} {ident}")
            continue
        n = new[key]
        name = f"{a} {ident}"
        if kind in ("plant", "baseline"):
            bn, bk, nn, nk = int(b[2] or 0), int(b[3] or 0), int(n[2] or 0), int(n[3] or 0)
            blo, bhi = wilson(bk, bn)
            nlo, nhi = wilson(nk, nn)
            desc = f"{bk}/{bn} [{pct(blo)}, {pct(bhi)}] -> {nk}/{nn} [{pct(nlo)}, {pct(nhi)}]"
            if kind == "baseline":
                if bk == 0 and nk > 0:
                    flags.append(f"BASELINE    {name}: now fails with no bug: {desc}")
                elif nk > 0:
                    notes.append(f"baseline    {name}: fails with no bug in both: {desc}")
                else:
                    ok += 1
            elif nn == 0:
                flags.append(f"NO SEEDS    {name}: the new run has no seeds ({n[4]})")
            elif nhi < blo:
                flags.append(f"RATE DOWN   {name}: {desc}")
            elif nlo > bhi:
                notes.append(f"rate up     {name}: {desc}")
                ok += 1
            else:
                ok += 1
        elif kind == "regression":
            if b[4] != n[4]:
                flags.append(f"REGRESSION  {name}: {b[4]} -> {n[4]}")
            else:
                ok += 1
        elif kind == "guided":
            bm, bf, bc = guided_mean(b)
            nm, nf, nc = guided_mean(n)
            desc = (f"mean runs {bm:.0f} ({bf}/{bc} roots found: {' '.join(f[5] for f in b)}) -> "
                    f"{nm:.0f} ({nf}/{nc}: {' '.join(f[5] for f in n)})")
            if bf > 0 and nf == 0:
                flags.append(f"GUIDED LOST {name}: {desc}")
            elif bf > 0 and nm > 2 * bm:
                flags.append(f"GUIDED SLOW {name}: {desc}")
            else:
                ok += 1
                if bf == 0:
                    notes.append(f"guided      {name}: never found at the baseline either: {desc}")
        elif kind == "perf":
            bv, nv = float(b[4]), float(n[4])
            r = nv / bv if bv else float("inf")
            line = f"{name}: {bv:g} -> {nv:g} {b[6]} ({r:.2f}x)"
            if r > 1.25:
                flags.append(f"PERF        {line}")
            else:
                notes.append(f"perf        {line}")
                ok += 1
    for key in sorted(set(new) - set(base)):
        notes.append(f"new row     {key[0]} {key[1]} {key[2]}")
    for f in flags:
        print(f)
    if notes:
        print()
        for x in notes:
            print(x)
    print(f"\n{ok} rows within the baseline, {len(flags)} flagged")
    sys.exit(1 if flags else 0)


if __name__ == "__main__":
    main()
