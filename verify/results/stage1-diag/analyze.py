import sys, collections, statistics as st
def stats(xs):
    s = sorted(xs)
    return f"mean {st.mean(xs):.2f}, median {st.median(xs)}, p10 {s[len(s)//10]}, p90 {s[9*len(s)//10]}, max {s[-1]}, zero {xs.count(0)}"
def hist(xs, cap=14):
    h = collections.Counter(min(x, cap) for x in xs)
    return " ".join(f"{k}{'+' if k == cap else ''}:{h[k]}" for k in sorted(h))
for side in ("old", "new"):
    rows = [l.rstrip("\n").split("\t") for l in open(f"{sys.argv[1]}/raft-phase3-{ {"old":"ae764e5","new":"9b7dbcd"}[side]}.tsv")][1:]
    kills = [int(r[4]) for r in rows]; power = [int(r[5]) for r in rows]; io = [int(r[6]) for r in rows]
    take = [k + p for k, p in zip(kills, power)]
    gray = sum(1 for r in rows if r[2]); comp = collections.Counter(c for r in rows if r[2] for c in r[2].split(","))
    failed = sum(r[1] == "true" for r in rows)
    cls = collections.Counter()
    for r in rows:
        for kv in filter(None, r[7].split(",")):
            k, v = kv.rsplit("=", 1); cls[k] += int(v)
    kind = collections.Counter("both" if k and p else "kill-only" if k else "power-only" if p else "none" for k, p in zip(kills, power))
    print(f"== {side}: {len(rows)} seeds, {failed} failed; gray (default timeouts) {gray}: {dict(sorted(comp.items()))}")
    print(f"   machine-taking actions/seed (kills+power-offs, mass members included): {stats(take)}")
    print(f"     dist: {hist(take)}")
    print(f"   kills/seed: {stats(kills)}")
    print(f"   power-offs/seed: {stats(power)}")
    print(f"   power lost inside I/O (separate): total {sum(io)}")
    print(f"   seeds by mix of actions: {dict(kind)}")
    if side == "old":
        ks = [float(r[3].split("=")[1]) for r in rows]
        print(f"   KillShare draw: =1 {sum(k == 1 for k in ks)}, =0 {sum(k == 0 for k in ks)}, between {sum(0 < k < 1 for k in ks)}")
    else:
        mix = collections.Counter(r[3] for r in rows)
        print(f"   on per seed: {dict(mix)}")
    print(f"   fault-log classes (totals): {', '.join(f'{k}={v}' for k, v in cls.most_common())}")
