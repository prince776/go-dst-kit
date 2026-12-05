#!/usr/bin/env python3
"""The crash oracle's fresh-directory workload: an fsync of a file, or of
a directory, inside directories made just before and never fsynced
themselves. Does the fsync keep the new ancestors, or can a crash drop
one and with it what was fsynced?

usage: nest.py prep|run DIR natural
       nest.py check DIR        (NEST_DONE: the scenarios whose fsync had
                                 returned at this crash point)

prep makes two durable files, src-f and src-g. run makes, one scenario
after another, each in a directory of its own under DIR (which is never
fsynced), and marks the log after each scenario's last fsync:

  a  mkdir a; create a/f; fsync(a); write a/f; fsync(a/f)
  b  mkdir b; create b/f; write; fsync(b/f)            (the file only)
  c  mkdir c; create c/f; write; fsync(c)              (the directory only)
  d  mkdir d; mkdir d/e; create d/e/f; write; fsync(d/e/f)
  e  mkdir e; mkdir e/g; create e/g/f; fsync(e/g)
  f  mkdir f; rename src-f to f/dst; fsync(f)
  g  mkdir g; rename src-g to g/dst; fsync(g/dst)

check prints the shapes, a tab, and each scenario's state: "ok" (what
the fsync covered is there), "LOST" (it isn't, though the fsync had
returned), "early" (it isn't, and the fsync hadn't returned), "there"
(it is, before the fsync returned).

  lost:X       scenario X's fsync had returned and what it covered is gone:
               a, b, d: the file, by its name, with its data
               c, e: the directory and the name in it
               f, g: the renamed file, under its new name or its old
                     one, with its data
  (synced:X)   a crash point after X's fsync (the row that must not be
               empty for lost:X to mean anything)
"""
import os, subprocess, sys

DATA = b"n" * 5000
SCENARIOS = "abcdefg"


def fsync_path(path):
    fd = os.open(path, os.O_RDONLY)
    os.fsync(fd)
    os.close(fd)


def create(path, data=b"", sync=False):
    fd = os.open(path, os.O_CREAT | os.O_WRONLY, 0o644)
    if data:
        os.write(fd, data)
    if sync:
        os.fsync(fd)
    os.close(fd)


def mark(name):
    subprocess.run(["dmsetup", "message", "oracle-log", "0", "mark", name], check=True)


def prep(d):
    for name in ("src-f", "src-g", "other"):
        create(f"{d}/{name}", DATA, sync=True)
    fsync_path(d)
    os.sync()


def run(d):
    os.mkdir(f"{d}/a")
    create(f"{d}/a/f")
    fsync_path(f"{d}/a")
    create(f"{d}/a/f", DATA, sync=True)
    mark("nest-a")

    os.mkdir(f"{d}/b")
    create(f"{d}/b/f", DATA, sync=True)
    mark("nest-b")

    os.mkdir(f"{d}/c")
    create(f"{d}/c/f", DATA)
    fsync_path(f"{d}/c")
    mark("nest-c")

    os.mkdir(f"{d}/d")
    os.mkdir(f"{d}/d/e")
    create(f"{d}/d/e/f", DATA, sync=True)
    mark("nest-d")

    os.mkdir(f"{d}/e")
    os.mkdir(f"{d}/e/g")
    create(f"{d}/e/g/f")
    fsync_path(f"{d}/e/g")
    mark("nest-e")

    os.mkdir(f"{d}/f")
    os.rename(f"{d}/src-f", f"{d}/f/dst")
    fsync_path(f"{d}/f")
    mark("nest-f")

    os.mkdir(f"{d}/g")
    os.rename(f"{d}/src-g", f"{d}/g/dst")
    fsync_path(f"{d}/g/dst")
    mark("nest-g")


def has(path, data=None):
    try:
        with open(path, "rb") as f:
            got = f.read()
    except OSError:
        return False
    return data is None or got == data


def check(d):
    done = os.environ.get("NEST_DONE", "").split()
    held = {
        "a": has(f"{d}/a/f", DATA),
        "b": has(f"{d}/b/f", DATA),
        "c": has(f"{d}/c/f"),
        "d": has(f"{d}/d/e/f", DATA),
        "e": has(f"{d}/e/g/f"),
        "f": has(f"{d}/f/dst", DATA) or has(f"{d}/src-f", DATA),
        "g": has(f"{d}/g/dst", DATA) or has(f"{d}/src-g", DATA),
    }
    # A rename whose directory fsync returned must show the new name.
    if "f" in done and not has(f"{d}/f/dst", DATA):
        held["f"] = False
    shapes, tree = [], []
    for s in SCENARIOS:
        if s in done:
            shapes.append(f"(synced:{s})")
            if not held[s]:
                shapes.append(f"lost:{s}")
            tree.append(f"{s}=" + ("ok" if held[s] else "LOST"))
        else:
            tree.append(f"{s}=" + ("there" if held[s] else "early"))
    where = "g/dst" if has(f"{d}/g/dst") else "src-g" if has(f"{d}/src-g") else "nowhere"
    print((" ".join(shapes) or "none") + "\t" + " ".join(tree) + f" (g's file: {where})")


if __name__ == "__main__":
    what, d = sys.argv[1], sys.argv[2]
    if what == "prep":
        prep(d)
    elif what == "run":
        run(d)
    else:
        check(d)
