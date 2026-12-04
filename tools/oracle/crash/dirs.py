#!/usr/bin/env python3
"""The crash oracle's directory workload: directory changes in several
directories, a few made durable by an fsync, on a file system mounted
over dm-log-writes. Can a crash keep a later change and lose an earlier
one?

usage: dirs.py prep|run DIR natural|commit [SETTLE_SECONDS]
       dirs.py check DIR

prep makes directories d1, d2, d3, durable. run makes, in order:

  1 x    d1/x created (100 bytes of 'x'), no fsync
  2 y    d2/y created and written, then the FILE y fsynced (not d2)
  3 z    d3/z created, no fsync
  4 sub  d3/sub made (mkdir), no fsync
  5 mv   d1/x renamed to d3/x2, no fsync
  6 w    d1/w created, then the DIRECTORY d1 fsynced (not the file)
  7 v    d2/v created, no fsync

natural leaves the rest to the file system's periodic commit; commit
fsyncs a file elsewhere at the end (a journal commit of everything, on a
file system with one journal).

check prints the shapes, a tab, and the tree: which of the seven changes
the recovered directories show ("x y z sub mv w v", "." for one not
there; x counts as there in d1 or, renamed, in d3), then each name's
data where it has any.

  dir-reorder         a later change there, an earlier one not
  dir-reorder-fsync   ... where the later one is y or w, made durable by
                      an fsync that wasn't of the earlier one's directory
  dir-rename-split    x both in d1 and in d3, or neither while a later
                      change is there
  dir-data-lost       a name there whose fsynced data isn't (y, after
                      its fsync)
  synced-lost         d1, d2 or d3 gone
"""
import os, sys, time

CHANGES = ["x", "y", "z", "sub", "mv", "w", "v"]


def fsync_path(path):
    fd = os.open(path, os.O_RDONLY)
    os.fsync(fd)
    os.close(fd)


def create(path, data=b"", sync=False):
    fd = os.open(path, os.O_CREAT | os.O_WRONLY | os.O_TRUNC, 0o644)
    os.write(fd, data)
    if sync:
        os.fsync(fd)
    os.close(fd)


def prep(d):
    for sub in ("d1", "d2", "d3"):
        os.mkdir(f"{d}/{sub}")
        fsync_path(f"{d}/{sub}")
    create(f"{d}/other", b"-", sync=True)
    fsync_path(d)
    os.sync()


def run(d, mode, settle):
    create(f"{d}/d1/x", b"x" * 100)
    create(f"{d}/d2/y", b"y" * 100, sync=True)
    create(f"{d}/d3/z", b"z" * 100)
    os.mkdir(f"{d}/d3/sub")
    os.rename(f"{d}/d1/x", f"{d}/d3/x2")
    create(f"{d}/d1/w", b"w" * 100)
    fsync_path(f"{d}/d1")
    create(f"{d}/d2/v", b"v" * 100)
    if mode == "commit":
        fd = os.open(f"{d}/other", os.O_WRONLY)
        os.write(fd, b"+")
        os.fsync(fd)
        os.close(fd)
    time.sleep(settle)


def check(d):
    shapes = set()
    if not all(os.path.isdir(f"{d}/{s}") for s in ("d1", "d2", "d3")):
        print("synced-lost\t-")
        return
    ex = os.path.exists
    inx, moved = ex(f"{d}/d1/x"), ex(f"{d}/d3/x2")
    there = {
        "x": inx or moved,
        "y": ex(f"{d}/d2/y"),
        "z": ex(f"{d}/d3/z"),
        "sub": os.path.isdir(f"{d}/d3/sub"),
        "mv": moved,
        "w": ex(f"{d}/d1/w"),
        "v": ex(f"{d}/d2/v"),
    }
    seq = [there[c] for c in CHANGES]
    for j, later in enumerate(CHANGES):
        if there[later] and not all(seq[:j]):
            shapes.add("dir-reorder")
            if later in ("y", "w"):
                shapes.add("dir-reorder-fsync")
    if inx and moved or (not inx and not moved and any(seq[1:])):
        shapes.add("dir-rename-split")
    data = []
    for name in ("d1/x", "d2/y", "d3/z", "d3/x2", "d1/w", "d2/v"):
        if ex(f"{d}/{name}"):
            with open(f"{d}/{name}", "rb") as f:
                b = f.read()
            data.append(f"{name}:{len(b)}")
            if name == "d2/y" and b != b"y" * 100:
                shapes.add("dir-data-lost")
    tree = " ".join(c if there[c] else "." for c in CHANGES)
    print((" ".join(sorted(shapes)) or "none") + f"\t{tree} | " + " ".join(data))


if __name__ == "__main__":
    what, d = sys.argv[1], sys.argv[2]
    if what == "prep":
        prep(d)
    elif what == "run":
        run(d, sys.argv[3], float(sys.argv[4]) if len(sys.argv) > 4 else 35)
    else:
        check(d)
