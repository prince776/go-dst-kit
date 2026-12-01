#!/usr/bin/env python3
"""Compare a stage's verification run against the baseline.

    python3 verify/compare.py [--common] verify/results/<baseline> verify/results/<stage> [adopter...]

Reads every <adopter>/summary.tsv under both directories (rows as rows.py
writes them) and flags, per row id:

  plant       a one-sided Fisher exact test that the new catch rate is lower
              than the baseline's: flagged at p < 0.01, warned at p < 0.05
              (and the other direction noted at p < 0.01). Then per adopter,
              in aggregate: every plant's catches summed before and after,
              the same test, so a drift spread over many cells shows up
              before any single cell flags. The expected number of false
              flags and warns for the number of cells is printed with them.
  baseline    a sweep with no bug that passed every seed now fails some
  regression  any change of status (a test that showed its bug, or passed
              with its fix, no longer does; or a test that went missing)
  guided      runs to the find, averaged over the first seeds (a root not
              found counts as its budget), over twice the baseline's; or
              found from no root where the baseline found one
  perf        a time over 1.25x the baseline's, a throughput under 1/1.25x,
              or a production overhead (ns over std) 5ns higher (for review:
              timing is noisy)

  excluded    a seed that fails an adopter's no-bug cell on either side is
              taken out of every rate cell of that adopter on both sides
              (n - 1, and k - 1 where that side's cell failed it), as
              pebble's noisy seeds are; the no-bug cell stays a row of its
              own. A seed's outcome per cell comes from the sibling
              directories <dir>-x<seed> (verify/exclude.sh), on both sides;
              a seed measured on one side only is not excluded (a range the
              other side doesn't cover: the noise floor's).
              A regression row whose run failed on such a seed is read the
              same way: <dir>/<adopter>/noise.tsv (row id, note naming the
              seed and its error) turns its change into a noise note. A
              guided find whose path starts at such a seed (path= in the
              row's note) isn't the cell's bug: it counts as not found, at
              the budget (the exploration stopped there), and that root is
              censored at that run on both sides: a find after it counts
              as not found too, so neither side explores further than the
              other could.

Wilson intervals are shown beside each rate. A row only in the baseline is flagged as missing (with --common, skipped:
for the noise floor, a few cells against the full baseline); a row only in the new run
is listed. Exit status 1 if anything is flagged.
"""

import math
import re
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


def _lchoose(n, k):
    return math.lgamma(n + 1) - math.lgamma(k + 1) - math.lgamma(n - k + 1)


def fisher_lower(kb, nb, kn, nn):
    """One-sided Fisher exact p-value that the new rate (kn/nn) is below the
    baseline's (kb/nb): P(X <= kn) for X hypergeometric with the margins."""
    K, N = kb + kn, nb + nn
    if nn == 0 or nb == 0:
        return 1.0
    lo = max(0, K - nb)
    denom = _lchoose(N, nn)
    p = 0.0
    for x in range(lo, min(kn, K) + 1):
        p += math.exp(_lchoose(K, x) + _lchoose(N - K, nn - x) - denom)
    return min(1.0, p)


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


def exclusions(root, adopters):
    """{adopter: {seed: {row id: failed}}} from root's siblings root-x<seed>."""
    out = defaultdict(dict)
    parent, base = os.path.split(os.path.normpath(root))
    for d in sorted(os.listdir(parent or ".")):
        if not d.startswith(base + "-x") or not d[len(base) + 2:].isdigit():
            continue
        seed = int(d[len(base) + 2:])
        for (a, kind, ident), f in load(os.path.join(parent, d), adopters).items():
            if kind == "plant":
                out[a].setdefault(seed, {})[ident] = int(f[3] or 0) > 0
    return out


def noise(root, adopters):
    """{(adopter, row id): note} from <root>/<adopter>/noise.tsv."""
    out = {}
    for a in sorted(os.listdir(root)):
        p = os.path.join(root, a, "noise.tsv")
        if os.path.isfile(p) and (not adopters or a in adopters):
            for line in open(p):
                ident, _, note = line.rstrip("\n").partition("\t")
                if ident:
                    out[(a, ident)] = note
    return out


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
    xb, xn = exclusions(base_dir, adopters), exclusions(new_dir, adopters)
    quiet = {**noise(base_dir, adopters), **noise(new_dir, adopters)}
    flags, warns, notes, ok, cells = [], [], [], 0, 0
    excluded = {}
    for a in sorted(set(xb) | set(xn)):
        both = sorted(set(xb.get(a, {})) & set(xn.get(a, {})))
        one = sorted(set(xb.get(a, {})) ^ set(xn.get(a, {})))
        if both:
            excluded[a] = both
        if one:
            notes.append(f"excluded?   {a}: seeds {' '.join(map(str, one))} measured on one side only: not excluded")
    agg = defaultdict(lambda: [0, 0, 0, 0])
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
            if kind == "plant":
                for seed in excluded.get(a, []):
                    fb, fn = xb[a][seed].get(ident), xn[a][seed].get(ident)
                    if fb is None and fn is None:
                        # a row the one-seed runs don't make (memberlist's
                        # reach rows, counted off the no-bug cell's coverage)
                        notes.append(f"excluded?   {name}: seed {seed} not measured for this row: not adjusted")
                        continue
                    if fb is None or fn is None:
                        flags.append(f"EXCLUSION   {name}: seed {seed}'s outcome not measured on both sides")
                        continue
                    if seed <= bn:
                        bn, bk = bn - 1, bk - fb
                    if seed <= nn:
                        nn, nk = nn - 1, nk - fn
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
            else:
                cells += 1
                agg[a][0] += bk; agg[a][1] += bn; agg[a][2] += nk; agg[a][3] += nn
                pd = fisher_lower(bk, bn, nk, nn)
                pu = fisher_lower(nk, nn, bk, bn)
                if pd < 0.01:
                    flags.append(f"RATE DOWN   {name}: p={pd:.4f}: {desc}")
                elif pd < 0.05:
                    warns.append(f"rate down?  {name}: p={pd:.3f}: {desc}")
                    ok += 1
                else:
                    ok += 1
                if pu < 0.01:
                    notes.append(f"rate up     {name}: p={pu:.4f}: {desc}")
        elif kind == "regression":
            if b[4] != n[4] and (a, ident) in quiet:
                notes.append(f"noise       {name}: {b[4]} -> {n[4]}: noise (excluded seed): {quiet[(a, ident)]}")
                ok += 1
            elif b[4] != n[4]:
                flags.append(f"REGRESSION  {name}: {b[4]} -> {n[4]}")
            else:
                ok += 1
        elif kind == "guided":
            cut = {}  # root -> the run at which either side met an excluded seed
            for side in (b, n):
                for f in side:
                    m = re.search(r"path=(\d+)", f[6])
                    root, _, run = f[5].partition(":")
                    if m and int(m.group(1)) in excluded.get(a, []):
                        notes.append(f"excluded    {name}: root {f[5]} found only excluded seed {m.group(1)}: "
                                     f"not found; root {root} censored at run {run}, both sides")
                        cut[root] = min(int(run), cut.get(root, int(run)))
                        f[5] = root + ":-"
            for side in (b, n):
                for f in side:
                    root, _, run = f[5].partition(":")
                    if root in cut and run not in ("", "-") and int(run) > cut[root]:
                        notes.append(f"censored    {name}: root {f[5]} is past run {cut[root]}: not found")
                        f[5] = root + ":-"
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
            if ident.endswith(".overhead"):
                # ns over std: near 0, so a ratio means nothing; flag 5ns more
                bad = nv - bv > 5
            elif "steps_per_s" in ident:
                bad = nv < bv / 1.25  # throughput: lower is worse
            else:
                bad = r > 1.25
            if bad:
                flags.append(f"PERF        {line}")
            else:
                notes.append(f"perf        {line}")
                ok += 1
    for key in sorted(set(new) - set(base)):
        notes.append(f"new row     {key[0]} {key[1]} {key[2]}")
    for a in sorted(agg):
        bk, bn, nk, nn = agg[a]
        if not bn or not nn:
            continue
        pd = fisher_lower(bk, bn, nk, nn)
        desc = f"{bk}/{bn} ({pct(bk / bn)}) -> {nk}/{nn} ({pct(nk / nn)}), p={pd:.4f}"
        if pd < 0.01:
            flags.append(f"SUITE DOWN  {a}: every plant's catches summed: {desc}")
        elif pd < 0.05:
            warns.append(f"suite down? {a}: every plant's catches summed: {desc}")
        else:
            notes.append(f"suite       {a}: every plant's catches summed: {desc}")
    for a in sorted(excluded):
        notes.insert(0, f"excluded    {a}: seeds {' '.join(map(str, excluded[a]))} (they fail the no-bug cell) "
                        f"taken out of every rate cell, both sides")
    for f in flags:
        print(f)
    if warns:
        print()
        for w in warns:
            print(w)
    if notes:
        print()
        for x in notes:
            print(x)
    print(f"\n{ok} rows within the baseline, {len(warns)} warned, {len(flags)} flagged")
    print(f"{cells} rate cells compared: by chance alone, expect about {0.01 * cells:.1f} flags (p < 0.01) "
          f"and {0.05 * cells:.1f} flags or warns (p < 0.05) even with nothing changed (fewer for cells "
          f"near 0% or 100%, where the exact test can't reach those p-values)")
    sys.exit(1 if flags else 0)


if __name__ == "__main__":
    main()
