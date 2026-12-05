#!/usr/bin/env python3
"""Classifies one recovered tree of workload.py: which crash shapes it
shows. Prints the shapes, space-separated ("none" for none), then a tab and
the tree itself, one letter per page: "ow=oABCDEFo ap=aABC tw=ttWWWttt
names=r1,c2" ("0" a page of zeros, "?" anything else, "~" a short page).

  overwrite-reorder  a later overwrite of ow is on disk, an earlier one not
  append-hole        ap's size covers a later append whose data is there,
                     and an earlier append reads as something else (the
                     state disk.holes produces in an appended range)
  append-not-data    ap's size covers a page that is neither its append's
                     data nor absent (zeros or garbage inside the size)
  append-not-prefix  ap's appended pages present are not a prefix
  write-torn         tw's one 3-page write is on disk in part
  dir-reorder        c2 (created last) is there, and neither c1 nor r1 is
  dir-rename-split   c1 and r1 both exist, or r1 is there without its data
  synced-lost        something fsynced before the workload is gone or changed

and, in brackets, how far the crash point had got: "(some overwrites)",
"(some appends)", "(names)" (r1 or c2 exists): rows that must not be
empty for the shapes above to mean anything.
"""
import os, sys

PAGE = 4096
d = sys.argv[1]
shapes = set()


def read(name):
    try:
        with open(f"{d}/{name}", "rb") as f:
            return f.read()
    except OSError:
        return None  # not there, or unreadable (a damaged file on a file system without a journal)


ow, ap, tw = read("ow"), read("ap"), read("tw")
if ow is None or ap is None or tw is None or len(ow) != 8 * PAGE or len(tw) != 8 * PAGE or len(ap) < PAGE:
    shapes.add("synced-lost")
else:
    if ow[:PAGE] != b"o" * PAGE or ow[7 * PAGE:] != b"o" * PAGE or ap[:PAGE] != b"a" * PAGE or tw[:2 * PAGE] != b"t" * 2 * PAGE or tw[5 * PAGE:] != b"t" * 3 * PAGE:
        shapes.add("synced-lost")
    new = []
    for i in range(6):
        page = ow[(1 + i) * PAGE:(2 + i) * PAGE]
        new.append(page == bytes([ord("A") + i]) * PAGE)
        if not new[-1] and page != b"o" * PAGE:
            shapes.add("synced-lost")  # neither old nor new
    if any(new[j] and not new[i] for i in range(6) for j in range(i + 1, 6)):
        shapes.add("overwrite-reorder")
    # What the crash point had reached (not shapes of interest: they show
    # the points fall inside the workload's writeback).
    if any(new) and not all(new):
        shapes.add("(some overwrites)")
    pages = (len(ap) + PAGE - 1) // PAGE - 1  # appended pages inside the size
    there = []
    for i in range(pages):
        page = ap[(1 + i) * PAGE:(2 + i) * PAGE]
        there.append(page == bytes([ord("A") + i]) * PAGE)
        if not there[-1]:
            shapes.add("append-not-data")
    if any(there[j] and not there[i] for i in range(pages) for j in range(i + 1, pages)):
        shapes.add("append-hole")
    if there != sorted(there, reverse=True):
        shapes.add("append-not-prefix")
    if 0 < pages < 6:
        shapes.add("(some appends)")
    w = [tw[(2 + i) * PAGE:(3 + i) * PAGE] == b"W" * PAGE for i in range(3)]
    if any(w) and not all(w):
        shapes.add("write-torn")
c1, r1, c2 = os.path.exists(f"{d}/c1"), os.path.exists(f"{d}/r1"), os.path.exists(f"{d}/c2")
if r1 or c2:
    shapes.add("(names)")
if c2 and not c1 and not r1:
    shapes.add("dir-reorder")
if c1 and r1:
    shapes.add("dir-rename-split")


def letters(data):
    if data is None:
        return "-"
    out = ""
    for off in range(0, len(data), PAGE):
        page = data[off:off + PAGE]
        if len(page) < PAGE:
            out += "~"
        elif page == page[:1] * PAGE:
            out += "0" if page[0] == 0 else chr(page[0])
        else:
            out += "?"
    return out


names = ",".join(n for n, there in (("c1", c1), ("r1", r1), ("c2", c2)) if there)
print((" ".join(sorted(shapes)) or "none") + f"\tow={letters(ow)} ap={letters(ap)} tw={letters(tw)} names={names}")
