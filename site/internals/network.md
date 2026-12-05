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
  it. Nothing tells a sender that the partition healed: what was held
  arrives at the sender's next retransmission after the heal (the
  schedule below, counted from when the data was first sent), so a
  connection stalled for a time stays stalled for up to about as long
  again after the heal, at most 123s. What the sender writes in between
  waits behind it. A dial into a partition retransmits its SYN and
  connects at the first retransmission after the heal, or times out.
- A **powered-off host is silent**: its peers' reads wait until their
  deadline, until it boots and answers their next packet with a reset,
  or until keep-alive gives up.
- **Keep-alive** is the kernel's, with the settings Go puts on every TCP
  connection (15s idle, a probe every 15s, 9 probes). When a
  connection's peer loses power or a link between them is cut, the
  simulation starts that end's probe timer where the kernel's would be:
  the next multiple of the idle time since the end last heard from its
  peer. Each probe asks whether the peer's host has power and the link
  is open both ways. If so, the probe is answered and the timer stops,
  or, when the host has rebooted since, the connection is reset. If
  not, the next probe is one interval later, and after 9 unanswered the
  end fails with `ETIMEDOUT`: 153.6s after it last heard from the peer
  (each 15s timer fires after 15.36s, as the kernel's timer wheel makes
  it). A
  host with a paused process answers, since its kernel runs; a host
  frozen whole (`host.pause`) doesn't, and its freeze starts its peers'
  timers as a power loss does. Probes on a healthy
  connection change nothing, so none is simulated and an idle
  connection holds no timer (a pending timer would hide a deadlock).
  With data unacknowledged the kernel sends no probes and leaves the
  connection to its retransmission timer ([keep-alive]). The
  simulation keeps, for each direction, when the oldest unacknowledged
  segment was first sent: a segment lost to a powered-off host, one
  that arrived but whose ACK a cut stopped, or one held by a partition
  or a freeze. When such a segment may stay unacknowledged (at the send,
  the peer's power loss or freeze, a block, the sender's own resume) a
  timer starts at the next retransmission on Linux's schedule (200ms,
  then 200ms doubling to 120s, each rounded up as the kernel's timer
  wheel at 1000Hz rounds it: a 120s timer fires after 122.88s). At each one, a peer that would answer
  acknowledges (or, rebooted, resets) and the timer stops; else the
  next is armed, and 949.7s after the first send the end fails with
  `ETIMEDOUT`, sending nothing ([retransmission-timeout]). Again a
  healthy connection holds no timer.
  A dial whose SYN nothing answers (a powered-off or frozen host, a
  partition) retransmits it as Linux has since v6.5: after 1s four
  times, then 2s, 4s, up to 32s, each late by the timer wheel. It
  connects or is refused at the first retransmission that gets through,
  or fails with `ETIMEDOUT` after 132.5s.
- A **killed** process's host stays up and its kernel closes the
  process's sockets: peers read what it wrote, then EOF (a reset where
  it left input unread), and their next write is reset; dials to its
  ports are refused.
- A **reset** arrives in order. The end it reaches keeps what it had
  received: its reads return that, then `ECONNRESET`. What is destroyed
  is at the end that sent it (its unread input) and what the receiver
  had written and not yet delivered. Closing with unread input sends
  one, as on Linux. `link.reset` also resets connections at random.
- An **error is reported once**, as the kernel reports it: the first
  read or write after a reset or a timeout gets `ECONNRESET` or
  `ETIMEDOUT`; later reads return EOF and later writes fail with
  `EPIPE`. A reset that arrives after the peer's FIN gives EOF to reads
  and `EPIPE` to writes.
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
- **Keep-alive ends a connection to a peer that vanished**
  ([keep-alive]).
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
