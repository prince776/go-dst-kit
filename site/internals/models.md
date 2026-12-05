# How the models are checked

A bug the simulation reports is only as real as the simulated disk and
network. Each must do only what a real one may (**soundness**: no
invented bugs) and, with faults, everything a real one may that matters
(**coverage**: no missed ones). These are the layers that check it,
what each covers, and what they found.

## Layer 1: one operation at a time, against the real thing

**A reference file system, checked against the OS.** `internal/fsmodel`
is a sequential POSIX file system as the `os` package shows it: names,
hard links, directories, handles with offsets and flags, and every
operation's result and error kind, with no crash. It is written from
POSIX and the `os` package, not from the simulated disk.
`TestModelIsTheOS` holds it to the real thing: 300 random sequences of 60
operations on a real directory, every result and the final tree equal
([model-is-the-os]). Every kind of operation must both succeed and fail
somewhere, so the check can't pass by avoiding cases. CI runs it on
Linux and macOS. It found two places where `os` isn't POSIX, and the
model follows `os`: `os.Rename` refuses an existing directory as the new
name (`EEXIST`), and `WriteAt` on an `O_APPEND` handle is refused.

**The simulated disk, linearizable against the reference.**
`TestLinearizable` runs 4 goroutines making 8 random operations each on
one disk at once (every kind, on their own handles and shared ones, with
and without `O_APPEND`), under 400 schedules. The history must be
linearizable against `internal/fsmodel`, checked with the kit's own
`check.Linearizable`: the results must be those of the operations run
one at a time, in an order that keeps each before those that started
after it ended ([linearizable]). Again on a disk that stalls with a slow
fsync (200 schedules), and on one that fails reads, writes, fsyncs and
directory operations at random (200), where a failed operation must
have done nothing. The negative case: a disk whose append is a seek then
a write must be caught within 50 schedules.

**The simulated network, the same way.** `TestNetLinearizable`: a
connection with two goroutines writing and two reading at each end at
once (writes of up to 60 bytes into a 32-byte window, so they park), and
a UDP socket on each host with two senders and two receivers, under 200
schedules. The model: a stream is its Writes' bytes, whole, in order,
once, with EOF after the close; a socket hands over each datagram whole,
once; and with no fault, every datagram arrives ([net-linearizable]).
The negative case: a connection whose Write is two half Writes must be
caught within 50 schedules.

**Contract suites, run against both.** `device/devicetest` holds 22
file-system checks and 8 network checks, each run against the simulated
device and against the real `os` and `net` (`internal/worldtest`'s
`TestFSContract` and `TestNetContract`), so the expected behaviour is
the OS's own, not the kit's ([behaves-like-os], [behaves-like-net]). Among
them: `fs/concurrent-writes` and `net/concurrent-writes` (goroutines
writing at once), `net/half-close` (`CloseWrite`, `CloseRead`), and
`fs/rename`'s directory cases (onto an empty directory, onto itself, a
file onto a directory, a missing name onto a directory, a directory
onto a file). Five more network checks (`lifecycle/...`: partitions,
power loss, kills) hold the simulated network to what the runner's
faults promise; a real network can't be partitioned on demand, so they
run against the simulation alone. The suites are public, so a device
of your own runs them too ([Your own devices](/guides/custom-devices)).

What layer 1 can't see: durability. It has no crash, so what survives
one is the next layers'.

## Layer 2: random sequences, three ways

Layer 1 checks the models on operations a test chose. Layer 2 draws them
at random and compares three parties: the operating system, the
reference model, and the simulation.

**The disk.** `internal/fsmodel` now covers the whole file-system
surface: directory handles, names of the wrong kind (a file where a
directory belongs, names under a file), `MkdirAll`, `RemoveAll`,
`Truncate`, `Chmod`, `Fdatasync`, `Preallocate`, `MmapRead`,
`LockFile` and `O_SYNC`. It takes the platform as a parameter, since
Linux and macOS differ in a few error kinds
([the differences](/reference/fault-spec#where-linux-and-macos-differ)).

- **The OS is the model** ([model-is-the-os]): `TestModelIsTheOS` on a
  real directory, run in CI on Linux and macOS.
- **The disk is the model** ([behaves-like-os]): `TestDiskIsTheModel`
  runs 300 random sequences of 80 operations, one at a time, on the
  simulated disk with Linux's answers, and requires every result and the
  final tree to be the model's. Every kind of operation must succeed at
  least 20 times.
- `FuzzModelIsTheOS` and `FuzzDiskIsTheModel` let `go test -fuzz` choose
  the operations.
- **A surface guard** ([model-covers-the-surface]):
  `TestModelCoversTheSurface` reads `dst.FS`, `dst.File` and every
  function of package `dst` that takes one, and fails if any isn't
  exercised by the model or listed with the reason it isn't. A new
  method fails it until someone decides.

**The network.** `TestNetIsTheModel` ([net-behaves-like-os]) runs
random scripts of 60 socket operations (`Write`, `Read`, `CloseWrite`,
`CloseRead` and `Close` at a TCP connection's two ends; datagrams
between two UDP sockets, into buffers that may be too small), each
operation with the result a network must give: on the OS's loopback (15
scripts) and on the simulated network (300). The scripts keep to what
doesn't depend on timing or platform, which leaves out a `Write` to a
peer that closed or shut its reading, a `Close` with unread input, a
`Read` after `CloseRead` once the peer wrote, and shutdown after the
peer closed. `TestNetSurfaceAccountedFor` ([net-surface-accounted])
does for `*net.TCPConn`, `*net.TCPListener` and `*net.UDPConn` what the
disk's guard does: every method is on the simulated type with what
checks it named, or listed as missing with why.

**Half-close.** Simulated connections now have `CloseWrite` and
`CloseRead` ([half-close]): after `CloseWrite` the peer reads everything
written, then EOF, and can still write back; after `CloseRead`, Reads
return EOF and what arrives is dropped. `dst.CloseWrite(c)` and
`dst.CloseRead(c)` call them on any connection that has them, since a
simulated connection is no `*net.TCPConn`.

## Layer 3: faults within bounds

Layers 1 and 2 have no faults. Layer 3 checks what a fault may do
against a [specification per fault](/reference/fault-spec): the real
event it stands for, what it may do, what it must never do, and which
test holds it there.

- **Crashes** ([crash-within-bounds]): `TestCrashWithinBounds` keeps a
  durability reference that knows only what a program can know of its
  own operations: per name, the bytes any write put at each offset, what
  the last successful fsync covered and what touched it since, and
  whether a directory fsync came after the name's last create or remove.
  It shares no code or vocabulary with the disk. Over 300 seeds per mode,
  with torn writes, holes, unordered directory changes and power loss
  inside I/O all on, after each of three crashes per run: durable names
  are there and never-made or durably removed ones aren't; no file holds
  a byte no write put at that offset; and fsynced, untouched bytes are
  unchanged. Breaking the disk's file fsync, its directory fsync, a
  hole's page or a torn write's range each fails it.
- **Network faults** ([net-faults-within-bounds]):
  `TestNetFaultsWithinBounds` reruns layer 1's histories with every link
  slow and lossy and datagrams lost at 0.3 (100 schedules). The
  connection must still be a byte stream (a lost segment only delays),
  and a datagram is received at most once, and whole. With
  `link.udp-dup` on instead, some schedule must receive one twice:
  duplication comes from its own fault, and only from it.

The older `TestCrashIsLegal` ([crash-is-legal]) checks the exact set of
states a crash may leave, but its reference was written beside the disk,
so it checks that the disk does what its author meant;
`TestCrashWithinBounds` is the independent check, of bounds rather than
the exact set.

## What they found

Eleven bugs in the models, each a behaviour no real system has, so each
could have reported a bug that wasn't there or hidden one that was. Four
changed what a program sees in ordinary use:

1. **Two appends at one offset** (disk). A write read the file's end, or
   the handle's offset, before waiting its turn, so two goroutines
   appending through `O_APPEND` handles, or writing through one shared
   handle, could land at the same offset, the later overwriting the
   earlier. A nightly run of the HSM example hit it. Fixed
   ([append-is-atomic]); `fs/concurrent-writes` and `TestLinearizable`
   fail on the old code.
2. **A failing fsync forgot later writes** (disk). The writes a failed
   `Sync` drops were chosen after the error's latency, so a write another
   goroutine made meanwhile was dropped too, and lost at the next crash
   though its own `Sync` succeeded. Found in an audit of the disk after
   the first. Fixed: a failed `Sync` drops the writes pending when it
   started ([fsync-error-forgets]).
3. **Writes interleaved on one connection** (network). A `Write` parked
   on a full window let another goroutine's `Write` in, mixing their
   bytes; Go holds a `net.Conn`'s write lock for a whole `Write`. Fixed
   ([writes-whole]); `net/concurrent-writes` and `TestNetLinearizable`
   fail on the old code.
4. **Rename onto a directory** (disk). The disk followed `rename(2)`,
   replacing an empty directory and accepting a directory renamed onto
   itself; `os.Rename` refuses both. A program doing that passed in
   simulation and failed in production. Found by `TestLinearizable`
   against the reference model; fixed, and `fs/rename` now has the cases.
   The `blobfs` example had the same bug, and the new cases caught it.

Layer 2 found seven more, all error kinds on paths a program rarely
takes; none changed what a successful operation does, and the
determinism golden didn't move:

5. `Link` of a directory onto an existing name gave `EPERM`; Linux says
   `EEXIST`.
6. `Rename` with the old name missing and the new one under a file gave
   `ENOENT`; Linux says `ENOTDIR`.
7. `Rename` of a directory into itself onto a file gave `ENOTDIR`; Linux
   says `EINVAL`.
8. `Preallocate` through a read-only or closed handle returned nil;
   `fallocate` says `EBADF`.
9. `Fdatasync` on a closed handle said "file already closed"; the system
   call says `EBADF`.
10. `MmapRead` of a non-empty file through a write-only handle returned
    the contents; `mmap` says `EACCES`.
11. `RemoveAll` returned `ENOENT` when another goroutine removed the
    name while it waited its turn; `os.RemoveAll` calls that done (found
    by `TestLinearizable` with the wider operations).

## Not yet compared

- **File system**: 16 helpers aren't compared with the OS on random
  sequences (`File.Name`, `ReadDir` and `Readdir` on a handle,
  `Chtimes`, `SyncDir`, `FreeSpace`, `MkdirTemp`, `CreateTemp`,
  `Create`, `Open`, `WriteFile`, `DirFS`, `Glob`, `Walk`, `WalkDir`,
  `Readdirnames`); most have one fixed case in the contract suite.
  `TestModelCoversTheSurface` lists each with its reason. `Getwd` and
  `Abs` touch no file; their own test pins them.
- **Network**: the socket options and typed UDP forms of `net`'s types
  are reached through `dst` helpers; `File`, `SyscallConn`, `AcceptTCP`,
  the `Msg` forms and `MultipathTCP` aren't supported
  ([Limits](/limits)). 6 methods the simulation has are compared with
  nothing but its own tests (`SetDeadline`, `SetWriteDeadline`,
  `LocalAddr`, `RemoteAddr`). `TestNetSurfaceAccountedFor` lists
  each.

Work under way closes these gaps. The
[fault specification](/reference/fault-spec#what-the-simulation-lacks)
lists them in full.

**Layer 4: the oracles.** Two jobs run by hand (the `oracle` workflow)
compare the simulation with real systems, and their results are cited
row by row in the [fault specification](/reference/fault-spec). The
crash oracle (`tools/oracle/crash`) replays a real file system's block
writes to every crash point. The network oracle (`tools/oracle/net`)
runs one program, written against `*dst.World`, on the simulated
network and between two network namespaces on a real kernel, with
partitions, silence, kills and reboots made by the firewall and
signals, and compares what the client saw and when. Each difference it
found was either fixed in the simulation or is listed in
[Limits](/limits).

## What the checks don't promise

They hold the models to `os` and `net` on Linux and macOS as Go shows
them, and to the fault rules in [the fault model](/reference/fault-model).
They don't model a particular file system's or kernel's timing, ext4's
or your SSD's quirks, or real TCP's congestion control: test those on
real infrastructure ([Why simulate?](/start/why#where-dst-is-less-valuable)).
