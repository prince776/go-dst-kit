# The simulated network

Hosts talk over a simulated network that gives your code ordinary
`net.Conn`, `net.Listener` and `net.PacketConn` values. A host is named
after itself, so a process on `h.Host("db1", ...)` listens at
`db1:port`. The precise rules are in [the fault
model](/reference/fault-model#network-internal-simnet).

## Streams

Connections behave like TCP:

- Bytes arrive **in order, exactly once**, after a latency: a floor plus
  an exponential tail, drawn per seed, occasionally spiking twentyfold.
- A **partition**, symmetric or one way, stalls traffic without losing
  it. Healing delivers what was held. Dials into a partition wait until
  it heals or their context expires.
- A **crashed host is silent**: dials and writes to it hang until their
  deadline, as with a host that lost power. A **killed** process is
  different: its kernel closes the sockets, so peers read what it sent,
  then EOF, and their next write is reset.
- A **reset** arrives in order and discards data the receiver hadn't
  read, like a TCP RST. Closing a connection with unread input sends one,
  as Linux does. With network faults on, a seed also resets connections
  at random.
- Deadlines follow the virtual clock.

## Datagrams

UDP sockets get whole datagrams or nothing, each after its own latency,
so they reorder. With network faults on, a seed loses up to 20% of them
and duplicates up to 5%. A partition, a crashed host or an unbound port
drops datagrams; a paused host's socket keeps up to 256 for when it
resumes.

## Gray failure

The hardest network failures aren't outages; they're components that are
slow or flaky. With `faults.Gray...` enabled:

- some **links are slow** (added latency) or **lossy** (lost segments,
  retransmitted after a timeout, so the stream stalls);
- a partition's **heal may reset** the connections that crossed it, like a
  middlebox that forgot them;
- in some seeds, links **block UDP** while TCP on them still flows, like a
  firewall rule;
- some **hosts are slow** (their goroutines keep stalling), and some
  disks are slow or stall.

About a third of gray seeds are **mild**: only one or two kinds are on.
That keeps survivable gray failure common, for checks that hold only
inside an envelope. Slow links stay slow through recovery, because a
correct system's timeouts must outlast its slowest path.

## Above the network

`dsthttp` runs `net/http` servers and clients over the World's network,
and `dstgrpc` does the same for gRPC. Handlers and generated stubs don't
change.
