#!/usr/bin/env python3
"""check-laws.py: the laws' bookkeeping.

A law is a bullet "//   - [id] ..." under a "// Verified:" line of a doc
comment. A test names the laws it proves in a "// Verifies: [id], [id]"
line of the comment above it (ids may run on to the next lines, up to
"// Fails if"). Fails if:

  - a law has no test naming it;
  - a test names a law no Verified list declares;
  - a law id is declared in two places (one guarantee has one home; two
    guarantees have two names), but for scripts/laws-allow.txt's
    "duplicate ID" lines;
  - a Test or Fuzz function has no Verifies line, but for the tests
    scripts/laws-allow.txt lists: a directory ("examples/": every test
    under it) or one test ("dsttest/path_test.go TestFork"). A new test
    states the law it proves, or is added there with the reason;
  - scripts/laws-allow.txt lists a test that now has a Verifies line, or
    is gone (the list only shrinks by itself being kept true).

  check-laws.py           check
  check-laws.py --list    also print every law with the tests naming it

Run it from anywhere; it needs only Python."""
import collections, pathlib, re, sys

root = pathlib.Path(__file__).resolve().parent.parent
SKIP = {".git", "node_modules", "third_party", "testdata", ".vitepress"}
ID = r"\[([a-z0-9][a-z0-9._-]*)\]"

laws = collections.defaultdict(list)      # id -> ["file:line"]
verifies = collections.defaultdict(list)  # id -> ["file:line Test"]
unmarked = []                             # (file, test)
tests = set()                             # (file, test)

for path in sorted(root.rglob("*.go")):
    rel = path.relative_to(root)
    if SKIP & set(rel.parts):
        continue
    lines = path.read_text(errors="replace").split("\n")
    in_verified = False
    for n, line in enumerate(lines, 1):
        s = line.strip()
        if re.match(r"//\s*Verified:\s*$", s):
            in_verified = True
            continue
        if in_verified:
            if not s.startswith("//"):
                in_verified = False
            elif m := re.match(r"//\s+-\s+" + ID, s):
                laws[m.group(1)].append(f"{rel}:{n}")
    if not path.name.endswith("_test.go"):
        continue
    for n, line in enumerate(lines):
        m = re.match(r"func ((?:Test|Fuzz)\w*)\(", line)
        if not m:
            continue
        name = m.group(1)
        tests.add((str(rel), name))
        top = n
        while top > 0 and lines[top - 1].startswith("//"):
            top -= 1
        found, i = False, top
        while i < n:
            if "Verifies:" in lines[i]:
                found = True
                part = lines[i].split("Verifies:", 1)[1]
                j = i + 1
                while j < n and not re.match(r"//\s*Fails if", lines[j]) and lines[j].strip() != "//" and j - i <= 3:
                    part += " " + lines[j]
                    j += 1
                for law in re.findall(ID, part):
                    verifies[law].append(f"{rel}:{n + 1} {name}")
            i += 1
        if not found:
            unmarked.append((str(rel), name))

allow_dirs, allow_tests, allow_dups = [], set(), set()
allow = root / "scripts" / "laws-allow.txt"
for line in allow.read_text().split("\n"):
    line = line.split("#", 1)[0].strip()
    if not line:
        continue
    f = line.split()
    if f[0] == "duplicate":
        allow_dups.add(f[1])
    elif len(f) == 1 and f[0].endswith("/"):
        allow_dirs.append(f[0])
    elif len(f) == 2:
        allow_tests.add((f[0], f[1]))
    else:
        sys.exit(f"scripts/laws-allow.txt: can't read {line!r}")

bad = []
for law in sorted(laws):
    if law not in verifies:
        bad.append(f"{laws[law][0]}: law [{law}] has no test naming it (// Verifies: [{law}])")
    if len(laws[law]) > 1 and law not in allow_dups:
        bad.append(f"{laws[law][0]}: law [{law}] is declared more than once: {', '.join(laws[law])}")
for law in sorted(verifies):
    if law not in laws:
        bad.append(f"{verifies[law][0]}: names [{law}], which no Verified list declares")
in_dir = lambda f: any(f.startswith(d) for d in allow_dirs)
for f, name in unmarked:
    if not in_dir(f) and (f, name) not in allow_tests:
        bad.append(f"{f}: {name} has no // Verifies: line (state its law, or list it in scripts/laws-allow.txt with the reason)")
unmarked_set = set(unmarked)
for f, name in sorted(allow_tests):
    if (f, name) not in tests:
        bad.append(f"scripts/laws-allow.txt: {f} {name} doesn't exist any more: remove the line")
    elif (f, name) not in unmarked_set:
        bad.append(f"scripts/laws-allow.txt: {f} {name} has a Verifies line now: remove the line")
for law in sorted(allow_dups):
    if len(laws.get(law, [])) < 2:
        bad.append(f"scripts/laws-allow.txt: [{law}] isn't declared twice any more: remove the line")

if "--list" in sys.argv:
    for law in sorted(laws):
        print(f"[{law}] {laws[law][0]}")
        for v in verifies.get(law, []):
            print(f"    {v}")
if bad:
    print("\n".join(bad))
    sys.exit(1)
listed = sum(1 for f, n in unmarked if (f, n) in allow_tests)
print(f"laws: {len(laws)} declared, each with a test; {len(tests)} tests, {len(tests) - len(unmarked)} naming a law, "
      f"{listed} listed in laws-allow.txt, {len(unmarked) - listed} under its directories")
