# Limits

What a passing sweep doesn't tell you.

## Only what goes through the World is simulated

A dependency that starts its own goroutines, sleeps or does I/O escapes
the simulation and needs an adapter like `dsthttp`, or a fake
([Escapes](/guides/escapes)). Many escapes are caught, not all:

- a goroutine blocked outside the World is reported (a failure with
  `-dst.strict`);
- a goroutine started outside the World waiting on a simulated context,
  or a file or socket used after its process died, fails the run;
- runs that differ fail the determinism check;
- `dstlint` flags escapes in your own code.

## Map iteration order

Go randomizes it per process, beyond the simulation's control. If it
decides behaviour, the determinism check reports the seed. Sort the keys.

## Atomics and data races

Goroutines switch only at World operations, including dst's typed
atomics (`dst.Int64`, `dst.Pointer[T]`, ...), so lock-free code using
them is explored. Plain `sync/atomic` and memory accesses are not. A loop
spinning on a `sync/atomic` must call `w.Yield()`, or the goroutine it
waits for never runs.

`-race` can't see races between simulated goroutines, since each
hand-off orders one before the next. It still catches a simulated
goroutine racing a raw one, failing that seed. For the rest, run the
ordinary tests under `-race`.

## Exploration is random, not exhaustive

A sweep samples schedules and fault timings, so a pass is evidence, not
proof. Rare interleavings need many seeds: run a long sweep nightly.
Guided exploration gets there sooner, but still samples.

## Replay needs the same code, kit, Go and architecture

A seed replays exactly only with the same code, go-dst-kit version, Go
release and CPU architecture (arm64 fuses floating-point operations that
amd64 doesn't, so a Mac and Linux CI can disagree). Otherwise the bug
stays real but its seed stops finding it, so give a fixed bug its own
small test. The corpus flags entries that drift after a Go or kit
upgrade ([Compatibility](/reference/compatibility)).

## Goroutine identity reads the runtime's internals

The kit reads the g pointer in assembly on amd64 and arm64 (two
instructions), and elsewhere parses `runtime.Stack`'s first line (about
2µs, under the runtime's print lock). A Go release could break either;
CI tests both on Go 1.25 and the latest stable (`internal/goid`) before
the kit claims support.

## Not modelled yet

- **Bandwidth limits.** Links have latency and loss, not throughput caps.
- **A failed fsync's pages being evicted.** After a failed fsync, reads
  still return the written data until a crash.

## Socket methods of the net package's concrete types

A World's network returns `net.Conn`, `net.Listener` and
`net.PacketConn`. A simulated socket is not a `*net.TCPConn`,
`*net.UDPConn` or `*net.TCPListener`, so a type assertion to one fails
in a simulation. Use the `dst` helper of the same name instead
(`dst.CloseWrite(c)`, `dst.SetNoDelay(c, true)`, `dst.ReadFromUDP(pc, b)`,
`dst.SetAcceptDeadline(ln, t)`): each calls the socket's own method when
it has one and returns `errors.ErrUnsupported` when it doesn't.

- **Accepted, with no effect in a simulation:** `SetNoDelay`,
  `SetReadBuffer`, `SetWriteBuffer`, and `SetLinger` with any value but
  0. No Nagle delay or socket buffer size is modelled.
- **Keep-alive is modelled for the cases that end a connection.** It is
  on by default with Go's settings (15s idle, a probe every 15s, 9
  probes), and `SetKeepAlive`, `SetKeepAlivePeriod` and
  `SetKeepAliveConfig` change it. A connection whose peer's host lost
  power, is cut off or is frozen whole fails with `ETIMEDOUT` after 153.6s
  without an answer; a probe that reaches a rebooted host draws a reset.
- **The retransmission timeout is Linux's default, at one schedule.** A
  connection with data that is never acknowledged fails with
  `ETIMEDOUT` 949.7s after the data was sent, as Linux with
  `tcp_retries2` = 15, a 1000Hz kernel and a round trip far below 200ms
  (948.6s measured on a real kernel, see the
  [fault spec](/reference/fault-spec)). Not modelled: a round trip long
  enough to raise the retransmission timeout above its 200ms floor (a
  real one gives up later), another `HZ` (250Hz gives about 935.6s), a
  changed `tcp_retries2`, and `TCP_USER_TIMEOUT`. A powered-off peer on
  the same Ethernet segment is silent here; on Linux the sender's ARP
  then fails and the read ends with `EHOSTUNREACH` instead, at about the
  same time (956.7s measured). The simulation's silence is a routed or
  cloud network's, where nothing answers for a vanished host.
- **Where the simulated TCP still differs from a kernel's.** The network
  oracle (`tools/oracle/net`) runs the same scenarios on the simulation
  and on Linux; these differences are known and left:
  - A peer that receives a sender's retransmissions hears from it each
    time, so on Linux its own keep-alive doesn't run until the sender
    gives up. Here an end cut off from its peer's answers times out by
    keep-alive on its own schedule, whatever the peer retransmits. (Not
    measured.)
  - A reset sent into a partition is lost on a real network: the other
    end learns of it at its next packet. Here the reset is held and
    arrives when the partition heals. (Not measured.)
  - A host frozen whole can't be made on a real kernel by the oracle.
    That what was sent to it arrives at the sender's next
    retransmission after it thaws is by analogy with a partition.
  - Timers are a 1000Hz kernel's with a round trip far below 200ms. A
    kernel's timer fires up to one step of its timer wheel later than
    the simulation's (about 4s on a 64s timer), so a real dial to a
    silent host fails after 132.9s to 135.3s where the simulation says
    132.5s, and a dial into a partition healed at 20s connects at 35.9s
    to 36.1s where the simulation says 34.8s.
  - Only Linux's defaults: `tcp_retries2`, `tcp_syn_retries`,
    `tcp_syn_linear_timeouts` (kernels before v6.5 retransmit a SYN
    after 1s, 2s, 4s and give up after 127s) and `TCP_USER_TIMEOUT`
    can't be set.
- **The typed UDP forms need an IP.** `dst.ReadFromUDP`, `WriteToUDP` and
  the `AddrPort` forms return `dst.ErrHostNotIP` (with the datagram, for a
  read) when the other host has a name and not an IP: a `*net.UDPAddr`
  can't hold `"db"`. Use `ReadFrom` and `WriteTo`, or name the simulated
  host by an IP literal.
- **Not supported:** `AcceptTCP` (it returns a `*net.TCPConn`; use
  `Accept`), `File` and `SyscallConn` (there is no file descriptor;
  `dstlint` reports them), `ReadMsgUDP` and `WriteMsgUDP` and their
  `AddrPort` forms (out-of-band data isn't modelled), `MultipathTCP`.
  `ReadFrom` and `WriteTo` on a connection are `io.Copy`'s fast paths;
  `io.Copy` works without them.

## Overhead in production

Each primitive is the standard one behind an inlined branch, with the
same allocations. Uncontended `Mutex`, `RWMutex`, `WaitGroup` and `Once`
are within noise of `sync`; a channel round trip is about 268ns against
247ns. The exceptions:

- a `Timer` or `Ticker` is one small allocation more;
- `Cond.Signal` and `dst.Call` are one call frame more (about 1.3ns);
- `dst.Select` uses reflection (about 290ns against 53ns native); use
  `dst.Select2` or `dst.Select3` (about 61ns) on hot paths.

Details are in [Performance](/reference/performance).
