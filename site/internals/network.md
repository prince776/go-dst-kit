# The simulated network

Hosts get ordinary `net.Conn`, `net.Listener` and `net.PacketConn`
values. A host's address is its name: a process on `h.Host("db1", ...)`
listens at `db1:port`. [The fault
model](/reference/fault-model#network-device-simnet) has the exact
rules.

## Streams

Connections behave like TCP:

- Bytes arrive **in order, exactly once**, after a latency: a floor plus
  an exponential tail, drawn per seed; in a quarter of the seeds with
  `link.latency-spike`, twenty times the mean.
- Each direction holds a **window** of bytes written and not yet read
  (64KiB to 4MiB, drawn per run): a `Write` blocks while it is
  full, until the peer reads, the write deadline, or a reset.
- A **partition**, symmetric or one-way, stalls traffic without losing
  it; the heal delivers what was held. Dials into it wait for the heal
  or their deadline.
- A **powered-off host is silent**: its peers' reads wait until their
  deadline, or until it boots and answers their next packet with a
  reset. A dial to it retransmits its SYN (after 1s, 2s, 4s, ...) and
  connects or is refused once the host is back, or fails with
  `ETIMEDOUT` after 127s.
- A **killed** process's host stays up and its kernel closes the
  process's sockets: peers read what it wrote, then EOF (a reset where
  it left input unread), and their next write is reset; dials to its
  ports are refused.
- A **reset** arrives in order and discards unread data, like a TCP RST.
  Closing with unread input sends one, as on Linux. `link.reset` also
  resets connections at random.
- Deadlines follow the virtual clock.

## What it promises

Each is a law with a test that fails when it stops holding:

- **Without faults it behaves like `net`** ([behaves-like-net]): the
  network contract suite passes against both.
- **A stream is exact** ([stream-is-exact]): in order, once, unless reset.
  Loss on a lossy link only delays ([loss-delays]); a partition only
  stalls ([partition-stalls]).
- **Concurrent use is one operation at a time**
  ([net-linearizable]): whatever goroutines use a connection or a UDP
  socket at once see what the same operations give run one at a time, in
  an order that keeps each before those that started after it ended.
- **A Write is whole** ([writes-whole]): Writes to one connection from
  goroutines at once arrive one after another, each whole, as Go's write
  lock on a `net.Conn` makes them.
- **One Dial, at most one connection** ([dial-arrives-once]), and a dial
  whose host lost power before it connected never connects
  ([dial-dies-with-boot]).
- **Power off is silent; kill closes** ([crash-is-silent],
  [kill-closes-sockets]); what a partition holds of a powered-off
  host's writes dies with it ([power-loss-drops-held]).
- **A window bounds what is in flight** ([write-window]).
- **Link behaviour is per link and run** ([links-per-seed]): a slow or
  lossy link stays so whatever the traffic.

What it doesn't model: bandwidth (links have latency and loss, no
throughput cap), `CloseWrite` (half-close), ICMP errors for UDP, and
anything about real TCP's congestion control. Each fault's exact rules
are in [the fault model](/reference/fault-model#network-device-simnet).

## Datagrams

UDP delivers whole datagrams or nothing, each with its own latency, so
they reorder. `link.udp-loss` loses up to 20% and `link.udp-dup`
duplicates up to 5%. Partitions, powered-off hosts and unbound ports
drop them (with no ICMP error); a socket's receive buffer holds 256, so
a paused host keeps up to 256 for when it resumes.

## Gray failure

The hardest failures are slow or flaky components, not outages. With
`faults.Gray()`:

- some **links are slow** (added latency) or **lossy** (segments lost and
  retransmitted after a timeout, stalling the stream);
- a partition's **heal may reset** the connections across it, like a
  middlebox that forgot them;
- in some seeds, links **block UDP** while TCP still flows, like a
  firewall rule;
- some **hosts are slow** (their goroutines keep stalling), and some
  disks are slow or stall.

About a third of gray seeds are **mild**, with one or two kinds on, for
checks that hold only inside an envelope. Slow links stay slow through
recovery: timeouts must outlast the slowest path.

## Above the network

`dsthttp` runs `net/http` servers and clients over the World's network,
and `dstgrpc` does the same for gRPC; handlers and stubs don't change.
