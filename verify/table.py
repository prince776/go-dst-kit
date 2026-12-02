#!/usr/bin/env python3
"""One row per original finding (INVENTORY "Original findings"), old kit
(ae764e5, the pins) vs new (5fa7b68, stage-2 refs).

    table.py [--guided]

Sources. Old: results/baseline (+ baseline-x<seed> exclusions), findings-old,
baseline + baseline-extra guided rows. New: (a) results/stage3 for raft and
memberlist (identical to 5fa7b68 seed for seed, results/final's identity
check), results/final for the rest; findings-new; final-guided*.
Methods: a fix-off/plant rate; b regression test; c new fix-off rate (300
seeds per side); e disk-error sweep signature; g guided runs-to-find
(4 roots x 1000); d not reproducible."""
import os, sys, json, re
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from compare import load, exclusions, fisher_lower

R = os.path.join(os.path.dirname(os.path.abspath(__file__)), "results")
GUIDED = "--guided" in sys.argv

def rows(*dirs):
    out = {}
    for d in dirs:
        p = os.path.join(R, d)
        if os.path.isdir(p):
            for (a, kind, ident), f in load(p, set()).items():
                if kind == "guided":
                    out.setdefault(("guided", ident), []).extend(f)
                else:
                    out[(kind, ident)] = f
    return out

OLD = rows("baseline", "findings-old", "baseline-extra")
for k, v in rows("baseline-nocgo").items():  # pebble, both sides nocgo
    OLD[k] = v
NEW = rows("e2", "findings-new", "e2-guided", "e2-guided-default")
for k, v in rows("e2-guided-rerun").items():  # a root killed by a stray pkill, rerun
    if k[0] == "guided":
        new = [r for r in v if len(r) >= 6 and r[5]]
        roots = {r[5].split(":")[0] for r in new}
        NEW[k] = [r for r in NEW.get(k, []) if r[5].split(":")[0] not in roots] + new
XO = {**exclusions(os.path.join(R, "baseline"), set())}
XN = {**exclusions(os.path.join(R, "e2"), set())}

def adjusted(side, ident):
    src, x = (OLD, XO) if side == "old" else (NEW, XN)
    f = None
    for kind in ("plant", "baseline"):
        f = f or src.get((kind, ident))
    if not f:
        return None
    n, k = int(f[2] or 0), int(f[3] or 0)
    a = ident.split(".")[0]
    a = {"diskqueue": "go-diskqueue", "llmtor": "llm-tor", "rosedb-guided": "rosedb"}.get(a, a)
    for seed, ids in sorted(x.get(a, {}).items()):
        other = (XN if side == "old" else XO).get(a, {}).get(seed)
        if other is None or ident not in ids or ident not in other:
            continue
        if seed <= n:
            n, k = n - 1, k - ids[ident]
    return k, n

def rate(ident):
    o, n = adjusted("old", ident), adjusted("new", ident)
    if o is None or n is None:
        return None
    p = fisher_lower(o[0], o[1], n[0], n[1])
    return o, n, p

def reg(test):
    o, n = OLD.get(("regression", test)), NEW.get(("regression", test))
    return (o[4] if o else "missing"), (n[4] if n else "missing")

def guided(cell):
    def side(src):
        g = src.get(("guided", cell))
        if not g:
            return None
        recs = g
        out = {}
        for r in recs:
            root, _, find = r[5].partition(":")
            out[root] = find
        return out
    return side(OLD), side(NEW)

ROWS = []
def add(adopter, fid, what, *ms):
    ROWS.append((adopter, fid, what, ms))

A = lambda ident: ("a", ident)
B = lambda test: ("b", test)
C = lambda ident: ("c", ident)
G = lambda cell: ("g", cell)
D = lambda why: ("d", why)
E = lambda sig: ("e", sig)

ph3 = lambda sw: f"raft.fix-off:{sw}@TestDSTPhase3Sweep"
raft = [
    ("6.1", "candidate-check-unless-ahead", "TestDSTStaleConfigStall", True),
    ("6.2", "bootstrap-log-first", "TestBootstrapCrash", True),
    ("6.11", "snapshot-boundary-fix", "TestSnapshotBoundaryScripted", True),
    ("6.12", "snapshot-fallback-needs-log", "TestSnapshotFallbackGap", True),
    ("6.13", "heartbeat-on-main-thread", None, False),
    ("6.14", "transfer-send-stoppable", None, True),
    ("6.16", "pipeline-close-on-abort", None, False),
    ("6.17", "snapshot-install-rule7", None, True),
    ("6.18", "config-only-if-stored", None, True),
    ("6.19", "snapshot-dir-synced", None, False),
    ("6.20", "truncate-sets-last-log", "TestRaft_FailedAppendAfterTruncationKeepsLastLogStored", True),
    ("6.21", "removed-voter-campaigns", "TestRaft_RemovedVoterWithNewestLogLetsClusterElect", True),
    ("6.22", "snapshot-read-error-fails", "TestFileSS_UnreadableMetaIsNotMissing", True),
    ("6.23", "snapshot-index-only-advances", "TestRaft_LocalSnapshotDoesNotRewindInstalledOne", True),
]
for fid, sw, test, g in raft:
    ms = [A(ph3(sw))] + ([B("raft." + test)] if test else []) + ([G(f"raft.fix-off:{sw}")] if g else [])
    add("raft", fid, sw, *ms)
add("raft", "6.3", "(upstream question, no fix)", D("no fix switch; not a safety bug"))
ROWS.sort(key=lambda r: [int(x) for x in r[1].split(".")] if r[0] == "raft" else [0])

for fid, test, sw in [("12.1", "TestNewSegmentDirSync", None), ("12.2", "TestMergeOutputDurable", None),
                      ("12.3", "TestTornTailOpens", "rosedb.without-truncate-torn-tail"), ("12.4", "TestIteratorDuringMerge", None),
                      ("12.5", "TestCloseDuringMerge", None), ("12.6", "TestBytesPerSync", None), ("12.7", "TestUnfinishedMergeHint", None)]:
    add("rosedb", fid, test, *([A(sw)] if sw else []), B("rosedb." + test))
for fid, sw in [("12.8", "merge-dir-remove-safe"), ("12.11", "merge-install-idempotent")]:
    add("rosedb", fid, sw, ("s", (fid, "crashes")), ("s", (fid, "kills")))
add("rosedb", "12.9", "Merge(true) reload failure serves a broken index", E("12.9"))
add("rosedb", "12.10", "WAL appends on after a failed fsync", E("12.10"))
add("rosedb", "13.1", "key buffer aliasing", B("rosedb.TestKeyBufferAliasing"))
add("rosedb", "G12", "merge-syncs-newer-writes", A("rosedb-guided.unfix:merge-syncs-newer-writes"), B("rosedb-guided.TestScriptedMergeSupersededUnsynced"))
add("rosedb", "G13", "data-dir-synced", B("rosedb-guided.TestScriptedDataDirSynced"))
add("rosedb", "G14", "merge-install-ordered", B("rosedb-guided.TestScriptedMergeInstallOrdered"))

for fid, cells in [("1", ["rename-without-dir-sync@TestDSTCrashes", "rename-without-dir-sync@TestDSTConcurrentCrashes"]),
                   ("2", ["close-without-fsync@TestDSTCrashes"]), ("3", ["reuse-file-without-metadata@TestDSTCrashes"]),
                   ("4 (#38)", ["read-past-rolled-file@TestDSTNoFaults", "read-past-rolled-file@TestDSTConcurrentNoFaults"]),
                   ("5", ["reuse-file-after-read-error@TestDSTConcurrentCrashes"])]:
    add("go-diskqueue", fid, cells[0].split("@")[0], *[A("diskqueue." + c) for c in cells])

for fid, cells in [("1", ["webhook-not-idempotent@TestDSTRedelivery", "webhook-not-idempotent@TestDSTEverything"]),
                   ("2", ["lost-update@TestDSTCrashesMidRequest", "lost-update@TestDSTEverything", "rotation-blind-write@TestDSTCrashesMidRequest"]),
                   ("3", ["issuance-retry-charged@TestDSTServiceFaults", "issuance-retry-charged@TestDSTEverything"]),
                   ("4", ["token-spent-after-answer@TestDSTServiceFaults"]),
                   ("5", ["prompt-not-hashed@TestDSTNoFaults", "prompt-not-hashed@TestDSTEverything"]),
                   ("6", ["hash-covers-abuse-tokens@TestDSTServiceFaults"]),
                   ("9", ["provider-error-saved@TestDSTServiceFaults", "provider-error-saved@TestDSTEverything"])]:
    add("LLM-Tor", fid, cells[0].split("@")[0], *[A("llmtor." + c) for c in cells])
add("LLM-Tor", "10", "moderation-chunks-cut", A("llmtor.moderation-chunks-cut@TestDSTNoFaults"), G("llmtor.moderation-chunks-cut"))
add("LLM-Tor", "7", "(open protocol decision)", D("no fix; open protocol decision"))
add("LLM-Tor", "8", "(found by reading)", D("found by reading; open"))
ROWS[-10:] = sorted(ROWS[-10:], key=lambda r: int(r[1]))

m = lambda sw: f"memberlist.fix-off:{sw}"
add("memberlist", "S1", "fix-node-state", A(m("fix-node-state")), B("memberlist.TestNodeStateInEvents"))
add("memberlist", "S2/S3", "fix-retry-self-inc", A(m("fix-retry-self-inc")), B("memberlist.TestRefutationRacesUpdateAndLeave"), G(m("fix-retry-self-inc")))
add("memberlist", "S4", "fix-random-seq", A(m("fix-random-seq")), B("memberlist.TestStaleAckAfterRestart"), G(m("fix-random-seq")))
add("memberlist", "S6", "data race (#306)", D("a data race: -race on the real World, not DST"))
add("memberlist", "S7", "fix-reliable-ack", C("memberlist.S7-reliable-drops-tail@no-ack-no-retry"), B("memberlist.TestReliableLostAfterStall"))
add("memberlist", "S10", "fix-s10-lock", B("memberlist.TestEventAfterShutdownWedgesNodeLock"))
add("memberlist", "N2", "incarnations not persisted (counted)", B("memberlist.TestN2MetaMasks"))
add("memberlist", "N3", "GossipToTheDeadTime doc gap", D("doc gap, no check"))
add("memberlist", "N4", "fix-user-msg-target", A(m("fix-user-msg-target")), B("memberlist.TestUserMessageToReusedAddress"), G(m("fix-user-msg-target")))
add("memberlist", "N5", "fix-fallback-deadline", B("memberlist.TestFallbackDialWithoutTimeout"))
add("memberlist", "N6", "fix-meta-fits-packet", A(m("fix-meta-fits-packet")), B("memberlist.TestUpdateNodeMetaTooLargeForPacket"), B("memberlist.TestCreateAgainAfterMetaRefused"), B("memberlist.TestN6CreatePath"), G(m("fix-meta-fits-packet")), G("memberlist.N6-create(join flood)"))
add("memberlist", "N7", "fix-join-in-flight", A(m("fix-join-in-flight")), B("memberlist.TestJoinInFlightAfterShutdown"))
add("memberlist", "#132", "fix-merge-refusal", A(m("fix-merge-refusal")))
add("memberlist", "#149", "fix-fallback-deadline (C17)", A(m("fix-fallback-deadline")), B("memberlist.TestFallbackAfterLongProbeTimeout"))
add("memberlist", "#217", "fix-join-after-leave", A(m("fix-join-after-leave")))
add("memberlist", "#312", "push-pull revives a gone node", B("memberlist.TestC19ChainedRevivalOneCycle"),
    A("memberlist.reach:#312: a lost node held alive again by a process that had held it dead or forgotten it"), G("memberlist.#312-mechanism"))

PT = {4: ["TestOpenAfterFailedManifestSyncLosesNothing"], 5: ["TestIngestAndExciseIsAtomicToReaders"],
      6: ["TestCheckpointAfterFailedOpen(off=empty)"], 8: ["TestExciseKeepsReferencedValueSizeBelowValueSize", "TestExciseThenCompactKeepsReferencedValueSizeBelowValueSize"],
      10: ["TestFailedFlushLeaksNoFile"], 11: ["TestFailedCheckpointLeaksNoFile"], 12: ["TestZombieMemtablesNeverNegative"],
      14: ["TestOpenErrorWaitsForCompactions"], 15: ["TestExciseKeepsDataOnReadError"], 16: ["TestFailedCheckpointMarkerLeaksNoFile"],
      17: ["TestMarkerMoveKeepsAMarker", "TestMarkerRemoveObsoleteKeepsAMarker"], 18: ["TestEFOSWaitHonorsContext"],
      19: ["TestCheckpointOfWALDirOpens"], 20: ["TestFailedFailoverOpenLeaksNoFile"], 21: ["TestFailoverRecoversAfterBothDirsFail"],
      22: ["TestEFOSGetReportsValueError"], 23: ["TestCompactionKeepsDataOnReadError"], 24: ["TestCatalogWriteErrorWritesNoDuplicate"],
      25: ["TestOpenDoesNotBuildOnAnUnsyncedManifest"], 26: ["TestCheckpointCatalogSurvivesReopens"],
      27: ["TestWALCorruptionInLastBlockIsReported", "TestWALTornTailStillOpens"], 29: ["TestManifestCorruptionIsReported", "TestManifestTornTailStillOpens"],
      30: ["TestCompactionElidingSingleDeleteReturnsReadError"], 31: ["TestFailedOpenClosesFailoverWAL"],
      32: ["TestTableStatsFinishWithCorruptBlobFile"], 33: ["TestBlobRewriteOfCorruptFileIsReported"], 34: ["TestFailedCatalogLoadLeaksNoFile"],
      35: ["TestCheckpointUnderWALFailoverHoldsAPrefix"], 36: ["TestCloseWithFailedManifestCloseLeaksNoFile"],
      37: ["TestCatalogMarkerErrorKeepsTheDBOpenable"], 38: ["TestCatalogCheckpointMarkerErrorLeaksNoFile"]}
PC = {1: "blob-abort-after-finish", 2: "checklevels-iter-error", 3: "blob-rewrite-abort", 7: "background-backoff",
      9: "checkpoint-flush-wal-after-capture", 13: "manifest-durable-before-marker (+checkpoint)"}
for i in range(1, 39):
    if i in PT:
        add("pebble", f"F{i}", PT[i][0], *[B("pebble." + t) for t in PT[i]])
    elif i in PC:
        add("pebble", f"F{i}", PC[i], C(f"pebble.F{i}-fix-off@TestDSTW1"))
    else:
        add("pebble", f"F{i}", "#6268 (no fix, masked)", D("no fix; masked"))
add("yamux", "1", "reset-is-not-eof", C("yamux.finding1-reset-reads-as-eof"), B("yamux.TestDSTFindingResetReadsAsEOF"))

S_SIG = {}  # rosedb 12.8/12.11 signature counts: {(fid, mix): (old k, n, new k, n)}
p = os.path.join(R, "rosedb-signatures.json")
if os.path.exists(p):
    S_SIG = {tuple(k.split("|")): v for k, v in json.load(open(p)).items()}
E_SIG = {}  # filled from the disk-error sweeps: {"12.9": (old k, n, new k, n), ...}
p = os.path.join(R, "diskerror-signatures.json")
if os.path.exists(p):
    E_SIG = json.load(open(p))

def fmt_rate(o, n, p):
    return f"{o[0]}/{o[1]}", f"{n[0]}/{n[1]}", p

def judge(ms):
    olds, news, verdicts, notes = [], [], [], []
    for kind, x in ms:
        if kind == "d":
            return [x], ["-"], "not reproducible", []
        if kind in "ac":
            r = rate(x)
            tag = x.split("@")[-1] if "@" in x else ""
            lbl = kind + (f"[{tag}]" if tag and kind == "a" and len([m for m in ms if m[0] == kind]) > 1 else "")
            if r is None:
                olds.append(f"{kind}: n/a"); news.append(f"{kind}: n/a"); verdicts.append("missing"); continue
            o, n, pv = r
            olds.append(f"{kind} {o[0]}/{o[1]}"); news.append(f"{kind} {n[0]}/{n[1]}")
            if o[0] == 0 and n[0] == 0:
                verdicts.append("zero-both")
            elif n[0] == 0:
                verdicts.append("NOT")
            elif pv < 0.05:
                verdicts.append(f"less({pv:.3g})")
            else:
                verdicts.append("caught")
        elif kind == "b":
            o, n = reg(x)
            short = x.split(".", 1)[1]
            olds.append(f"b {o}"); news.append(f"b {n}")
            good = lambda s: s == "pass" or s == "on=pass off=fail"
            if n == "missing":
                verdicts.append("missing")
            elif good(n):
                verdicts.append("caught")
            elif n == o:
                verdicts.append("same")
                notes.append(f"{short}: {n} on both kits")
            elif good(o):
                verdicts.append("NOT")
                notes.append(f"{short}: {o} -> {n}")
            else:
                verdicts.append("same")
                notes.append(f"{short}: {o} -> {n}")
        elif kind == "g":
            if not GUIDED:
                continue
            o, n = guided(x)
            def s(d):
                if not d:
                    return "n/a"
                f = [v for v in d.values()]
                return f"{sum(1 for v in f if v not in ('-', ''))}/{len(f)} roots"
            olds.append(f"g {s(o)}"); news.append(f"g {s(n)}")
            fo = sum(1 for v in (o or {}).values() if v not in ("-", ""))
            fn = sum(1 for v in (n or {}).values() if v not in ("-", ""))
            verdicts.append("caught" if fn else ("NOT" if fo else "zero-both"))
        elif kind == "s":
            v = S_SIG.get(x)
            if not v:
                olds.append("s n/a"); news.append("s n/a"); verdicts.append("missing"); continue
            p = fisher_lower(v[0], v[1], v[2], v[3])
            olds.append(f"sig[{x[1]}] {v[0]}/{v[1]}"); news.append(f"sig[{x[1]}] {v[2]}/{v[3]}")
            verdicts.append("zero-both" if v[0] == 0 and v[2] == 0 else "NOT" if v[2] == 0 else f"less({p:.3g})" if p < 0.05 else "caught")
        elif kind == "e":
            s = E_SIG.get(x)
            if not s:
                olds.append("e n/a"); news.append("e n/a"); verdicts.append("missing"); continue
            olds.append(f"e {s[0]}/{s[1]}"); news.append(f"e {s[2]}/{s[3]}")
            verdicts.append("caught" if s[2] else ("NOT" if s[0] else "zero-both"))
    return olds, news, combine(verdicts), notes

def combine(v):
    if not v:
        return "pending"
    if "NOT" in v and not any(x == "caught" or x.startswith("less") for x in v):
        return "NOT caught"
    less = [x for x in v if x.startswith("less")]
    if less:
        return f"caught-less (p={less[0][5:-1]})"
    if "caught" in v:
        return "caught" + (" (one check not)" if "NOT" in v else "")
    if "same" in v:
        return "caught (same as old)"
    if "missing" in v:
        return "missing"
    return "not caught on either kit"

out = ["| # | adopter | finding | how | old (ae764e5) | new (e275934) | verdict |", "|---|---|---|---|---|---|---|"]
issues = []
for i, (a, fid, what, ms) in enumerate(ROWS, 1):
    o, n, v, notes = judge(ms)
    how = "".join(sorted({{"s": "c"}.get(k, k) for k, _ in ms if GUIDED or k != "g"}, key="abcegd".index))
    out.append(f"| {i} | {a} | {fid} {what} | {how} | {'; '.join(o)} | {'; '.join(n)} | {v} |")
    if v not in ("caught", "not reproducible", "caught (same as old)"):
        issues.append(f"{a} {fid}: {v}; old {'; '.join(o)}; new {'; '.join(n)}" + (f" ({'; '.join(notes)})" if notes else ""))
print("\n".join(out))
print()
print("\n".join(issues))
