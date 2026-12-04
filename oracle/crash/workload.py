#!/usr/bin/env python3
"""The real-crash oracle's workload: unsynced writes whose order on disk
is in question, on a file system mounted over dm-log-writes.

usage: workload.py prep|run DIR natural|range|commit [SETTLE_SECONDS]

prep makes the durable starting state (everything fsynced). run makes
the unsynced changes, in program order:

  ow   8 pages of 'o', durable. Pages 1..6 are overwritten, one write
       each, in order, with 'A'..'F'.
  ap   1 page of 'a', durable. Six one-page appends follow, 'A'..'F'.
  tw   8 pages of 't', durable. One write of 3 pages of 'W' at page 2.
  c1   created, written, renamed to r1; then c2 is created. No directory
       fsync.

natural leaves writeback to the kernel's flusher. commit fsyncs another
file straight after the writes, which makes a journalling file system
commit while the workload's data is still in the page cache (run.sh
slows the flusher for it): where the file system lets a size reach the
disk before the data it covers, this shows it. range asks for
writeback of the later pages first (sync_file_range, which starts
writeback of a range and makes nothing durable): a legal request that
gives the file system the chance to put a later page on disk before an
earlier one.
"""
import ctypes, os, sys, time

PAGE = 4096
libc = ctypes.CDLL("libc.so.6", use_errno=True)
libc.sync_file_range.argtypes = [ctypes.c_int, ctypes.c_longlong, ctypes.c_longlong, ctypes.c_uint]
SYNC_FILE_RANGE_WRITE = 2


def durable(path, data):
    fd = os.open(path, os.O_CREAT | os.O_WRONLY | os.O_TRUNC, 0o644)
    os.write(fd, data)
    os.fsync(fd)
    os.close(fd)


def start_writeback(fd, page, pages=1):
    if libc.sync_file_range(fd, page * PAGE, pages * PAGE, SYNC_FILE_RANGE_WRITE) != 0:
        raise OSError(ctypes.get_errno(), "sync_file_range")


def main():
    what, d, mode = sys.argv[1], sys.argv[2], sys.argv[3]
    if what == "prep":
        durable(f"{d}/ow", b"o" * 8 * PAGE)
        durable(f"{d}/ap", b"a" * PAGE)
        durable(f"{d}/tw", b"t" * 8 * PAGE)
        durable(f"{d}/other", b"-")
        fd = os.open(d, os.O_RDONLY)
        os.fsync(fd)
        os.close(fd)
        os.sync()
        return
    ow = os.open(f"{d}/ow", os.O_WRONLY)
    ap = os.open(f"{d}/ap", os.O_WRONLY | os.O_APPEND)
    tw = os.open(f"{d}/tw", os.O_WRONLY)
    for i in range(6):
        os.pwrite(ow, bytes([ord("A") + i]) * PAGE, (1 + i) * PAGE)
    for i in range(6):
        os.write(ap, bytes([ord("A") + i]) * PAGE)
    os.pwrite(tw, b"W" * 3 * PAGE, 2 * PAGE)
    fd = os.open(f"{d}/c1", os.O_CREAT | os.O_WRONLY, 0o644)
    os.write(fd, b"c" * 100)
    os.close(fd)
    os.rename(f"{d}/c1", f"{d}/r1")
    os.close(os.open(f"{d}/c2", os.O_CREAT | os.O_WRONLY, 0o644))
    if mode == "commit":
        fd = os.open(f"{d}/other", os.O_WRONLY)
        os.write(fd, b"+")
        os.fsync(fd)
        os.close(fd)
    if mode == "range":
        # Later pages first, each given time to reach the device.
        for page in (6, 4, 2, 5, 3, 1):
            start_writeback(ow, page)
            start_writeback(ap, page)
            time.sleep(0.3)
        start_writeback(tw, 4)
        time.sleep(0.3)
        start_writeback(tw, 2, 2)
    # The flusher takes the rest (the script sets it to a second), and
    # every file system's periodic commit comes round (ext4's is 5s,
    # btrfs's 30s).
    time.sleep(float(sys.argv[4]) if len(sys.argv) > 4 else 35)
    for fd in (ow, ap, tw):
        os.close(fd)


main()
