"""Turn raw measurement outputs into summary rows (verify/<adopter>.sh calls it).

A row is tab-separated: kind, id, n, k, status, runs, note.

  plant       n seeds run, k of them failed (any failure: the baseline cell
              of the same sweep shows what failing with no bug looks like)
  baseline    the same, for a sweep with no bug (k must stay 0)
  regression  status: "pass"/"fail" for a test that checks both directions
              itself, or "on=pass off=fail" for a pair of runs
  guided      n is the budget per root; runs lists runs-to-find per root
              ("-" when not found in the budget), as root:runs
  perf        status is the value, note the unit

Subcommands print rows to stdout:

  dstbench OUT.json PREFIX          cells of a dstbench -out file
  explore ID BUDGET ROOT JSONL [RE] runs to the first failure (matching RE;
                                    "cov:MARKER": to the first run reaching it)
  sweep KIND ID JSONL [EXCLUDE]     failures in a -dst.json sweep, leaving out the
                                    comma-separated seeds EXCLUDE (known noise)
  gotest ID-PREFIX GOTEST.json      pass/fail per test of go test -json
  rate ID LOG RE                    a rate a test logs: RE has groups k, n
"""

import json
import re
import sys


def row(*f):
    print("\t".join(str(x) for x in f))


def dstbench(path, prefix):
    cells = json.load(open(path))
    for c in cells:
        bug = c["Bug"]
        if not bug:
            row("baseline", f"{prefix}{c['Test']}", c["Seeds"], c["Failures"], "", "", "")
            continue
        row("plant", f"{prefix}{bug}@{c['Test']}", c["Seeds"], c["Failures"], "", "",
            f"first={c['FirstFailure']}")


def explore(ident, budget, root, path, pattern=None):
    rx = re.compile(pattern) if pattern and not pattern.startswith("cov:") else None
    n, found = 0, "-"
    try:
        lines = open(path).readlines()
    except OSError:
        row("guided", ident, budget, "", "error", f"{root}:-", "no records")
        return
    for line in lines:
        r = json.loads(line)
        n += 1
        if pattern and pattern.startswith("cov:"):
            hit = any(k == pattern[4:] for k, v in (r.get("coverage") or {}).items() if v)
        else:
            hit = r.get("failed") and (rx is None or rx.search(r.get("error", "")))
        if hit:
            found = str(r["index"] + 1)
            break
    row("guided", ident, budget, "", "", f"{root}:{found}", f"ran={n}")


def sweep(kind, ident, path, exclude=""):
    skip = {int(x) for x in exclude.split(",") if x}
    n = k = 0
    first = 0
    try:
        lines = open(path).readlines()
    except OSError:
        row(kind, ident, 0, 0, "error", "", "no records")
        return
    for line in lines:
        r = json.loads(line)
        if r["seed"] in skip:
            continue
        n += 1
        if r.get("failed"):
            k += 1
            first = first or r["seed"]
    row(kind, ident, n, k, "", "", f"first={first}" + (f" excluded={len(lines) - n}" if skip else ""))


def gotest(prefix, path):
    status = {}
    for line in open(path):
        try:
            e = json.loads(line)
        except ValueError:
            continue
        t, a = e.get("Test"), e.get("Action")
        if t and a in ("pass", "fail", "skip"):
            status[t] = a
    for t in sorted(status):
        row("regression", prefix + t, "", "", status[t], "", "")


def rate(ident, path, pattern):
    rx = re.compile(pattern)
    for line in open(path):
        m = rx.search(line)
        if m:
            row("plant", ident, m.group("n"), m.group("k"), "", "", "")
            return
    row("plant", ident, 0, 0, "missing", "", "")


if __name__ == "__main__":
    cmd, args = sys.argv[1], sys.argv[2:]
    {"dstbench": dstbench, "explore": explore, "sweep": sweep, "gotest": gotest, "rate": rate}[cmd](*args)
