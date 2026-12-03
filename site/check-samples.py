#!/usr/bin/env python3
"""check-samples.py: every Go sample on the site is compiled code.

Fails if a page has a ```go block written inline (samples live in
snippets/ or examples/ and are included with <<< @/path#region), or if
an include names a file or region that doesn't exist. CI then vets the
snippets module and the examples, so each sample builds.

The README can't include a file, so its Go block carries a marker,
<!-- sample: snippets/PATH#REGION ... -->, on the line before it, and
must equal that region exactly.

  check-samples.py --recorded   also rerun every recorded output block and
                                compare it with what the code prints now
  check-samples.py --record     rerun them and rewrite the lines that changed
  check-samples.py --sync-compat  write reference/compatibility.md from
                                docs/compatibility.md (the two must agree)

A recorded block is a ```text block after a marker line,
<!-- recorded: DIR -->, DIR relative to the repository, or
<!-- recorded: DIR | COMMAND --> for a block that shows output only. Each
"$ " line in it is a command, run in DIR (a leading "dst" is the repository's cmd/dst;
"go install" lines are skipped); the lines after it are an excerpt of its
output: each must match a line of the output, in order ("..." lines and
lines left out are elisions; a line ending in "..." is cut short; a long
line may be wrapped onto more-indented lines). Lines are compared with leading space and
runs of spaces ignored, a "file_test.go:N: " prefix and the repository's
path dropped, and
wall-clock values masked (a sweep's "in 1.2s (343x)", a test's "(0.20s)",
a package's "ok ... 0.6s"), a bundle's temp dir before dst-bundles/
masked, and in a failing sweep's "N seeds from F: ... steps" line the
count, simulated time and steps masked (they follow the worker count: the
sweep stops starting seeds at its first failure); "…" in a page line
matches anything. A path
written ".../TestX/N" with "…" in a command is the bundle an earlier
command of the page printed."""
import os, pathlib, re, shutil, subprocess, sys, tempfile

site = pathlib.Path(__file__).resolve().parent
bad = []
for md in sorted(site.rglob("*.md")):
    if "node_modules" in md.parts or ".vitepress" in md.parts:
        continue
    text = md.read_text()
    for n, line in enumerate(text.splitlines(), 1):
        if re.match(r"\s*```go\b", line):
            bad.append(f"{md.relative_to(site)}:{n}: an inline Go block: put it in snippets/ and include it")
        m = re.match(r"\s*<<< @/(\S+?)(?:#(\S+))?(?:\{.*\})?\s*$", line)
        if not m:
            continue
        path, region = site / m.group(1), m.group(2)
        if not path.is_file():
            bad.append(f"{md.relative_to(site)}:{n}: {m.group(1)}: no such file")
            continue
        if region:
            src = path.read_text()
            if not re.search(rf"//\s*#region {re.escape(region)}\s*$", src, re.M) or \
               not re.search(rf"//\s*#endregion {re.escape(region)}\s*$", src, re.M):
                bad.append(f"{md.relative_to(site)}:{n}: {m.group(1)}: no region {region}")
readme = site.parent / "README.md"
lines = readme.read_text().splitlines()
samples = 0
for n, line in enumerate(lines, 1):
    m = re.match(r"<!-- sample: (\S+?)#(\S+)\b.*-->$", line)
    if not m:
        if re.match(r"\s*```go\b", line) and not (n > 1 and lines[n - 2].startswith("<!-- sample:")):
            bad.append(f"README.md:{n}: a Go block without a sample marker")
        continue
    samples += 1
    path, region = site / m.group(1), m.group(2)
    r = re.search(rf"^//\s*#region {re.escape(region)}\n(.*?)^//\s*#endregion {re.escape(region)}\s*$",
                  path.read_text() if path.is_file() else "", re.M | re.S)
    if not r:
        bad.append(f"README.md:{n}: {m.group(1)}: no region {region}")
        continue
    if n >= len(lines) or lines[n] != "```go":
        bad.append(f"README.md:{n}: the sample marker isn't followed by a Go block")
        continue
    end = lines.index("```", n + 1)
    if "\n".join(lines[n + 1:end]).rstrip() != r.group(1).rstrip():
        bad.append(f"README.md:{n + 1}: the Go block differs from {m.group(1)}#{region}: copy the region in")


# ---- recorded outputs ----

WALL = [
    (re.compile(r"simulated in [0-9.]+(?:ns|µs|us|ms|s|m[0-9.]*s|h[0-9m.]*s)? \([0-9]+x\)"), "simulated in <wall>"),
    (re.compile(r"^(--- (?:PASS|FAIL|SKIP): \S+) \([0-9.]+s\)"), r"\1 (<wall>)"),
    (re.compile(r"^((?:ok|FAIL)\s+\S+)\s+[0-9.]+s$"), r"\1 <wall>"),
]
PREFIX = re.compile(r"^\s*\S+_test\.go:[0-9]+: ")
# A bundle's directory: the temp dir before dst-bundles/ is the OS's
# (/var/folders/... on macOS, /tmp on Linux).
BUNDLES = re.compile(r"/\S*/dst-bundles/")
# A failing sweep's summary: it stops starting seeds at the first failure,
# so how many had started (and their simulated time and steps) follows
# the worker count and timing. Its first failing seed doesn't: every lower
# seed had started.
STOPPED = re.compile(r"^[0-9]+ (seeds? from [0-9]+:) \S+ simulated in <wall>, [0-9]+ steps$")


def norm(line, failing=False):
    """A line as compared: no file:line prefix, spaces collapsed, wall time
    and temp dirs masked, and a failing sweep's seed count."""
    line = " ".join(PREFIX.sub("", line).split())
    for rx, rep in WALL:
        line = rx.sub(rep, line)
    line = BUNDLES.sub("…/dst-bundles/", line)
    if failing:
        line = STOPPED.sub(r"… \1 … simulated in <wall>, … steps", line)
    return line


def shape(line):
    """A line with every number replaced: what --record matches a changed line by."""
    return re.sub(r"[0-9a-f]*[0-9][0-9a-f.]*", "#", norm(line))


def matches(page, out, failing=False):
    p = norm(page, failing)
    if p.endswith("..."):  # a line cut short
        p = p[:-3] + "…"
    if "…" not in p:
        return p == norm(out, failing)
    return re.fullmatch(".*?".join(re.escape(x) for x in p.split("…")), norm(out, failing)) is not None


def run_block(cmds, cwd, env, dstbin, bundles):
    """Runs a block's commands; returns [(command, excerpt lines, output
    lines)]. bundles collects the bundle directories the page's commands
    printed, for a later command's ".../TestX/N"."""
    out = []
    for cmd, excerpt in cmds:
        if cmd.startswith("go install "):
            out.append((cmd, excerpt, []))
            continue
        real = cmd
        if real.startswith("dst "):
            real = dstbin + real[3:]
        for m in re.finditer(r"/\S*…(/\S+)", cmd):
            dirs = [b for b in bundles if b.endswith(m.group(1))]
            if dirs:
                real = real.replace(m.group(0), dirs[-1])
        r = subprocess.run(["bash", "-c", real], cwd=cwd, env=env, capture_output=True, text=True, timeout=600)
        lines = (r.stdout + r.stderr).replace(str(site.parent) + "/", "").splitlines()
        bundles += re.findall(r"bundle: (\S+)", r.stdout + r.stderr)
        out.append((cmd, excerpt, lines))
    return out


def recorded(update):
    root = site.parent
    tmp = tempfile.mkdtemp(prefix="recorded-")
    env = dict(os.environ, TMPDIR=tmp, GOFLAGS="-count=1")  # every run fresh: a cached one names an old bundle
    dstbin = os.path.join(tmp, "dst")
    subprocess.run(["go", "build", "-o", dstbin, "./cmd/dst"], cwd=root, check=True)
    problems, changed = [], 0
    try:
        for md in sorted(site.rglob("*.md")):
            if "node_modules" in md.parts or ".vitepress" in md.parts:
                continue
            lines = md.read_text().splitlines()
            rel = md.relative_to(site)
            dirty, bundles = False, []
            for n, line in enumerate(lines):
                m = re.match(r"<!-- recorded: (\S+)(?: \| (.+?))? -->$", line)
                if not m:
                    continue
                start = n + 1
                if start >= len(lines) or lines[start] != "```text":
                    problems.append(f"{rel}:{n + 1}: the recorded marker isn't followed by a text block")
                    continue
                end = lines.index("```", start + 1)
                cmds = [(m.group(2), [])] if m.group(2) else []
                for i in range(start + 1, end):
                    if lines[i].startswith("$ "):
                        cmds.append((lines[i][2:], []))
                    elif cmds and lines[i].strip() not in ("", "...", "…"):
                        cmds[-1][1].append(i)
                for cmd, excerpt, out in run_block(cmds, root / m.group(1), env, dstbin, bundles):
                    failing = any(re.search(r"\bseed [0-9]+ failed", o) for o in out)
                    at = 0
                    skip = set()
                    for x, i in enumerate(excerpt):
                        if i in skip:
                            continue
                        j = next((k for k in range(at, len(out)) if matches(lines[i], out[k], failing)), None)
                        if j is not None:
                            at = j + 1
                            continue
                        # A long output line the page wraps: this line and its
                        # more-indented continuations, joined.
                        cont = []
                        for i2 in excerpt[x + 1:]:
                            if i2 != (cont[-1] if cont else i) + 1 or len(lines[i2]) - len(lines[i2].lstrip()) <= len(lines[i]) - len(lines[i].lstrip()):
                                break
                            cont.append(i2)
                        joined = None
                        for c in range(len(cont), 0, -1):
                            text = " ".join(lines[k].strip() for k in [i] + cont[:c])
                            j = next((k for k in range(at, len(out)) if matches(text, out[k], failing)), None)
                            if j is not None:
                                joined = (c, j)
                                break
                        if joined:
                            skip.update(cont[:joined[0]])
                            at = joined[1] + 1
                            continue
                        k = next((k for k in range(at, len(out)) if shape(out[k]) == shape(lines[i])), None)
                        where = f"{rel}:{i + 1} (the block at line {start + 1}, $ {cmd})"
                        if k is None:
                            problems.append(f"{where}: no line of the output matches\n    page: {lines[i].strip()}")
                            continue
                        now = PREFIX.sub("", out[k]).strip()
                        if update:
                            indent = lines[i][:len(lines[i]) - len(lines[i].lstrip())]
                            lines[i] = indent + now
                            dirty, changed = True, changed + 1
                        else:
                            problems.append(f"{where}: stale\n    page: {lines[i].strip()}\n    now:  {now}")
                        at = k + 1
            if dirty:
                md.write_text("\n".join(lines) + "\n")
    finally:
        shutil.rmtree(tmp, ignore_errors=True)
    if update:
        print(f"re-recorded {changed} lines")
    return problems


# The site's compatibility page is the repository's docs/compatibility.md
# with links made the site's: the two must agree (--sync-compat writes
# the site's from the repository's).
COMPAT_LINKS = [("](fault-model.md)", "](/reference/fault-model)"),
                ("`RELEASING.md` gives the order.", "[`RELEASING.md`](https://github.com/prince776/go-dst-kit/blob/main/RELEASING.md) gives the order.")]


def compat_for_site():
    text = (site.parent / "docs" / "compatibility.md").read_text()
    for a, b in COMPAT_LINKS:
        text = text.replace(a, b)
    return text


compat_site = site / "reference" / "compatibility.md"
if "--sync-compat" in sys.argv:
    compat_site.write_text(compat_for_site())
elif compat_site.read_text() != compat_for_site():
    bad.append("reference/compatibility.md differs from docs/compatibility.md (with the site's links): edit docs/compatibility.md, then check-samples.py --sync-compat")

if "--recorded" in sys.argv or "--record" in sys.argv:
    bad += recorded("--record" in sys.argv)
for b in bad:
    print(b)
sys.exit(1 if bad else 0)
