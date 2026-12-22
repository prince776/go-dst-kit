# How the models are checked

A bug the simulation reports is only as real as the simulated disk and
network that produced it. Each of them has to meet two properties:

- **Soundness:** it does only what a real disk or network may do, so it
  never invents a bug.
- **Coverage:** with faults turned on, it can do everything a real one
  may do that matters, so it doesn't hide a bug.

Four layers of tests check these properties. This page describes what
each layer covers. The [fault specification](/reference/fault-spec)
lists, rule by rule, what each fault may and may never do, which test
holds it there, and the real-system evidence for it.

## Layer 1: one operation at a time, against the real thing

**A reference file system, checked against the operating system.**
`internal/fsmodel` is a sequential POSIX file system as the `os` package
presents it. It models names, hard links, directories, handles with
offsets and flags, and every operation's result and error kind, but no
crashes. It is written from POSIX and the `os` package, not from the
simulated disk.

`TestModelIsTheOS` holds the reference to the real operating system. It
runs 300 random sequences of 80 operations on a real directory, and
requires every result and the final tree to be equal
([model-is-the-os]). Every kind of operation must both succeed and fail
somewhere, so the test can't pass by avoiding cases. It runs on Linux
and macOS. Where `os` differs from POSIX, the model follows `os`:

- `os.Rename` refuses an existing directory as the new name (`EEXIST`).
- `WriteAt` on an `O_APPEND` handle is refused.

**The simulated disk, linearizable against the reference.**
`TestLinearizable` runs 4 goroutines that each make 8 random operations
on one disk at the same time, under 400 schedules. The operations cover
every kind, on their own handles and on shared ones, with and without
`O_APPEND`. The resulting history must be linearizable against
`internal/fsmodel`, which the kit's own `check.Linearizable` decides.
That means the results must be those of the operations run one at a
time, in an order that keeps each operation before any operation that
started after it ended ([linearizable]).

The same test also runs on a disk that stalls with a slow fsync (200
schedules), and on one that fails reads, writes, fsyncs and directory
operations at random (200 schedules). There, a failed operation must
have done nothing. As a negative case, a disk whose append is a seek
followed by a write must be caught within 50 schedules.

**The simulated network, the same way.** `TestNetLinearizable` checks
two things under 200 schedules:

- A TCP connection with two goroutines writing and two reading at each
  end at once. Writes are up to 60 bytes into a 32-byte window, so
  writers park.
- A UDP socket on each host, with two senders and two receivers.

The model is simple. A stream delivers its writes' bytes whole, in
order, once, and then EOF after the close. A socket hands over each
datagram whole and once, and without faults every datagram arrives
([net-linearizable]). As a negative case, a connection whose `Write` is
two half writes must be caught within 50 schedules.

**Contract suites, run against both.** `device/devicetest` holds 22
file-system checks and 17 network checks (11 for streams, 6 for
datagrams). Each runs against the
simulated device and against the real `os` and `net` packages
(`internal/worldtest`'s `TestFSContract` and `TestNetContract`). The
expected behaviour is therefore the operating system's own, not the
kit's ([behaves-like-os], [behaves-like-net]). Among them:

- `fs/concurrent-writes` and `net/concurrent-writes`: goroutines writing
  at the same time.
- `net/half-close`: `CloseWrite` and `CloseRead`.
- `fs/rename`'s directory cases: onto an empty directory, onto itself, a
  file onto a directory, a missing name onto a directory, and a
  directory onto a file.

Six more network checks (`lifecycle/...`) hold the simulated network
to what the runner's faults promise for partitions, power loss and
kills. A real network can't be partitioned on demand, so these run
against the simulation only. The suites are public, so a device of
your own can run them too ([Your own devices](/guides/custom-devices)).

Layer 1 has no crashes, so it can't check durability. The next layers
do.

## Layer 2: random sequences, three ways

Layer 1 checks the models on operations that a test chose. Layer 2
draws the operations at random and compares three parties: the
operating system, the reference model, and the simulation.

**The disk.** `internal/fsmodel` covers the whole file-system surface,
including directory handles, names of the wrong kind (a file where a
directory belongs, or names under a file), `MkdirAll`, `RemoveAll`,
`Truncate`, `Chmod`, `Fdatasync`, `Preallocate`, `MmapRead`, `LockFile`
and `O_SYNC`. It takes the platform as a parameter, because Linux and
macOS differ in a few error kinds ([the
differences](/reference/fault-spec#where-linux-and-macos-differ)).

- **The OS is the model** ([model-is-the-os]): `TestModelIsTheOS`, on a
  real directory, on Linux and macOS.
- **The disk is the model** ([behaves-like-os]): `TestDiskIsTheModel`
  runs 300 random sequences of 80 operations, one at a time, on the
  simulated disk with Linux's answers. Every result and the final tree
  must be the model's, and every kind of operation must succeed at
  least 20 times.
- **Fuzzing:** `FuzzModelIsTheOS` and `FuzzDiskIsTheModel` let
  `go test -fuzz` choose the operations.
- **A surface guard** ([model-covers-the-surface]):
  `TestModelCoversTheSurface` reads `dst.FS`, `dst.File` and every
  function of package `dst` that takes one. It fails if any of them is
  neither exercised by the model nor listed with the reason it isn't, so
  a new method fails it until someone decides how to check it.

**Goroutines.** Locks, channels and timers have no single right answer,
so here the *set* of outcomes is compared. `internal/outcomes` and
`internal/sched`'s `TestChanMatchesGo` generate small programs of two to
four goroutines, and a model of Go's rules lists every outcome each
program can have. Then:

- **The simulation reaches every one that some order of the goroutines'
  steps gives, and none that Go doesn't allow**
  ([sync-matches-go], [timers-match-go], [chan-matches-go]). An outcome
  that no seed finds is a class of bugs the kit would miss. One that Go
  can't produce is a false alarm.
- **Real Go stays within the model.** For locks, `WaitGroup`, `Cond`,
  `Once`, atomics and timers, `TestModelMatchesRealGo` runs the programs
  on real Go with random delays, so the model itself is checked. (Which
  of several waiters a `Signal` wakes isn't: a helper goroutine keeps
  broadcasting, so that every program ends.)

**The network.** `TestNetIsTheModel` ([net-behaves-like-os]) runs random
scripts of 60 socket operations, each with the result a network must
give. The operations are `Write`, `Read`, `CloseWrite`, `CloseRead` and
`Close` at the two ends of a TCP connection, and datagrams between two
UDP sockets, read into buffers that may be too small. The scripts run on
the operating system's loopback (15 scripts) and on the simulated
network (300).

The scripts keep to behaviour that doesn't depend on timing or on the
platform. That leaves out a `Write` to a peer that closed or shut its
reading side, a `Close` with unread input, a `Read` after `CloseRead`
once the peer wrote, and a shutdown after the peer closed.

`TestNetSurfaceAccountedFor` ([net-surface-accounted]) does for
`*net.TCPConn`, `*net.TCPListener` and `*net.UDPConn` what the disk's
surface guard does. Every method is either on the simulated type, with
the test that checks it named, or listed as missing with the reason.

**Half-close.** Simulated connections have `CloseWrite` and `CloseRead`
([half-close]). After `CloseWrite`, the peer reads everything written
and then EOF, and can still write back. After `CloseRead`, reads return
EOF and whatever arrives is dropped. A simulated connection is not a
`*net.TCPConn`, so `dst.CloseWrite(c)` and `dst.CloseRead(c)` call these
methods on any connection that has them.

## Layer 3: faults within bounds

Layers 1 and 2 have no faults. Layer 3 checks what each fault may do
against its rule in the [fault specification](/reference/fault-spec):
the real event it stands for, what it may do, what it must never do, and
which test holds it there.

**Crashes** ([crash-within-bounds]). `TestCrashWithinBounds` keeps a
durability reference that knows only what a program can know about its
own operations. For each name, it tracks the bytes any write put at each
offset, what the last successful fsync covered and what touched it
since, and whether a directory fsync came after the name's last create
or remove. It shares no code or vocabulary with the disk.

The test runs 300 seeds per crash mode, with torn writes, holes,
unordered directory changes and power loss inside I/O all turned on.
After each of three crashes per run, it requires that:

- durable names are present, and names never made or durably removed
  are absent;
- no file holds a byte that no write put at that offset;
- fsynced bytes that nothing touched since are unchanged.

Breaking the disk's file fsync, its directory fsync, a hole's page or a
torn write's range each makes the test fail.

`TestCrashIsLegal` ([crash-is-legal]) checks the exact set of states a
crash may leave. Its reference was written beside the disk, so it checks
that the disk does what its author meant. `TestCrashWithinBounds` is the
independent check, of bounds rather than of the exact set.

**Network faults** ([net-faults-within-bounds]).
`TestNetFaultsWithinBounds` reruns layer 1's histories with every link
slow and lossy, and with datagrams lost at a rate of 0.3 (100
schedules). The connection must still be a byte stream, because a lost
segment only delays it, and a datagram is received at most once, and
whole. With `link.udp-dup` turned on instead, some schedule must receive
a datagram twice. Duplication comes from that fault, and only from it.

## Layer 4: the oracles

Two jobs, run by hand, compare the simulation with real systems. Their
results are cited row by row in the [fault
specification](/reference/fault-spec).

- **The crash oracle** (`tools/oracle/crash`) runs workloads on real
  file systems, records the block writes, and replays them to every
  crash point. It then checks the shapes the simulated disk's faults
  allow against the shapes the real file systems left.
- **The network oracle** (`tools/oracle/net`) runs one program, written
  against `*dst.World`, both on the simulated network and between two
  network namespaces on a real Linux kernel. It makes partitions,
  silences, kills and reboots with the firewall and with signals, and
  compares what the client saw and when. Each difference is either
  matched by the simulation or listed in [Limits](/limits).

## What isn't compared yet

- **File system:** every method of `dst.FS` and `dst.File`, and every
  `dst` function that takes one, is compared with the operating system
  on random sequences, except `Getwd`, `Abs` and `Chdir`. The working
  directory is the World's, not the disk's: the model covers the Stat
  `Chdir` makes of its directory, and the worldtest contract checks pin
  the resolution against it (`TestModelCoversTheSurface` lists them
  with that reason).
- **Network:** the socket options and typed UDP forms of `net`'s types
  are reached through `dst` helpers. `File`, `SyscallConn`, `AcceptTCP`,
  the `Msg` forms and `MultipathTCP` aren't supported ([Limits](/limits)).
  Six methods of the simulation are compared only with its own tests:
  `SetDeadline` and `SetWriteDeadline` on connections and UDP sockets,
  and a connection's `LocalAddr` and `RemoteAddr`.
  `TestNetSurfaceAccountedFor` lists each.

The [fault specification](/reference/fault-spec#what-the-simulation-lacks)
lists every gap in full.

## What the checks don't promise

The checks hold the models to `os` and `net` on Linux and macOS, as Go
presents them, and to the rules in [the fault
model](/reference/fault-model). They don't model a particular file
system's or kernel's timing, the quirks of ext4 or of your SSD, or real
TCP's congestion control. Test those on real infrastructure ([Why
simulate?](/start/why#where-dst-is-less-valuable)).
