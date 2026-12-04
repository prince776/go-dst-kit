#!/usr/bin/env python3
"""check-skills.py: every name a skill gives an agent exists.

For each skills/NAME/SKILL.md, and each reference file beside it
(skills/NAME/*.md), fails if:
  - its front matter's name isn't NAME, or it has no description;
  - a kit identifier it names (dst.Call, dsttest.Harness, h.Go, w.Sleep,
    Options.Points) is unknown to go doc;
  - a -dst.* flag isn't registered by dsttest;
  - a dst subcommand, or a flag given to one, doesn't exist; so for
    dstlint and dstmigrate flags;
  - a `go install`ed path isn't a command of the kit;
  - a site page it names (site page `guides/fakes`) is missing, or a
    "quoted" section after it isn't one of that page's headings;
  - a pointer at a page ($KIT/site/guides/fakes.md, or the site path
    /guides/fakes#anchor) names a page or heading that doesn't exist, or
    a SKILL.md has no "## Read when" section;
  - a reference file it links ([checklist](checklist.md)) is missing;
  - a JSON field it quotes (`"look_first"`) is in no record's struct
    tags, or a "schema" number isn't the records' schema;
  - a skill it names (skill `write-plant`) is missing;
  - a ```go complete block doesn't compile (go vet, with and without the
    dstbugs tag) in a module of its own that requires this kit.

Run it from anywhere; it needs Go."""
import os, pathlib, re, subprocess, sys, tempfile

root = pathlib.Path(__file__).resolve().parent.parent
bad = []
MOD = "github.com/prince776/go-dst-kit"


def sh(args, cwd=root):
    return subprocess.run(args, cwd=cwd, capture_output=True, text=True)


# ---- what exists ----
# Every public package of the core module, by its name (check is
# dsttest/check, faults fault/faults): what a skill writes as check.X.
pkgs = {}
for line in subprocess.run(["go", "list", "-f", "{{.Name}} {{.ImportPath}}", "./..."], cwd=root,
                           capture_output=True, text=True).stdout.split("\n"):
    if not line.strip():
        continue
    name, path = line.split()
    rel = path.removeprefix(MOD).lstrip("/")
    if name != "main" and rel and not rel.startswith(("internal", "cmd")) and "/internal/" not in rel:
        pkgs.setdefault(name, rel)
# The JSON fields a skill may quote ("look_first"): -dst.json's records,
# dst explain -json's, the bundle's and dstbench's, by their struct tags.
json_fields = set()
for g in [*(root / "cmd/dst").glob("*.go"), *(root / "cmd/dstbench").glob("*.go"), root / "dsttest/jsonout.go",
          *(root / "internal/bundle").glob("*.go")]:
    if not g.name.endswith("_test.go"):
        json_fields |= set(re.findall(r'json:"(\w+)', g.read_text()))
json_schema = re.search(r"JSONSchema = (\d+)", (root / "dsttest/jsonout.go").read_text()).group(1)
bare = {"Options": "dsttest", "Harness": "dsttest", "Point": "dsttest", "Plant": "dsttest", "World": "dst"}
recv = {"h": "dsttest.Harness", "w": "dst.World"}

dst_flags = {f for g in (root / "dsttest").glob("*.go") if not g.name.endswith("_test.go")
             for f in re.findall(r'flag\.\w+\("dst\.([a-z.]+)"', g.read_text())}

subcmds = {}  # dst subcommand -> its flags
for f in (root / "cmd/dst").glob("*.go"):
    if f.name.endswith("_test.go"):
        continue
    for m in re.finditer(r"^func (\w+)Cmd\(.*?(?=^func |\Z)", f.read_text(), re.M | re.S):
        subcmds[m.group(1)] = set(re.findall(r'fs\.\w+\("([\w.-]+)"', m.group(0)))


def help_flags(cmd):
    with tempfile.TemporaryDirectory() as d:
        # dstlint's Go floor is above the core's: let go pick its toolchain.
        env = dict(os.environ, GOTOOLCHAIN="auto")
        b = subprocess.run(["go", "build", "-o", d + "/x", "./cmd/" + cmd], cwd=root / "dstlint", capture_output=True, text=True, env=env)
        if b.returncode:
            bad.append(f"building {cmd}: {b.stderr.strip()}")
            return set()
        out = sh([d + "/x", "-h"])
    return set(re.findall(r"^\s+-([\w.-]+)", out.stdout + out.stderr, re.M))


tool_flags = {t: help_flags(t) for t in ("dstlint", "dstmigrate")}
skills = {p.parent.name for p in (root / "skills").glob("*/SKILL.md")}

doc_cache = {}


def go_doc(pkg, sym):
    key = (pkg, sym)
    if key not in doc_cache:
        doc_cache[key] = sh(["go", "doc", "./" + pkgs.get(pkg, pkg), sym]).returncode == 0
    return doc_cache[key]


def slug(h):
    """VitePress's anchor for a heading."""
    h = re.sub(r"[`*]", "", h).strip().lower()
    h = re.sub(r"[^\w]+", "-", h).strip("-")
    return "_" + h if h[:1].isdigit() else h


def raw_headings(page):
    return re.findall(r"^#{1,4}\s+(.*)$", page.read_text(), re.M)


def headings(page):
    return [re.sub(r"^\d+\.\s*", "", h).strip() for h in
            re.findall(r"^#{1,4}\s+(.*)$", page.read_text(), re.M)]


# ---- each skill ----
complete = []
for md in sorted((root / "skills").glob("*/*.md")):
    rel = md.relative_to(root)
    text = md.read_text()
    fm = re.match(r"---\n(.*?)\n---\n", text, re.S)
    if md.name == "SKILL.md" and (not fm or not re.search(rf"^name: {re.escape(md.parent.name)}$", fm.group(1), re.M)
                                  or not re.search(r"^description: \S", fm.group(1), re.M)):
        bad.append(f"{rel}: front matter needs name: {md.parent.name} and a description")
    # A reference file beside it, or another skill's ([x](checklist.md)).
    for m in re.finditer(r"\]\(((?:\.\./[\w-]+/)?[\w-]+\.md)(#[\w-]+)?\)", text):
        if not (md.parent / m.group(1)).is_file():
            bad.append(f"{rel}:{text[:m.start()].count(chr(10)) + 1}: {m.group(1)}: no such file beside it")
    if md.name == "SKILL.md" and not re.search(r"^## Read when", text, re.M):
        bad.append(f"{rel}: no \"## Read when\" section pointing at the pages for depth")
    # Pages as a user's project reaches them: $KIT/site/PATH.md, and the
    # site path (/PATH or /PATH#anchor).
    for m in re.finditer(r"\$KIT/site/([\w./-]+?\.md)", text):
        if not (root / "site" / m.group(1)).is_file():
            bad.append(f"{rel}:{text[:m.start()].count(chr(10)) + 1}: $KIT/site/{m.group(1)}: no such page")
    for m in re.finditer(r"\(/((?:guides|reference|internals|start|tutorial|case-studies)/[\w-]+|limits|related-work)(?:#([\w-]+))?\)", text):
        f = root / "site" / (m.group(1) + ".md")
        n = text[:m.start()].count("\n") + 1
        if not f.is_file():
            bad.append(f"{rel}:{n}: site path /{m.group(1)}: no such page")
        elif m.group(2) and m.group(2) not in {slug(h) for h in raw_headings(f)}:
            bad.append(f"{rel}:{n}: /{m.group(1)}#{m.group(2)}: no such heading")
    for m in re.finditer(r"^```go complete\n(.*?)^```", text, re.M | re.S):
        complete.append((rel, text[:m.start()].count("\n") + 2, m.group(1)))
    # The code: spans and fenced blocks, each with its line.
    codes = [(text[:m.start()].count("\n") + 1, m.group(1)) for m in re.finditer(r"^```\w*[^\n]*\n(.*?)^```", text, re.M | re.S)]
    prose = re.sub(r"^```.*?^```", lambda m: "\n" * m.group(0).count("\n"), text, flags=re.M | re.S)
    codes += [(prose[:m.start()].count("\n") + 1, " ".join(m.group(1).split()))
              for m in re.finditer(r"`([^`]+)`", prose) if "\n\n" not in m.group(1)]
    for n, code in codes:
        where = f"{rel}:{n}"
        for m in re.finditer(r"(?<![\w.])([a-z]\w*)\.([A-Z]\w*)(?:\.([A-Z]\w*))?", code):
            p, sym, meth = m.groups()
            if p in recv:
                pkg, typ = recv[p].split(".")
                sym, meth = typ, sym
            elif p in pkgs:
                pkg = p
            else:
                continue
            full = sym + ("." + meth if meth else "")
            if not go_doc(pkg, full):
                bad.append(f"{where}: {m.group(0)}: go doc ./{pkgs.get(pkg, pkg)} {full} knows no such name")
        for m in re.finditer(r"(?<![\w.])(Options|Harness|Point|Plant|World)\.([A-Z]\w*)", code):
            if not go_doc(bare[m.group(1)], m.group(1) + "." + m.group(2)):
                bad.append(f"{where}: {m.group(0)}: no such field or method")
        for m in re.finditer(r"-dst\.([a-z][a-z.]*[a-z])", code):
            if m.group(1) not in dst_flags:
                bad.append(f"{where}: -dst.{m.group(1)}: dsttest registers no such flag")
        for m in re.finditer(r"(?<![\w/-])dst (\w+)((?: +[^ `]+)*)", code):
            sub, rest = m.group(1), m.group(2)
            if sub not in subcmds:
                bad.append(f"{where}: dst {sub}: no such subcommand")
                continue
            for fl in re.findall(r"(?<!\S)-([a-z][\w.-]*)", rest):
                if fl not in subcmds[sub]:
                    bad.append(f"{where}: dst {sub} -{fl}: no such flag")
        for tool, flags in tool_flags.items():
            for m in re.finditer(rf"(?<![\w/-]){tool}((?: +[^ `]+)*)", code):
                for fl in re.findall(r"(?<!\S)-([a-z][\w.-]*)", m.group(1)):
                    if fl not in flags:
                        bad.append(f"{where}: {tool} -{fl}: no such flag")
        for m in re.finditer(rf"go install {re.escape(MOD)}/(\S+)@", code):
            d = root / m.group(1)
            if not any(re.search(r"^package main$", f.read_text(), re.M) for f in d.glob("*.go")):
                bad.append(f"{where}: {m.group(1)}: not a command of the kit")
    # Site pages and skills named in the prose, each paragraph at a time.
    for para in re.split(r"\n\s*\n", prose):
        n = prose[:prose.find(para)].count("\n") + 1
        for m in re.finditer(r"site pages? `([\w/-]+)`(?:\s*(?:to|and)\s*`([\w/-]+)`)?", para):
            for page in filter(None, m.groups()):
                f = root / "site" / (page + ".md")
                if not f.is_file():
                    bad.append(f"{rel}:{n}: site page {page}: no such page")
                    continue
                after = para[m.end():m.end() + 80]
                q = re.match(r'[^."]{0,30}"([^"]+)"', after)
                sec = " ".join(q.group(1).split()) if q else ""
                if q and not any(h.startswith(sec.split(":")[0]) for h in headings(f)):
                    bad.append(f'{rel}:{n}: site page {page} has no section "{sec}"')
        # In a paragraph about JSON output, a quoted name is a field.
        if re.search(r"json", para, re.I):
            for m in re.finditer(r'`"([a-z][a-z_]*)"', para):
                if m.group(1) not in json_fields:
                    bad.append(f'{rel}:{n}: "{m.group(1)}": no JSON record has this field')
        for m in re.finditer(r'"schema"`?\D{0,12}(\d+)', para):
            if m.group(1) != json_schema:
                bad.append(f'{rel}:{n}: "schema" {m.group(1)}: the records are schema {json_schema}')
        for m in re.finditer(r"skills? `([\w-]+)`", para):
            if m.group(1) not in skills:
                bad.append(f"{rel}:{n}: skill {m.group(1)}: no such skill")

# ---- complete Go blocks compile ----
if complete:
    gover = re.search(r"^go (\S+)$", (root / "go.mod").read_text(), re.M).group(1)
    with tempfile.TemporaryDirectory() as d:
        dp = pathlib.Path(d)
        (dp / "go.mod").write_text(f"module skillcheck\n\ngo {gover}\n\nrequire {MOD} v0.0.0\n\nreplace {MOD} => {root}\n")
        where = {}
        for i, (rel, n, src) in enumerate(complete):
            pkg = dp / f"b{i}"
            pkg.mkdir()
            name = "a_test.go" if re.search(r"^package \w+_test$", src, re.M) else "a.go"
            (pkg / name).write_text(src)
            where[f"b{i}"] = f"{rel}:{n}"
        env = dict(os.environ, GOFLAGS="-mod=mod")
        for tags in ([], ["-tags", "dstbugs"]):
            r = subprocess.run(["go", "vet", *tags, "./..."], cwd=d, capture_output=True, text=True, env=env)
            if r.returncode:
                out = re.sub(r"(?:\./)?(b\d+)/a(?:_test)?\.go", lambda m: where.get(m.group(1), m.group(0)), r.stderr)
                bad.append(f"a complete Go block doesn't vet{' with ' + tags[1] if tags else ''}:\n{out.strip()}")

for b in bad:
    print(b)
sys.exit(1 if bad else 0)
