#!/usr/bin/env python3
"""The crash oracle's torn-write workload: single writes of many pages,
unsynced, on a file system mounted over dm-log-writes. Can a crash leave
one write in part, and in what part?

usage: torn.py prep|run DIR natural|range|commit [SETTLE_SECONDS]
       torn.py check DIR

prep makes the durable starting state (everything fsynced):

  big   1024 pages of 't'; run overwrites all of it with one 4 MiB write
        of 'W'. Writeback cuts it into several block writes.
  frag  16 pages of 'f', allocated one page at a time between pages of
        another file (each fsynced), so its blocks are not contiguous;
        run overwrites it with one 16-page write of 'F'.
  grow  1 page of 'g'; run appends 512 pages of 'G' in one write.
  huge  1 page of 'h'; run appends 12288 pages (48 MiB) of 'H' in one
        write: more than writeback takes in one pass.

natural leaves writeback to the flusher; range asks for writeback of the
second half of big and grow first (sync_file_range); commit fsyncs
another file straight after the writes, so a journal commits while the
data is still in the page cache.

check prints the shapes, space-separated ("none" for none), a tab, and
the tree: each file as runs of one letter per 4K page ("t*600W*424";
"0" a page of zeros, "?" a page mixing contents, "~" a short page).

  torn-overwrite           big or frag is new in part (old and new pages)
  torn-overwrite-not-prefix  ... and the new pages aren't a prefix
  torn-append              grow's or huge's size covers part of the
                           appended pages
  torn-append-not-data     inside that size a page that isn't the
                           append's data
  torn-in-page             a page holding old and new bytes (a tear
                           inside a page: below the file system's unit)
  torn-append-mid-page     that size isn't a whole number of pages
  synced-lost              something fsynced before the workload changed
"""
import ctypes, os, sys, time

PAGE = 4096
libc = ctypes.CDLL("libc.so.6", use_errno=True)
libc.sync_file_range.argtypes = [ctypes.c_int, ctypes.c_longlong, ctypes.c_longlong, ctypes.c_uint]
SYNC_FILE_RANGE_WRITE = 2
BIG, FRAG, GROW, HUGE = 1024, 16, 512, 12288


def fsync_path(path):
    fd = os.open(path, os.O_RDONLY)
    os.fsync(fd)
    os.close(fd)


def durable(path, data):
    fd = os.open(path, os.O_CREAT | os.O_WRONLY | os.O_TRUNC, 0o644)
    os.write(fd, data)
    os.fsync(fd)
    os.close(fd)


def start_writeback(fd, page, pages):
    if libc.sync_file_range(fd, page * PAGE, pages * PAGE, SYNC_FILE_RANGE_WRITE) != 0:
        raise OSError(ctypes.get_errno(), "sync_file_range")


def prep(d):
    durable(f"{d}/big", b"t" * BIG * PAGE)
    durable(f"{d}/grow", b"g" * PAGE)
    durable(f"{d}/huge", b"h" * PAGE)
    frag = os.open(f"{d}/frag", os.O_CREAT | os.O_WRONLY | os.O_TRUNC, 0o644)
    filler = os.open(f"{d}/filler", os.O_CREAT | os.O_WRONLY | os.O_TRUNC, 0o644)
    for _ in range(FRAG):
        for fd, c in ((frag, b"f"), (filler, b"-")):
            os.write(fd, c * PAGE)
            os.fsync(fd)
    os.close(frag)
    os.close(filler)
    durable(f"{d}/other", b"-")
    fsync_path(d)
    os.sync()


def run(d, mode, settle):
    big = os.open(f"{d}/big", os.O_WRONLY)
    frag = os.open(f"{d}/frag", os.O_WRONLY)
    grow = os.open(f"{d}/grow", os.O_WRONLY | os.O_APPEND)
    os.pwrite(big, b"W" * BIG * PAGE, 0)
    os.pwrite(frag, b"F" * FRAG * PAGE, 0)
    os.write(grow, b"G" * GROW * PAGE)
    huge = os.open(f"{d}/huge", os.O_WRONLY | os.O_APPEND)
    if os.write(huge, b"H" * HUGE * PAGE) != HUGE * PAGE:
        raise SystemExit("torn.py: the 48 MiB append was a short write")
    if mode == "commit":
        fd = os.open(f"{d}/other", os.O_WRONLY)
        os.write(fd, b"+")
        os.fsync(fd)
        os.close(fd)
    if mode == "range":
        start_writeback(big, BIG // 2, BIG // 2)
        start_writeback(grow, 1 + GROW // 2, GROW // 2)
        start_writeback(frag, FRAG // 2, FRAG // 2)
        time.sleep(1)
    time.sleep(settle)
    for fd in (big, frag, grow, huge):
        os.close(fd)


def read(d, name):
    try:
        with open(f"{d}/{name}", "rb") as f:
            return f.read()
    except OSError:
        return None  # not there, or unreadable (a damaged file on a file system without a journal)


def pages(data):
    """One letter per page."""
    out = []
    for off in range(0, len(data), PAGE):
        page = data[off:off + PAGE]
        if len(page) < PAGE:
            out.append("~")
        elif page == page[:1] * PAGE:
            out.append("0" if page[0] == 0 else chr(page[0]))
        else:
            out.append("?")
    return out


def runs(letters):
    out, i = "", 0
    while i < len(letters):
        j = i
        while j < len(letters) and letters[j] == letters[i]:
            j += 1
        out += letters[i] + (f"*{j - i}" if j - i > 1 else "")
        i = j
    return out or "(empty)"


def check(d):
    shapes = set()
    tree = []
    for name, old, new, n in (("big", "t", "W", BIG), ("frag", "f", "F", FRAG)):
        data = read(d, name)
        if data is None or len(data) != n * PAGE:
            shapes.add("synced-lost")
            tree.append(f"{name}=" + ("-" if data is None else runs(pages(data))))
            continue
        p = pages(data)
        tree.append(f"{name}={runs(p)}")
        if any(c not in (old, new) for c in p):
            shapes.add("torn-in-page" if "?" in p else "synced-lost")
        isnew = [c == new for c in p]
        if any(isnew) and not all(isnew):
            shapes.add("torn-overwrite")
            if isnew != sorted(isnew, reverse=True):
                shapes.add("torn-overwrite-not-prefix")
    for name, old, new, n in (("grow", "g", "G", GROW), ("huge", "h", "H", HUGE)):
        data = read(d, name)
        if data is None or len(data) < PAGE or data[:PAGE] != old.encode() * PAGE:
            shapes.add("synced-lost")
            tree.append(f"{name}=" + ("-" if data is None else runs(pages(data))))
            continue
        p = pages(data)
        tree.append(f"{name}={runs(p)}")
        if len(data) % PAGE:
            shapes.add("torn-append-mid-page")
        if PAGE < len(data) < (1 + n) * PAGE:
            shapes.add("torn-append")
        if any(c != new for c in p[1:]):
            shapes.add("torn-append-not-data")
            if "?" in p[1:]:
                shapes.add("torn-in-page")
    print((" ".join(sorted(shapes)) or "none") + "\t" + " ".join(tree))


if __name__ == "__main__":
    what, d = sys.argv[1], sys.argv[2]
    if what == "prep":
        prep(d)
    elif what == "run":
        run(d, sys.argv[3], float(sys.argv[4]) if len(sys.argv) > 4 else 35)
    else:
        check(d)
