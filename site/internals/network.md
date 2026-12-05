# The simulated network

Hosts get ordinary `net.Conn`, `net.Listener` and `net.PacketConn`
values from `w.Net()`, the World's replacement for the `net` package. A
host's address is its name: a process on `h.Host("db1", ...)` listens at
`db1:port`. [The fault
model](/reference/fault-model#network-device-simnet) has the exact
rules.

## Streams

Connections behave like TCP:

- Bytes arrive **in order and exactly once**, after a latency. The
  latency is a floor plus an exponential tail, drawn per seed. In a
  quarter of the seeds with `link.latency-spike`, it is twenty times the
  mean.
- Each direction holds a **window** of bytes written and not yet read,
  between 64KiB and 4MiB, drawn per run. A `Write` blocks while the
  window is full, until the peer reads, the write deadline passes, or
  the connection is reset.
- A **partition**, symmetric or one-way, stalls traffic without losing
  it. Nothing tells a sender that the partition healed. What was held
  arrives at the sender's next retransmission after the heal (on the
  schedule below, counted from when the data was first sent). A
  connection stalled for some time can therefore stay stalled for up to
  about as long again after the heal, and at most 123s. Whatever the
  sender writes in between waits behind it. A dial into a partition
  retransmits its SYN, and connects at the first retransmission after
  the heal, or times out.
- A **powered-off host is silent**. Its peers' reads wait until their
  deadline, until the host boots and answers their next packet with a
  reset, or until keep-alive gives up.
- A **killed** process's host stays up, and its kernel closes the
  process's sockets. Peers read what the process wrote and then EOF (or
  a reset if it left input unread), and their next write is reset.
  Dials to its ports are refused.
- A **reset** arrives in order. The end it reaches keeps what it had
  already received, so its reads return that data and then
  `ECONNRESET`. What is destroyed is the unread input at the end that
  sent the reset, and whatever the receiver had written and not yet
  delivered. Closing a connection with unread input sends a reset, as on
  Linux. `link.reset` also resets connections at random.
- An **error is reported once**, as the kernel reports it. The first
  read or write after a reset or a timeout gets `ECONNRESET` or
  `ETIMEDOUT`. Later reads return EOF, and later writes fail with
  `EPIPE`. A reset that arrives after the peer's FIN gives EOF to reads
  and `EPIPE` to writes.
- Deadlines follow the virtual clock.

### Keep-alive

Keep-alive is the kernel's, with the settings Go puts on every TCP
connection: 15s idle, then a probe every 15s, and 9 probes.

When a connection's peer loses power, or a link between them is cut,
the simulation starts that end's probe timer where the kernel's would
be: at the next multiple of the idle time since the end last heard from
its peer. Each probe checks whether the peer's host has power and the
link is open in both directions:

- If so, the probe is answered and the timer stops. If the host has
  rebooted since, the connection is reset instead.
- If not, the next probe follows one interval later. After 9 unanswered
  probes, the end fails with `ETIMEDOUT`, 153.6s after it last heard
  from the peer. (Each 15s timer fires after 15.36s, because of how the
  kernel's timer wheel rounds it.)

A host with a paused process still answers, because its kernel runs. A
host frozen whole (`host.pause`) doesn't, and its freeze starts its
peers' timers as a power loss does. Probes on a healthy connection
change nothing, so none are simulated, and an idle connection holds no
timer (a pending timer would hide a deadlock).

### Retransmission timeout

While data is unacknowledged, the kernel sends no keep-alive probes and
leaves the connection to its retransmission timer ([keep-alive]). The
simulation keeps, for each direction, the time the oldest
unacknowledged segment was first sent. Such a segment may have been lost
to a powered-off host, have arrived with its ACK stopped by a cut, or be
held by a partition or a freeze.

Whenever such a segment may stay unacknowledged (at the send, at the
peer's power loss or freeze, at a block, or when the sender resumes), a
timer starts at the next retransmission on Linux's schedule: 200ms, then
doubling up to 120s. Each step is rounded up the way the kernel's timer
wheel rounds it at 1000Hz, so a 120s timer fires after 122.88s. At each
retransmission, a peer that would answer acknowledges the data (or
resets the connection, if it rebooted) and the timer stops. Otherwise
the next timer is armed. 949.7s after the first send, the end fails
with `ETIMEDOUT` and sends nothing ([retransmission-timeout]). Again, a
healthy connection holds no timer.

### Dials

A dial whose SYN nothing answers, because the host is powered off or
frozen or a partition is in the way, retransmits the SYN as Linux has
since v6.5: after 1s four times, then after 2s, 4s and so on up to 32s,
each late by the timer wheel. The dial connects, or is refused, at the
first retransmission that gets through, or fails with `ETIMEDOUT` after
132.5s.

## What it promises

Each of these is a law with a test that fails when it stops holding:

- **Without faults, it behaves like `net`** ([behaves-like-net]). The
  network contract suite passes against both.
- **A stream is exact** ([stream-is-exact]): in order and once, unless
  it is reset. Loss on a lossy link only delays it ([loss-delays]), and
  a partition only stalls it ([partition-stalls]).
- **Concurrent use is one operation at a time** ([net-linearizable]).
  Goroutines that use a connection or a UDP socket at once see the
  results the same operations would give if run one at a time, in an
  order that keeps each operation before those that started after it
  ended.
- **A Write is whole** ([writes-whole]). Writes to one connection from
  several goroutines at once arrive one after another, each whole, as
  Go's write lock on a `net.Conn` makes them.
- **One Dial, at most one connection** ([dial-arrives-once]), and a dial
  whose host lost power before it connected never connects
  ([dial-dies-with-boot]).
- **Keep-alive ends a connection to a peer that vanished**
  ([keep-alive]).
- **Power off is silent, and a kill closes the sockets**
  ([crash-is-silent], [kill-closes-sockets]). What a partition holds of
  a powered-off host's writes dies with it ([power-loss-drops-held]).
- **A window bounds what is in flight** ([write-window]).
- **Link behaviour is fixed per link and run** ([links-per-seed]). A
  slow or lossy link stays that way whatever the traffic.

The network doesn't model bandwidth (links have latency and loss, but no
throughput cap), ICMP errors for UDP, or real TCP's congestion
control. Each fault's exact rules
are in [the fault model](/reference/fault-model#network-device-simnet).

## Datagrams

UDP delivers whole datagrams or nothing. Each datagram has its own
latency, so datagrams can arrive out of order. `link.udp-loss` loses up
to 20% of them, and `link.udp-dup` duplicates up to 5%. Partitions,
powered-off hosts and unbound ports drop datagrams, with no ICMP error.
A socket's receive buffer holds 256 datagrams, so a paused host keeps up
to 256 for when it resumes.

## Gray failure

The hardest failures are slow or flaky components, not outages. With
`faults.Gray()`:

- Some **links are slow** (added latency) or **lossy** (segments are
  lost and retransmitted after a timeout, which stalls the stream).
- A partition's **heal may reset** the connections across it, like a
  middlebox that forgot them.
- In some seeds, links **block UDP** while TCP still flows, like a
  firewall rule.
- Some **hosts are slow** (their goroutines keep stalling), and some
  disks are slow or stall.

About a third of gray seeds are **mild**, with only one or two of these
kinds turned on, for checks that hold only within limits. Slow links
stay slow through the recovery phase, so timeouts must outlast the
slowest path.

## Above the network

`dsthttp` runs `net/http` servers and clients over the World's network,
and `dstgrpc` does the same for gRPC. Handlers and stubs don't change.
