#!/usr/bin/env python3
"""check-samples.py: every Go sample on the site is compiled code.

Fails if a page has a ```go block written inline (samples live in
snippets/ or examples/ and are included with <<< @/path#region), or if
an include names a file or region that doesn't exist. CI then vets the
snippets module and the examples, so each sample builds.

The README can't include a file, so its Go block carries a marker,
<!-- sample: snippets/PATH#REGION ... -->, on the line before it, and
must equal that region exactly."""
import pathlib, re, sys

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
for b in bad:
    print(b)
sys.exit(1 if bad else 0)
