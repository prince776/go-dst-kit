# Fault specification

::: info
[The fault model](/reference/fault-model) says what the simulator does. This page says why each fault is one a real system produces, how far it may go, and which test holds it there. It is the reference the simulated disk and network are validated against.
:::

Two properties are checked for each device:

- **Soundness**: everything the simulation does, a real system can do. A violation is a false finding: a test fails on a state no real machine reaches.
- **Completeness**: what real systems do under the modelled faults, the simulation can do. A violation is a missed bug.

Each row gives the fault, the real event it stands for, what it may do, what it must never do, and the test that would fail if it did. "S" and "C" mark which property a test checks.

## How to read the evidence column

- **Tested here** means a test in this repository compares the simulation with the operating system itself, on Linux and macOS.
- **Verified** means the source was read (2026-12-04) and says what the row relies on; a note says where it says less.
- **Recalled** means the source is named from memory and was not re-read. Treat it as a pointer, not a citation.
- **None** means the bound is the kit's own reading of what a correct device may do.

## The disk without faults

| Behaviour | Must hold | Checked by | Evidence |
|---|---|---|---|
| Every operation's result and error kind | Equal to the `os` package's on a real directory | `internal/fsmodel` `TestModelIsTheOS` (model = OS), `device/simdisk` `TestDiskIsTheModel` (disk = model), the contract suite (S, C) | Tested here |
| Concurrent operations | Equivalent to some one-at-a-time order that respects real time | `TestLinearizable` (S) | Tested here, through the model |
| Operations the model leaves out | Listed, each with a reason | `TestModelCoversTheSurface` | n/a |

### Where Linux and macOS differ

The simulated disk follows Linux, the platform the systems under test run on. The model takes the platform as a parameter and is checked against both.

| Operation | Linux | macOS |
|---|---|---|
| `Link` of a directory onto an existing name | `EEXIST` | `EPERM` |
| `Rename`, old name missing, new name under a file | `ENOTDIR` | `ENOENT` |
| `Rename` of a directory into itself, onto a file | `EINVAL` | `ENOTDIR` |
| `dst.Preallocate` | `fallocate`: `EBADF` on a closed or read-only handle | does nothing, returns nil |
| `dst.Fdatasync` on a closed handle | `EBADF` | "file already closed" |
| A second `CloseWrite` on a connection | nil (not tested on Linux here) | "socket is not connected" |

Two rules are the `os` package's on every platform, not POSIX's: `os.Rename` refuses an existing directory as the new name (`EEXIST`), and `WriteAt` on an `O_APPEND` handle is refused even after `Close`.

## Disk faults

| Fault | Real event | May | Must never | Checked by | Evidence |
|---|---|---|---|---|---|
| Crash (power loss), harsh mode | Power cut with dirty pages in the cache | Lose any unsynced write, truncate or directory change; keep a later one and lose an earlier one across files | Lose data a completed `fsync` covered, or a name a completed directory `fsync` covered; leave a byte no write put at that offset; bring back a name durably removed | `TestCrashWithinBounds` (S), `TestCrashIsLegal` (S), `TestCrashExplores` (C) | Verified: [POSIX `fsync`](https://pubs.opengroup.org/onlinepubs/9799919799/functions/fsync.html) (a completed `fsync` is durable only where `_POSIX_SYNCHRONIZED_IO` is defined, and the promise that data is "recorded on the disk" is in its rationale, not its normative text); [Pillai et al., OSDI 2014](https://www.usenix.org/conference/osdi14/technical-sessions/presentation/pillai) (writes to different files persist out of order on most file systems) |
| Crash, ordered mode | The same, on a file system with an ordered journal | Lose a suffix of the operations | Keep a later operation without an earlier one (except a file's own pages with `disk.holes`, below) | `TestCrashIsLegal` (S) | Verified: [ext4 `data=ordered`](https://docs.kernel.org/admin-guide/ext4.html) (data is written out before its metadata is committed) |
| `disk.torn` | A write partly on the platter when power went | Leave a prefix of the first lost write of a file | Change a byte outside that write's range; tear a synced write | `TestCrashWithinBounds` (S) | Verified: [Pillai et al., OSDI 2014](https://www.usenix.org/conference/osdi14/technical-sessions/presentation/pillai) (no file system they tested makes a multi-block append atomic; a prefix may persist) |
| `disk.holes` | Writeback out of order on a file system that writes data before the size that covers it (ext4 `data=ordered`, XFS) | Leave each page of what was durable with its old or its new content, independently; keep what the writes appended up to a page boundary | Leave an appended page without the ones before it, or a size past the data that reached the disk (zeros the program never wrote); touch a durable page no write has touched since its `fsync`, another file's data, or a directory change | `TestHolesOrderedKeepSynced` (S), `TestCrashHoles` (S, C), `TestCrashWithinBounds` (S), `TestHolesOncePerFile` | Verified by the [crash oracle](#the-crash-oracle), run of 2026-12-04 on Linux 7.0.0-1020-azure: ext4 (`data=ordered`) and XFS both recovered to a later overwrite without an earlier one, and on no default configuration to an appended page that was missing, zero, or ahead of an earlier one. Verified: [Pillai et al., OSDI 2014](https://www.usenix.org/conference/osdi14/technical-sessions/presentation/pillai) (Table 1: overwrites are not ordered on ext4 and XFS; "successive appends to the same file are persisted in order") |
| `disk.data-writeback` (off unless a test enables it) | The same crash on a file system that doesn't order data before the size (ext4 `data=writeback`, ext2) | Leave the file at its durable or its written size, each page its durable content, its written content or, past the durable end, zeros | Leave a byte that is none of those; touch another file or a directory change | `TestCrashDataWriteback` (S, C), `TestHolesOrderedKeepSynced`, `TestCrashWithinBounds` (S) | Partly. The same oracle run saw one shape: on ext4 `data=writeback,nodelalloc`, a size covering appended pages that read as zeros (with delayed allocation, the default, it did not). The fault also allows a mix of zero and written pages inside the appended range, which this run didn't see; [Pillai et al.](https://www.usenix.org/conference/osdi14/technical-sessions/presentation/pillai) report it for the writeback modes (Table 1: appends to one file not persisted in order on ext2, ext3 and ext4 in writeback mode) |
| `disk.dirs-unordered` | Directory changes journalled per directory, not as one log | Keep a later directory change and drop an earlier one | Break one name's own order of changes; split a rename; let one directory's `fsync` cover another's | the `[dirs-unordered]` tests (S), `TestDirsOwnStream` | None |
| `disk.power-loss-in-io` | Power lost inside a system call | Lose power partway through an operation; the host restarts | Return a successful sync to the program as durable when power was lost inside it | `TestIOPowerLossRestarts`, `TestCrashWithinBounds` | None |
| `disk.errors.fsync` | Writeback error reported once by `fsync` | Fail with `EIO`; the file's then-unsynced writes are never durable though a later `fsync` succeeds | Affect another file, or writes made after the failing call started | `TestFsyncErrorForgets` (S) | Verified: [Rebello et al., USENIX ATC 2020](https://www.usenix.org/conference/atc20/presentation/rebello) (ext4, XFS and Btrfs mark the pages clean after a failed `fsync`, and PostgreSQL's retried `fsync` succeeded without writing the data). Recalled: the name "fsyncgate" |
| `disk.errors.write`, `.read` | Media error | Fail with `EIO` after a delay | Transfer a byte or move an offset | `TestIOErrorDoesNothing`, `TestLinearizable` with injected errors (S) | None |
| `disk.errors.meta`, `.nospace`, `.dir-fsync`, `.close` | Directory block or inode-table errors | Fail the directory operation; `Close` still closes | Leave the operation half done | `TestMetaErrorDoesNothing`, `TestLinearizable` (S) | Verified: [`close(2)`](https://man7.org/linux/man-pages/man2/close.2.html) (Linux releases the descriptor even when `close` fails) |
| `disk.full` | No space left | Short write then `ENOSPC`; creates fail | Lose anything already written; grow | `TestFullStaysFull` | None |
| `disk.stall`, `disk.slow` | A device that stops answering, or a slow `fsync` | Delay every operation | Change any result | `TestDiskStall`, `TestLinearizable` with stalls (S) | None |
| `disk.corrupt` | Bit rot; a misdirected write | Flip a bit or replace a page with another page of the file, silently | Report an error; touch a second file | `TestCorrupt` | Verified: [Bairavasundaram et al., FAST 2008](https://www.usenix.org/conference/fast-08/analysis-data-corruption-storage-stack) (silent corruption in production, including lost and misdirected writes) |

### The crash oracle

`tools/oracle/crash` runs a small workload of unsynced writes on real file systems mounted over `dm-log-writes`, replays the recorded block writes to every point, mounts what a crash there would leave and classifies the tree. It is run by hand (the `oracle` workflow), as evidence for the rows above, not as a gate.

The run of 2026-12-04, Linux 7.0.0-1020-azure, 8 to 56 crash points per configuration and way of running the workload:

| Shape after a crash | ext4 `data=ordered` | ext4 `data=writeback` | ext4 `nodelalloc` | ext4 `data=writeback,nodelalloc` | XFS | Btrfs |
|---|---|---|---|---|---|---|
| A later overwrite on disk, an earlier one not | yes | yes | yes | yes | yes | no |
| A size covering appended pages that read as zeros | no | no | no | yes | no | no |
| A later appended page there, an earlier one not | no | no | no | no | no | no |
| Part of one three-page write | no | no | no | no | no | no |
| A later directory change kept, an earlier one lost | no | no | no | no | no | no |
| Data covered by an `fsync` lost | no | no | no | no | no | no |

The overwrite shape needed writeback asked for out of order (`sync_file_range`); the zero pages needed a journal commit before writeback (an `fsync` of another file). A "no" means this workload didn't produce it, not that the file system can't: the three-page write always went down as one block write, and the create, rename and second create were always committed together, so the rows for `disk.torn` and `disk.dirs-unordered` take no evidence from this run.

The method's limit: `dm-log-writes` replays prefixes of the block writes in the order the file system submitted them. It shows what the file system orders. It doesn't show what a drive that reorders or drops unflushed writes in its cache would add.

## Network faults

| Fault | Real event | May | Must never | Checked by | Evidence |
|---|---|---|---|---|---|
| None | A healthy TCP connection and UDP socket | Deliver | Lose, repeat, reorder or invent a byte of a stream; split one `Write` around another; hand over a datagram twice or in part | `TestNetLinearizable` (S), `TestNetIsTheModel` (S, C), the contract suite | Tested here, on loopback |
| `link.cut`, `link.cut-one-way` | A partition | Hold everything that crosses it; after the heal deliver it at the sender's next retransmission (a dial: at its SYN's), in order | Deliver across it; lose a stream's bytes at the heal; deliver at the heal what no retransmission carried | `TestPartitionStalls`, `TestHealWaitsRetransmission`, `TestSYNRetransmits`, contract `lifecycle/partition-holds` (S) | Verified by oracle run: data written into a partition healed at 30s arrived at 52.5s (the simulation: 52.7s), a second write at 31s arrived with it and not before; a dial into a partition healed at 20s connected at 36.1s (34.8s). Oracle runs 2026-12-05, Linux 7.0.0-1018-aws and 7.0.0-1020-azure (`tools/oracle/net`; the Azure kernel agreed in each of these) |
| `link.lossy`, `link.slow`, `link.latency-spike` | Packet loss and delay under TCP | Delay a stream by retransmission timeouts | Lose, repeat or reorder a byte | `TestNetFaultsWithinBounds` (S) | Verified: [RFC 6298](https://www.rfc-editor.org/rfc/rfc6298) (the timeout doubles on each retransmission; its recommended 1s minimum is 200ms in Linux, as here) |
| `link.udp-loss`, `link.udp-block` | Datagram loss | Drop a datagram | Duplicate or damage one | `TestNetFaultsWithinBounds` (S) | None |
| `link.udp-dup` | A datagram delivered twice | Deliver a datagram twice | Be the result of any other fault | `TestNetFaultsWithinBounds` (duplication appears with it and never without) | None |
| `link.reset`, `link.heal-reset` | A reset from a middlebox or a peer that lost state | Fail both ends with `ECONNRESET`, once, after what each had already received is read; then EOF to reads and `EPIPE` to writes | Deliver data after the reset; destroy what had arrived before it; report the error twice | the `[heal-may-reset]` tests, `TestCloseWithUnreadInputResets`, `TestErrorReportedOnce` | Verified by oracle run (a peer's `SetLinger(0)` close and its close with unread input, after it wrote "data"): the reads were "data", `ECONNRESET`, EOF and a write then `EPIPE`; with a write first, `ECONNRESET` then `EPIPE` and the reads "data", EOF. The same on macOS loopback. Oracle runs 2026-12-05, Linux 7.0.0-1018-aws and 7.0.0-1020-azure (`tools/oracle/net`; the Azure kernel agreed in each of these) |
| Host power loss | A machine that vanishes | Go silent: no FIN, no reset. A dial to it retransmits its SYN (after 1s four times, then 2s to 32s) and fails with `ETIMEDOUT` after 132.5s | Tell the peer anything | contract `lifecycle/power-loss-is-silent`, `TestSYNRetransmits` | Verified by oracle run (a peer whose firewall drops everything): SYNs at 1.0s, 2.0s, 3.1s, 4.1s, 6.1s, 10.2s, 18.7s, 35.1s and 67.3s, `ETIMEDOUT` at 132.9s to 135.3s; Linux v6.12 `tcp_timer.c` and `ip-sysctl.rst` (`tcp_syn_linear_timeouts` 4, `tcp_syn_retries` 6). Oracle runs 2026-12-05, Linux 7.0.0-1018-aws and 7.0.0-1020-azure (`tools/oracle/net`; the Azure kernel agreed in each of these) |
| Keep-alive (on every connection, as Go sets it) | The kernel probing an idle connection's peer | End a connection whose peer's host lost power, is cut off or is frozen whole (`host.pause`) with `ETIMEDOUT`, 153.6s after the peer last answered (15s idle, 9 probes 15s apart, each timer late by the kernel's timer wheel); reset one whose peer rebooted, at the next probe | End a connection whose peer answers (a host with a paused process does), or one with data unacknowledged; end one sooner than the kernel's timer would | `TestKeepAlive` (S) | Verified: Go 1.25 `net/dial.go` (the defaults: 15s, 15s, 9; on for dialed and accepted connections), Linux v6.12 `tcp_keepalive_timer` (`ETIMEDOUT` when the probes sent reach the count; no probe while data is unacknowledged), `kernel/time/timer.c` (a 15s timer fires after 15.36s). Verified by oracle run: a peer gone silent ended the read with `ETIMEDOUT` at 153.4s to 153.7s (the simulation: 153.6s), with `SetKeepAliveConfig(5s, 2s, 3)` at 11.4s (11.3s); a peer back without the connection after 20s reset it at 30.5s (30.7s); a peer with its process stopped never ended it. Oracle runs 2026-12-05, Linux 7.0.0-1018-aws and 7.0.0-1020-azure (`tools/oracle/net`; the Azure kernel agreed in each of these) |
| Retransmission timeout | The kernel retransmitting data nobody acknowledges | End a connection with data its peer never acknowledges (its host lost power or is frozen whole, or a link is cut either way) with `ETIMEDOUT`, 949.7s after the data was first sent, keep-alive on or off; reset one whose peer rebooted, at the next retransmission (200ms, then 200ms doubling to 120s, after the send) | End a connection whose peer acknowledges in time (a host with a paused process does); end one sooner than the kernel's timer would | `TestRetransmissionTimeout` (S) | Verified: Linux v6.12 `include/net/tcp.h` (`TCP_RTO_MIN` 200ms, `TCP_RTO_MAX` 120s, `TCP_RETR2` 15), `Documentation/networking/ip-sysctl.rst` (15 gives "a hypothetical timeout of 924.6 seconds"), `tcp_timer.c` (`tcp_model_timeout`, `tcp_write_err`), `kernel/time/timer.c` (`calc_index`: the wheel rounds a timer up to its level's granularity, so each late 120s timeout fires after 122.88s). Measured 2026-12-04 on 7.0.0-1018-aws (HZ=1000, `tools/oracle/net/rto.sh`): with the peer's firewall dropping everything, retransmissions at 0.2s, 0.4s, 0.8s, 1.6s, 3.3s, 6.6s, 13.2s, 26.5s, 52.6s, 104.8s, 211.3s, then 122.9s apart to 825.7s, and `ETIMEDOUT` at 948.6s (the model: 949.7s, each step within 1.1s); then the next read EOF and the next write `EPIPE`. With the peer's interface down (same segment: ARP fails) the read ends with `EHOSTUNREACH` at 956.7s, which the simulation doesn't model. A peer with its process stopped never times out. Verified by oracle run: `ETIMEDOUT` at 948.0s; a peer back without the connection after 20s reset it at 26.4s (the simulation: 26.6s). Oracle runs 2026-12-05, Linux 7.0.0-1018-aws and 7.0.0-1020-azure (`tools/oracle/net`; the Azure kernel agreed in each of these) |
| Process kill | The kernel closing a dead process's sockets | Send FIN, or a reset if input was unread; answer what arrives later with a reset, which the peer that already read EOF sees as EOF on reads and `EPIPE` on writes | Leave the peer waiting | contract `lifecycle/kill-sends-fin`, `TestHalfClose`, `TestKillClosesSockets`, `TestErrorReportedOnce` | Verified by oracle run (the peer process killed): read EOF, a write succeeded, then read EOF and writes `EPIPE`. Oracle runs 2026-12-05, Linux 7.0.0-1018-aws and 7.0.0-1020-azure (`tools/oracle/net`; the Azure kernel agreed in each of these) |

## What the simulation lacks

These are completeness gaps: a program that uses one cannot do so in a simulation, or is not compared with the operating system when it does.

**File system**: every method of `dst.FS` and `dst.File` and every `dst` function that takes one is compared with the operating system on random sequences (`internal/fsmodel/surface_test.go` fails if one is added and not covered). A directory handle is listed once, whole: where a second listing starts after the directory changed is the platform's own. Times are compared only as `Chtimes` sets them.

**Network**: the socket methods of `*net.TCPConn`, `*net.UDPConn` and `*net.TCPListener` are reached through `dst` helpers of the same name. [Limits](/limits) lists which are accepted with no effect and which are not supported (`AcceptTCP`, `File`, `SyscallConn`, the `Msg` forms, `MultipathTCP`). `device/simnet/surface_test.go` fails if a method of those types is unaccounted for. Six are compared with nothing but the simulation's own tests: `SetDeadline`, `SetWriteDeadline`, `LocalAddr`, `RemoteAddr` on a connection; `SetDeadline`, `SetWriteDeadline` on a socket.

**Not modelled at all**: a failed `fsync`'s pages being evicted (reads returning the old data), a lost `chmod`, a write to a peer that has closed (the script leaves it out because real TCP's answer depends on timing).

## How independent the references are

- `internal/fsmodel` was written from POSIX and the `os` package and is held to the operating system by test. It is independent of the disk in fact.
- The durability reference in `TestCrashWithinBounds` knows only what a program can observe of its own operations. It shares no code or vocabulary with the disk.
- `TestCrashIsLegal`'s reference model was written beside the disk and uses its terms (pending operations, pages, modes). It checks that the disk does what its author meant, which is weaker than checking that the author was right. A second exact model written only from this page would close that; `TestCrashWithinBounds` is the first step and checks bounds, not the exact set of legal states.
- Nothing yet compares a crash on the simulated disk with a crash on a real file system. See the proposals in the validation plan.
