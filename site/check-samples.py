#!/usr/bin/env python3
"""check-samples.py: every Go sample on the site is compiled code.

Fails if a page has a ```go block written inline (samples live in
snippets/ or examples/ and are included with <<< @/path#region), or if
an include names a file or region that doesn't exist. CI then vets the
snippets module and the examples, so each sample builds."""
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
for b in bad:
    print(b)
sys.exit(1 if bad else 0)
