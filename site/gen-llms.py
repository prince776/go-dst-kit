#!/usr/bin/env python3
"""gen-llms.py: the site for agents (https://llmstxt.org).

  gen-llms.py            write public/llms.txt and public/llms-full.txt
  gen-llms.py --check    fail if either is out of date
  gen-llms.py --pages D  write a Markdown copy of every page into the
                         built site D (guides/fakes.md beside guides/fakes.html)

Pages are taken in the sidebar's order (.vitepress/config.mts), with their
code samples (<<< @/path#region, <!--@include: path-->) put in place.
llms.txt lists them, each with its first sentence; llms-full.txt is every
page, then `go doc -all` of each public package. Links are relative to
the site's root, or to BASE once the site has a home."""
import os, pathlib, re, subprocess, sys

BASE = ""  # the site's URL, e.g. "https://example.org/go-dst-kit/"; "" for relative links

site = pathlib.Path(__file__).resolve().parent
root = site.parent
MOD = "github.com/prince776/go-dst-kit"
PKGS = ["dst", "dsttest", "dsttest/check", "fault", "fault/faults", "realworld", "dst/dstbugs", "integration/dsthttp",
        "device", "device/devicetest", "device/simdisk", "device/simnet"]


def sidebar():
    """[(section, [(title, page)])] in the sidebar's order."""
    cfg = (site / ".vitepress/config.mts").read_text()
    cfg = cfg[cfg.index("sidebar:"):cfg.index("socialLinks:")]
    out, depth = [], 0
    for line in cfg.splitlines():
        m = re.search(r"text: '((?:[^'\\]|\\.)*)'|text: \"([^\"]*)\"", line)
        link = re.search(r"link: '([^']*)'", line)
        if m and link:
            out[-1][1].append((m.group(1) or m.group(2), link.group(1)))
        elif m and depth == 0:
            out.append((m.group(1) or m.group(2), []))
        depth += line.count("items: [") - line.count("],")
        depth = max(depth, 0)
    return out


def page_file(link):
    p = link.strip("/") or "index"
    f = site / (p + ".md")
    return f if f.is_file() else site / p / "index.md"


def page_md(link):
    """The served path of link's Markdown copy: guides/fakes.md, internals/index.md."""
    return str(page_file(link).relative_to(site))


def region(src, name):
    if name:
        m = re.search(rf"^[ \t]*//\s*#region {re.escape(name)}\s*\n(.*?)^[ \t]*//\s*#endregion {re.escape(name)}\s*$", src, re.M | re.S)
        if not m:
            sys.exit(f"gen-llms: no region {name}")
        src = m.group(1)
    return re.sub(r"^[ \t]*//\s*#(?:end)?region\b.*\n", "", src, flags=re.M).rstrip("\n")


def expand(md, text):
    def snippet(m):
        path, name = m.group(1), m.group(2)
        f = (site / path).resolve()
        lang = {".go": "go", ".sh": "sh", ".json": "json", ".mod": "go"}.get(f.suffix, "")
        return f"```{lang}\n{region(f.read_text(), name)}\n```"
    text = re.sub(r"^<<< @/(\S+?)(?:#(\S+?))?(?:\{.*\})?\s*$", snippet, text, flags=re.M)
    text = re.sub(r"<!--@include: (\S+?)-->", lambda m: (md.parent / m.group(1)).read_text().rstrip("\n"), text)
    text = re.sub(r"^<!-- recorded: \S+ -->\n", "", text, flags=re.M)  # check-samples.py's markers
    return re.sub(r"\A---\n.*?\n---\n", "", text, flags=re.S)


def relink(text, from_dir):
    """Site links (/guides/fakes#x) to their Markdown copies, from from_dir."""
    def fix(m):
        path, frag = m.group(1), m.group(2) or ""
        if re.search(r"\.\w+$", path):  # a file: /llms.txt
            target = path.lstrip("/")
        else:
            target = page_md(path) if (page_file(path)).is_file() else path.lstrip("/") + ".md"
        if BASE:
            return f"]({BASE}{target}{frag})"
        return f"]({os.path.relpath(target, from_dir or '.')}{frag})"
    return re.sub(r"\]\((/[^)\s#]*)(#[^)\s]*)?\)", fix, text)


def summary(text):
    """A page's first sentence of prose after its title."""
    body = re.sub(r"\A#[^\n]*\n", "", text.strip())
    for para in re.split(r"\n\s*\n", body):
        p = para.strip()
        if not p or p[0] in "#<|:`-*>!" or p.startswith("```"):
            continue
        p = " ".join(p.split())
        p = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", p)
        m = re.match(r"(.+?\.)(?:\s|$)", p)
        return m.group(1) if m else p
    return ""


def pages():
    for section, items in sidebar():
        for title, link in items:
            f = page_file(link)
            yield section, title, link, f, expand(f, f.read_text())


def build():
    head = (site / ".vitepress/config.mts").read_text()
    desc = re.search(r"description: '([^']*)'", head).group(1)
    idx = [f"# go-dst-kit\n\n> {desc}: write a service as ordinary goroutine-and-channel Go that takes a "
           "`*dst.World`; in tests the World is simulated, so a whole cluster runs in one process under "
           "crashes, partitions and disk faults, and one seed replays a failure exactly.\n\n"
           f"Module `{MOD}` (Go 1.25+, no dependencies). Every page below with its code, and the API "
           f"(`go doc -all`), is in [llms-full.txt]({BASE}llms-full.txt). For exact signatures run "
           f"`go doc {MOD}/dsttest` (and /dst, /fault, /check). Agent skills: `skills/` in the module "
           "(see Using with coding agents). Machine-readable output: `-dst.json=-`, `dst explain -json`, "
           "`dst trace -json`.\n"]
    full = [f"# go-dst-kit: the whole site and API\n\n> {desc}.\n\nEvery page of the site in reading order, "
            "then `go doc -all` of each public package. Generated by site/gen-llms.py.\n"]
    section = None
    for sec, title, link, f, text in pages():
        if sec != section:
            idx.append(f"\n## {sec}\n")
            section = sec
        idx.append(f"- [{title}]({BASE}{page_md(link)}): {summary(text)}")
        full.append(f"\n---\n\n<!-- page: {page_md(link)} -->\n\n{relink(text, None).strip()}\n")
    idx.append("\n## API\n")
    full.append("\n---\n\n# API reference (go doc -all)\n")
    env = dict(os.environ, GOFLAGS="-mod=mod")
    for p in PKGS:
        out = subprocess.run(["go", "doc", "-all", "./" + p], cwd=root, capture_output=True, text=True, env=env, check=True).stdout
        first = re.search(r"^package \w+[^\n]*\n\n(.*?)(?:\n\n|\Z)", out, re.S)
        line = " ".join(first.group(1).split()) if first else ""
        line = re.match(r"(.+?\.)(?:\s|$)", line).group(1) if re.match(r"(.+?\.)(?:\s|$)", line) else line
        idx.append(f"- [{MOD}/{p}](https://pkg.go.dev/{MOD}/{p}): {line}")
        full.append(f"\n## package {MOD}/{p}\n\n```\n{out.rstrip()}\n```\n")
    return "\n".join(idx) + "\n", "".join(full)


def main():
    args = sys.argv[1:]
    if args[:1] == ["--pages"]:
        out = pathlib.Path(args[1])
        for _, _, link, f, text in pages():
            dest = out / page_md(link)
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_text(relink(text, str(pathlib.Path(page_md(link)).parent)).strip() + "\n")
        return 0
    idx, full = build()
    want = {site / "public/llms.txt": idx, site / "public/llms-full.txt": full}
    if args[:1] == ["--check"]:
        stale = [str(f.relative_to(root)) for f, t in want.items() if not f.is_file() or f.read_text() != t]
        for s in stale:
            print(f"{s} is out of date: run python3 site/gen-llms.py")
        return 1 if stale else 0
    for f, t in want.items():
        f.parent.mkdir(exist_ok=True)
        f.write_text(t)
    return 0


sys.exit(main())
