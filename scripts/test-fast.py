#!/usr/bin/env python3
"""test-fast.py: the edit-test loop's tier. Tests, without -race and with
-short, the packages a change touches: those with a changed file and
every package of the same module that depends on one (its tests
included).

  scripts/test-fast.py              changes since the merge base with origin/main, and uncommitted ones
  scripts/test-fast.py --base REF   since REF instead
  scripts/test-fast.py --race       the same packages under -race (before pushing)
  scripts/test-fast.py --full       without -short: the slow tests' full forms
  scripts/test-fast.py --list       print the packages, run nothing
  scripts/test-fast.py -- ARGS      pass ARGS to go test (-short, -run X, ...)

A change to a module's go.mod or to a file outside any package tests the
whole module. A change to dst/ also tests dstlint's substitution table
(it checks dst's exported API, loaded at run time), and the dstlint
module runs on Go 1.26, which it needs, whatever GOTOOLCHAIN pins. See CONTRIBUTING.md for the tiers.
"""
import json
import os
import subprocess
import sys

ROOT = subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True, check=True).stdout.strip()
# Each module and the path prefixes that belong to it (the root's excludes the others).
MODULES = ["integration/dstgrpc", "integration/x", "dstlint", "examples", "site/snippets"]
# dstlint's substitution table is checked against dst's exported API,
# which its test loads from the root at run time (no import shows it):
# a change to dst/ tests it too.
API_WATCHERS = {"dst/": ("dstlint", "github.com/prince776/go-dst-kit/dstlint/internal/subst")}
# dstlint's module needs Go 1.26 (its go.mod says so): run it with that
# toolchain whatever GOTOOLCHAIN pins for the rest.
TOOLCHAIN = {"dstlint": "go1.26.0"}


def git(*args):
    return subprocess.run(["git", *args], cwd=ROOT, capture_output=True, text=True, check=True).stdout


def changed_files(base):
    mb = git("merge-base", base, "HEAD").strip()
    files = set(git("diff", "--name-only", mb).split())  # committed since the base, and the worktree
    files |= set(git("ls-files", "--others", "--exclude-standard").split())
    return sorted(f for f in files if not f.startswith(("ad/", "site/node_modules/")))


def module_of(path):
    for m in MODULES:
        if path == m or path.startswith(m + "/"):
            return m
    return "."


def modenv(mod):
    env = dict(os.environ)
    if mod in TOOLCHAIN:
        env["GOTOOLCHAIN"] = TOOLCHAIN[mod]
    return env


def packages(mod):
    """Each package of mod: its import path, dir, and what it and its tests depend on."""
    out = subprocess.run(["go", "list", "-e", "-json=ImportPath,Dir,Deps,TestImports,XTestImports", "./..."],
                         cwd=os.path.join(ROOT, mod), env=modenv(mod), capture_output=True, text=True, check=True).stdout
    dec, pkgs, i = json.JSONDecoder(), [], 0
    while i < len(out):
        if out[i].isspace():
            i += 1
            continue
        p, i = dec.raw_decode(out, i)
        pkgs.append(p)
    return pkgs


def affected(mod, files):
    pkgs = packages(mod)
    by_dir = {p["Dir"]: p["ImportPath"] for p in pkgs}
    deps = {p["ImportPath"]: set(p.get("Deps", [])) for p in pkgs}
    whole = False
    changed = set()
    for f in files:
        d = os.path.dirname(os.path.join(ROOT, f))
        if f.endswith(("go.mod", "go.sum")):
            whole = True
        elif d in by_dir:
            changed.add(by_dir[d])
        elif f.endswith(".go") or "/testdata/" in f:
            # testdata, or a file in a directory with no package: the
            # package above it owns it.
            while d.startswith(ROOT) and d not in by_dir:
                d = os.path.dirname(d)
            if d in by_dir:
                changed.add(by_dir[d])
            else:
                whole = True
    if whole:
        return [p["ImportPath"] for p in pkgs]
    out = []
    for p in pkgs:
        ip = p["ImportPath"]
        reach = deps[ip] | {ip}
        for t in p.get("TestImports", []) + p.get("XTestImports", []):
            reach |= {t} | deps.get(t, set())
        if reach & changed:
            out.append(ip)
    return out


def main():
    args = sys.argv[1:]
    goargs = []
    if "--" in args:
        i = args.index("--")
        args, goargs = args[:i], args[i + 1:]
    base = "origin/main"
    if "--base" in args:
        base = args[args.index("--base") + 1]
    files = changed_files(base)
    by_mod = {}
    for f in files:
        by_mod.setdefault(module_of(f), []).append(f)
    if not by_mod:
        print("no changes since", base)
        return 0
    extra = {}
    for f in by_mod.get(".", []):
        for prefix, (mod, pkg) in API_WATCHERS.items():
            if f.startswith(prefix) and f.endswith(".go"):
                extra.setdefault(mod, set()).add(pkg)
                by_mod.setdefault(mod, [])
    code = 0
    for mod, fs in sorted(by_mod.items()):
        if mod == "site/snippets":
            continue  # compiled by the docs job, not tested
        pkgs = []
        if any(f.endswith((".go", "go.mod", "go.sum")) or "/testdata/" in f for f in fs):
            pkgs = affected(mod, fs)
        pkgs = sorted(set(pkgs) | extra.get(mod, set()))
        if not pkgs:
            continue
        if "--list" in args:
            print(f"[{mod}]", *pkgs, sep="\n  ")
            continue
        flags = (["-race"] if "--race" in args else []) + ([] if "--full" in args else ["-short"])
        cmd = ["go", "test", "-count=1"] + flags + goargs + pkgs
        print(f"[{mod}] go test {' '.join(flags)} {len(pkgs)} package(s)", flush=True)
        code |= subprocess.run(cmd, cwd=os.path.join(ROOT, mod), env=modenv(mod)).returncode
    return code


if __name__ == "__main__":
    sys.exit(main())
