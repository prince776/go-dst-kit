# The simulated network

Hosts get ordinary `net.Conn`, `net.Listener` and `net.PacketConn`
values. A host's address is its name: a process on `h.Host("db1", ...)`
listens at `db1:port`. [The fault
model](/reference/fault-model#network-device-simnet) has the exact
rules.

## Streams

Connections behave like TCP:

- Bytes arrive **in order, exactly once**, after a latency: a floor plus
  an exponential tail, drawn per seed, occasionally spiking twentyfold.
- A **partition**, symmetric or one-way, stalls traffic without losing
  it; the heal delivers what was held. Dials into it wait for the heal
  or their context.
- A **crashed host is silent**: dials and writes hang until their
  deadline. A **killed** process's kernel closes its sockets, so peers
  read what it sent, then EOF, and their next write is reset.
- A **reset** arrives in order and discards unread data, like a TCP RST.
  Closing with unread input sends one, as on Linux. Network faults also
  reset connections at random.
- Deadlines follow the virtual clock.

## Datagrams

UDP delivers whole datagrams or nothing, each with its own latency, so
they reorder. Network faults lose up to 20% and duplicate up to 5%.
Partitions, crashed hosts and unbound ports drop them; a paused host's
socket keeps up to 256 for when it resumes.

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
