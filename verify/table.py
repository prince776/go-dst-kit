#!/usr/bin/env python3
"""Print a run's results as markdown tables.

    python3 verify/table.py verify/results/<label> [adopter...]

Per adopter: rate cells (failures / seeds, Wilson 95%), baselines,
regressions not passing as expected, guided runs-to-find per root, perf.
Also writes <label>/TABLE.md.
"""

import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from compare import wilson  # noqa: E402


def main():
    root, only = sys.argv[1], set(sys.argv[2:])
    out = []
    for a in sorted(os.listdir(root)):
        p = os.path.join(root, a, "summary.tsv")
        if not os.path.isfile(p) or (only and a not in only):
            continue
        rows = [l.rstrip("\n").split("\t") for l in open(p)]
        rows = [r + [""] * (7 - len(r)) for r in rows]
        out.append(f"\n## {a}\n")
        rate = [r for r in rows if r[0] in ("plant", "baseline")]
        if rate:
            out.append("| cell | failed / seeds | rate (95%) |\n|---|---|---|")
            for r in sorted(rate, key=lambda r: (r[0] != "baseline", r[1])):
                n, k = int(r[2] or 0), int(r[3] or 0)
                lo, hi = wilson(k, n)
                tag = " (no bug)" if r[0] == "baseline" else ""
                low = "  **<2%**" if r[0] == "plant" and n and k / n < 0.02 else ""
                out.append(f"| {r[1]}{tag} | {k}/{n} | {100*k/max(n,1):.1f}% [{100*lo:.1f}, {100*hi:.1f}]{low} |")
        reg = [r for r in rows if r[0] == "regression"]
        if reg:
            odd = [r for r in reg if r[4] not in ("pass", "on=pass off=fail")]
            out.append(f"\nRegressions: {len(reg)} ({len(reg) - len(odd)} as expected)" + (":" if odd else "."))
            for r in odd:
                out.append(f"- {r[1]}: {r[4]}")
        g = {}
        for r in rows:
            if r[0] == "guided":
                g.setdefault(r[1], []).append(r)
        if g:
            out.append("\n| guided find | budget | runs to find, by first seed |\n|---|---|---|")
            for k in sorted(g):
                out.append(f"| {k} | {g[k][0][2]} | {' '.join(r[5] for r in g[k])} |")
        perf = [r for r in rows if r[0] == "perf"]
        if perf:
            out.append("\n| perf | value | unit |\n|---|---|---|")
            for r in perf:
                out.append(f"| {r[1]} | {r[4]} | {r[6]} |")
    text = "\n".join(out).lstrip() + "\n"
    open(os.path.join(root, "TABLE.md"), "w").write(f"# {os.path.basename(root.rstrip('/'))}\n\n" + text)
    print(text)


if __name__ == "__main__":
    main()
