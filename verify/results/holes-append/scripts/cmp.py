"""cmp.py [A B] : per cell, failing seeds on kit A vs kit B (default det vs 1173c5a), holes runs,
identical traces, and VERIFY-RACE marks among A's failing seeds (A = det, the marked e81a77f)."""
import json, sys, glob, os, re
H = os.path.join(os.path.dirname(os.path.abspath(__file__)), "out")
HOLE = "disk wrote a file back out of order (holes)"
A, B = (sys.argv[1], sys.argv[2]) if len(sys.argv) > 2 else ("det", "1173c5a")
def ld(p): return {r["seed"]: r for r in map(json.loads, open(p)) if r.get("kind") == "seed"}
def race(r): return any(k.startswith("VERIFY-RACE") for k in (r.get("coverage") or {}))
names = sorted(os.path.basename(p)[:-len(f"@{A}.jsonl")] for p in glob.glob(f"{H}/*@{A}.jsonl"))
print(f"cell\t{A} k/n (first)\t{B} k/n (first)\tholes runs {A}/{B}\tsame trace\tfails lost\tfails new\traced runs (all/failing) on {A}")
for n in names:
    try: a = ld(f"{H}/{n}@{A}.jsonl")
    except Exception: continue
    try: b = ld(f"{H}/{n}@{B}.jsonl")
    except Exception: b = {}
    f = lambda d: sorted(s for s, r in d.items() if r["outcome"] == "fail")
    fa, fb = f(a), f(b)
    h = lambda d: sum(1 for r in d.values() if (r.get("coverage") or {}).get(HOLE))
    same = sum(1 for s in a if s in b and a[s]["trace"] == b[s]["trace"])
    ra = [s for s, r in a.items() if race(r)]; rf = [s for s in fa if race(a[s])]
    print(f"{n}\t{len(fa)}/{len(a)} ({fa[0] if fa else '-'})\t{len(fb)}/{len(b)} ({fb[0] if fb else '-'})\t{h(a)}/{h(b)}\t{same}/{len(a)}\t{len(set(fa)-set(fb))}\t{len(set(fb)-set(fa))}\t{len(ra)}/{len(rf)} {rf[:8]}")
