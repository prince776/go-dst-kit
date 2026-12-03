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
file-system checks and 7 network checks, each run against the simulated
device and against the real `os` and `net` (`internal/worldtest`'s
`TestFSContract` and `TestNetContract`), so the expected behaviour is
the OS's own, not ours ([behaves-like-os], [behaves-like-net]). Among
them: `fs/concurrent-writes` and `net/concurrent-writes` (goroutines
writing at once), and `fs/rename`'s directory cases (onto an empty
directory, onto itself, a file onto a directory, a missing name onto a
directory, a directory onto a file). The suites are public, so a device
of your own runs them too ([Your own devices](/guides/custom-devices)).

What layer 1 can't see: durability. It has no crash, so what survives
one is the next layers'.

## What they found

Four bugs in the models, each a behaviour no real system has, so each
could have reported a bug that wasn't there or hidden one that was:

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
   started ([fsync-error-forgets]). Layer 1 can't see this one; it shows
   only after a crash.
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

## Layer 2: random operations through the model, with faults

::: warning To be written
Random differential testing of the simulated disk through the reference
model, with faults and a coverage guard. Being built; this section will
say what it checks and what it found once it lands.
:::

## Layer 3: a specification per fault

::: warning To be written
A written specification and a property test for each fault: what it
may do, what it may not, and checks that every allowed outcome happens.
Being built; this section will follow layer 2.
:::

## What the checks don't promise

They hold the models to `os` and `net` on Linux and macOS as Go shows
them, and to the fault rules in [the fault model](/reference/fault-model).
They don't model a particular file system's or kernel's timing, ext4's
or your SSD's quirks, or real TCP's congestion control: test those on
real infrastructure ([Why simulate?](/start/why#when-not-to-use-it)).
