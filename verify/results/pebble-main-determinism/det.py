import json, glob, re, collections
O = "/private/tmp/claude-501/-Users-prince-projects/28e7dd8e-5f73-4020-992e-e1ad7c0aa47a/scratchpad/vt/pk/out"
PARKED = [53, 113, 150, 365, 430, 703, 956]
STALE = [7, 116, 243, 292, 297]
def load(pat):
    recs = collections.defaultdict(list)  # seed -> [(file, key)]
    broken = []
    for f in sorted(glob.glob(f"{O}/{pat}.jsonl")):
        txt = open(f[:-6] + ".txt", errors="replace").read()
        fatal = len(re.findall(r"^fatal error|SIGSEGV|SIGBUS", txt, re.M))
        rs = [json.loads(l) for l in open(f) if l.strip()]
        if fatal: broken.append((f.split("/")[-1], len(rs), fatal))
        for r in rs:
            recs[r["seed"]].append((r["trace"], r["failed"], (r.get("error") or "")[:160]))
    return recs, broken
arms = {"alone": "alone-*", "p4": "p4-*", "p1": "p1-*"}
data = {}
for a, pat in arms.items():
    recs, broken = load(pat)
    data[a] = recs
    div = {s: collections.Counter(v) for s, v in recs.items() if len(set(v)) > 1}
    n = sum(len(v) for v in recs.values())
    print(f"{a}: {n} records over {len(recs)} seeds; broken files {broken}; seeds with >1 outcome: {sorted(div)}")
    for s, c in sorted(div.items()):
        print(f"   seed {s}: " + "; ".join(f"{k}x {'FAIL '+e if fl else 'pass'} [{t}]" for (t, fl, e), k in c.most_common()))
print("parked seeds, all arms pooled:")
for s in PARKED:
    allv = collections.Counter(v for a in data for v in data[a].get(s, []))
    per = {a: len(data[a].get(s, [])) for a in data}
    print(f"   seed {s}: {per} distinct outcomes {len(allv)}: " + "; ".join(f"{k}x {'FAIL '+e if fl else 'pass'} [{t}]" for (t, fl, e), k in allv.most_common()))
pooled = collections.defaultdict(set)
for a in ("p4", "p1"):
    for s, v in data[a].items(): pooled[s] |= set(v)
cross = sorted(s for s, v in pooled.items() if len(v) > 1)
print(f"seeds 1-1000 with >1 outcome across p4+p1 pooled: {cross}")
for pat in ("gm-exec-*", "gm-inproc-*"):
    recs, broken = load(pat)
    crashed = {s: v for s, v in recs.items() if any("signal" in e or "crash" in e.lower() or "worker" in e for _, _, e in v)}
    print(f"{pat}: records {sum(len(v) for v in recs.values())}, fatal in output {broken}, crash-like records {sorted(crashed)}; stale seeds present: {[s for s in STALE if s in recs]}")
