#!/usr/bin/env python3
"""One end of the retransmission-timeout measurement (see rto.sh).

  rto.py serve ADDR PORT          accept one connection, echo the first
                                  message, then hold the socket open
  rto.py send ADDR PORT READY GO  connect, exchange one message so the
                                  kernel has a round-trip time, touch READY,
                                  wait for GO to exist (the caller cuts the
                                  path in between), write once and read

The sender prints, tab-separated: what the blocked read returned and after
how many seconds, then what a second read and a second write return.
"""
import errno
import os
import socket
import sys
import time


def name(e):
    return errno.errorcode.get(e.errno, str(e.errno))


def serve(addr, port):
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind((addr, port))
    s.listen(1)
    c, _ = s.accept()
    c.sendall(c.recv(16))
    time.sleep(86400)


def attempt(f):
    try:
        r = f()
        return "eof" if r == b"" else "ok"
    except OSError as e:
        return name(e)


def send(addr, port, ready, go):
    c = socket.create_connection((addr, port))
    c.sendall(b"hello")
    c.recv(16)
    open(ready, "w").close()
    while not os.path.exists(go):
        time.sleep(0.05)
    start = time.monotonic()
    c.sendall(b"into the void")
    first = attempt(lambda: c.recv(16))
    took = time.monotonic() - start
    again = attempt(lambda: c.recv(16))
    write = attempt(lambda: c.sendall(b"more"))
    print(f"{first}\t{took:.1f}\t{again}\t{write}", flush=True)


if __name__ == "__main__":
    if sys.argv[1] == "serve":
        serve(sys.argv[2], int(sys.argv[3]))
    else:
        send(sys.argv[2], int(sys.argv[3]), sys.argv[4], sys.argv[5])
