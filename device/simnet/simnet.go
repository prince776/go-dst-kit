// Package simnet is a simulated network between hosts: TCP-like
// connections with seeded latency, partitions and resets, implementing
// net.Listener and net.Conn so code written against the net package runs
// on it.
//
// Its model of TCP:
//
//   - Bytes on a connection arrive in order, exactly once, each write
//     after a seeded latency.
//   - Each direction of a connection holds a window of bytes written and
//     not yet read (Options.Window, drawn per run): a Write blocks while
//     it is full, as a send buffer does against a peer that doesn't
//     read or a partition, until the peer reads, the write deadline, or
//     a reset.
//   - A partition stalls a connection: nothing crosses it. Nothing tells
//     a sender that the partition healed, so what it held arrives at the
//     sender's next retransmission after the Heal, in order (up to 123s
//     later, by how long the data had waited), and what the sender
//     writes meanwhile waits behind it. The same holds for what a frozen
//     host didn't take in.
//   - A crashed host is silent (power loss sends nothing): its peers'
//     reads wait, until their deadlines, until the host restarts and
//     answers their next packet with a reset, or until keep-alive gives
//     up.
//   - Keep-alive is on for every connection, as the net package turns it
//     on (15s idle, a probe every 15s, 9 probes): the kernel of an idle
//     connection probes its peer, and ends the connection with ETIMEDOUT
//     when 9 probes in a row go unanswered. A powered-off host and a cut
//     link (either way) don't answer, nor a host frozen whole (a
//     stopped virtual machine); a host with a paused process does (its
//     kernel runs); a host that rebooted answers with a reset. So a Read from a
//     peer that vanished fails 153.6s after it last answered, without a
//     deadline (the kernel's timers fire late by its timer wheel's
//     granularity: one of 15s after 15.36s). While data is unacknowledged the kernel sends no probes:
//     its retransmission timer runs instead. SetKeepAlive,
//     SetKeepAlivePeriod and SetKeepAliveConfig change it. Probes a peer
//     answers change nothing and aren't simulated.
//   - Data that is never acknowledged (its peer's host lost power or is
//     frozen whole, or a link is cut either way, ACKs included) is
//     retransmitted on Linux's schedule (tcp_retries2 = 15: after 200ms,
//     then 200ms doubling up to 120s, each timer late by the kernel's
//     timer wheel at HZ=1000), and the connection fails with ETIMEDOUT
//     949.7s after the data was first sent (a real kernel: 948.6s),
//     keep-alive on or off. A retransmission that reaches a host that rebooted draws a
//     reset. Retransmissions a peer acknowledges change nothing and
//     aren't simulated. A connection end that is over (reset, or timed
//     out) answers data that still reaches it with a reset.
//   - A killed process's host stays up, and its kernel closes the
//     process's sockets: what was written is still delivered, then a FIN
//     (peers read EOF at once), or a reset where it left input unread;
//     data sent to it afterwards draws a reset;
//     dials to its ports are refused until it listens again.
//   - Data sent to a closed connection is answered with a reset, which
//     arrives after anything sent before it; closing a connection (or a
//     kill closing it) with input still unread sends that reset at once,
//     instead of a FIN, as Linux does. The end a reset reaches keeps
//     what it had received: its Reads return that first, then the reset.
//     What the reset destroys is at the end that sent it (its unread
//     input) and what the receiver had sent and not yet delivered.
//   - A connection that is over (reset, or timed out) reports its error
//     once, to the first Read or Write after it, as the kernel does;
//     later Reads return EOF and later Writes fail with EPIPE. A reset
//     that arrives after the peer's FIN reports nothing to a Read (EOF,
//     as before it) and EPIPE to a Write.
//   - Dialing an address with no listener is refused. A SYN nothing
//     answers (across a partition, to a powered-off or frozen host) is
//     retransmitted on Linux's schedule (after 1s four times, then 2s,
//     4s, ... 32s, each late by the timer wheel), so the dial connects or
//     is refused at the first retransmission after the partition heals
//     or the host is back, or fails with ETIMEDOUT after 132.5s. One
//     Dial makes at most one connection.
//   - link.reset resets connections at random, as middleboxes and kernels do.
//   - Links are each direction between two hosts, with their own
//     behaviour decided once per run (link.slow, link.lossy,
//     link.udp-block): a slow link adds latency to
//     every write; a lossy link loses segments, which TCP retransmits, so a
//     loss delays the stream by a retransmission timeout (200ms, doubling
//     while losses repeat, at most 3.2s) and nothing is lost or reordered.
//   - link.heal-reset: at Heal, a connection that crossed the partition
//     is reset at its rate (a NAT, firewall or load balancer that forgot
//     the connection answers its next packet with a reset), else it
//     carries on with what was held.
//
// Addresses are "host:port"; "localhost" is the dialing host. A
// host named by an IP literal in canonical form ("10.0.0.1") has the
// net package's address types: *net.TCPAddr for listeners and
// connections, *net.UDPAddr for sockets and datagrams' sources, so code
// that type-asserts them works; other names are host:port names.
//
// Verified:
//   - [behaves-like-net] Without faults, connections behave like the net
//     package's (the net contract suite passes against both).
//   - [stream-is-exact] Bytes arrive in order, exactly once, unless the
//     connection is reset.
//   - [links-per-seed] A link's slowness and loss are decided once per
//     link and run, whatever the traffic; a link property that holds for
//     no link changes nothing.
//   - [loss-delays] On a lossy link bytes still arrive in order, exactly
//     once; losses only delay them.
//   - [heal-may-reset] With link.heal-reset, connections that crossed a
//     partition may be reset at Heal (both ends fail); connections that
//     didn't cross never are; with 0, none is.
//   - [partition-stalls] Nothing crosses a partition; after Heal,
//     everything held arrives in order.
//   - [heal-waits-retransmission] What a partition (or a frozen host)
//     held arrives at the sender's next retransmission of it after the
//     Heal (retransmitAt, counted from when it was first sent), not at
//     the Heal, and what the sender writes in between arrives with it,
//     not sooner. Healed after the last retransmission, it never
//     arrives: the timer's next firing ends the connection.
//   - [crash-is-silent] A crashed host's peers see no EOF; after it
//     restarts, their next write leads to a reset.
//   - [power-loss-drops-held] What a partition holds of a host's writes
//     dies with the host's power: after Heal its peer receives none of
//     it; what the host wrote on an uncut link before the loss still
//     arrives.
//   - [kill-closes-sockets] A killed process's peers read what it wrote,
//     then EOF (a reset where it left input unread: [close-unread-resets]),
//     at once; their next write is reset; dials to it are
//     refused. Peers of a powered-off host meanwhile see silence. A
//     dial its process didn't live to see connect never connects.
//   - [dial-arrives-once] One Dial makes at most one connection: a SYN
//     of a dial the listener already answered (its reply was lost) gets
//     the same connection again.
//   - [dial-dies-with-boot] A dial whose host lost power before it
//     connected never connects, after a Heal or the host's reboot.
//   - [write-window] A direction of a connection holds at most
//     Options.Window bytes written and not yet read: a Write to a peer
//     that doesn't read, or across a partition, blocks once the window
//     is full, until the peer reads (then it completes), its write
//     deadline (it returns what it wrote, and a timeout), or a reset (a
//     peer that rebooted answers the window probe); a Write the window
//     holds never blocks.
//   - [net-linearizable] With no fault on, whatever goroutines use a
//     connection or a UDP socket at once, what they see is what the same
//     operations give run one at a time, in some order that keeps each
//     before those that started after it ended: a connection is a byte
//     stream in each direction (every Write's bytes, whole and in order,
//     once; EOF after the last when the writer closed), a socket hands
//     over each datagram sent to it whole, once.
//   - [net-behaves-like-os] On sequences of socket operations whose
//     results don't depend on timing (Write, Read, CloseWrite, CloseRead
//     and Close at a connection's two ends; a datagram sent and received,
//     into a buffer that may be too small), every result is the one the
//     operating system's loopback gives: the bytes, EOF, a timeout,
//     "closed", EPIPE.
//   - [net-surface-accounted] Every method of *net.TCPConn,
//     *net.TCPListener and *net.UDPConn is either on the simulated
//     connection, listener or socket, with what checks it named, or
//     listed as missing with why.
//   - [net-faults-within-bounds] Loss and delay stay loss and delay:
//     with links slow and lossy and datagrams lost, a connection is
//     still a byte stream (nothing lost, repeated, reordered or made
//     up), and a datagram is received at most once, whole; a datagram
//     arrives twice only with link.udp-dup on.
//   - [accept-deadline] A listener's SetDeadline makes an Accept that
//     waits, or is made, past it fail with a timeout; the zero time
//     lifts it, and a connection that arrives in time is accepted.
//   - [socket-options] SetLinger(0) makes Close discard what wasn't sent
//     and reset the connection (the peer's Read fails with ECONNRESET);
//     SetNoDelay, SetReadBuffer and SetWriteBuffer (on a connection and
//     a UDP socket) are accepted and change nothing; each, and the
//     keep-alive setters, fails on a closed socket.
//   - [keep-alive] A connection with nothing unacknowledged whose peer
//     stops answering (its host lost power, or the link is cut either
//     way) fails with ETIMEDOUT, a timeout to net.Error, at the time the
//     kernel's timer gives up: idle + count × interval after it last
//     heard from the peer, each timer late by the kernel's timer wheel
//     (153.6s by Go's defaults), unless a probe is
//     answered first (a heal in time; a paused host always answers). A
//     probe that reaches a host that rebooted ends it with ECONNRESET
//     then. SetKeepAlive(false), or SetKeepAliveConfig without Enable,
//     turns it off; SetKeepAlivePeriod sets the idle time (whole seconds,
//     rounded up), SetKeepAliveConfig all three (zero the default,
//     negative unchanged). A connection with data unacknowledged doesn't
//     time out by keep-alive ([retransmission-timeout] ends it).
//   - [retransmission-timeout] A connection with data its peer never
//     acknowledges (the peer's host lost power or is frozen whole, or
//     the link is cut either way, before or after the data left) fails
//     with ETIMEDOUT, a timeout to net.Error, 949.688s after the data was
//     first sent (retransmitAt), whatever keep-alive is set to, as Linux
//     with its default tcp_retries2 of 15; unless the peer acknowledges first (a
//     heal or a thaw in time; a host with a paused process always
//     does). A retransmission that reaches the peer's host after it
//     rebooted ends it with ECONNRESET then. Data that reaches an end
//     already over (its own keep-alive ended it) draws a reset.
//   - [freeze-answers-nothing] A host frozen whole (host.pause) answers
//     nothing: a dial to it doesn't connect (its SYN is retransmitted,
//     and connects once the host runs again), what is written to it is
//     held unacknowledged and arrives in order once it resumes (at the
//     sender's next retransmission: [heal-waits-retransmission]), nothing
//     is reset, and its peers' keep-alive probes go unanswered, so a
//     freeze longer than idle + count × interval after the peer last
//     heard from it ends their connections with ETIMEDOUT, and a shorter
//     one doesn't. A host with only a process paused answers as ever.
//   - [half-close] CloseWrite ends this end's writing only: the peer
//     reads everything written before it and then EOF (behind a
//     partition, once it heals), and can go on writing, which this end
//     reads; this end's later Writes fail with EPIPE. CloseRead ends its reading only: its Reads return
//     EOF, what it hadn't read and what arrives later is dropped (the
//     peer's Writes succeed and hold no window), and it can still write.
//     Both fail on a closed connection, as (*net.TCPConn)'s do.
//   - [writes-whole] Writes to one connection from goroutines at once
//     arrive one after another, each whole: a Write parked on a full
//     window keeps the connection until it returns, as Go's write lock
//     on a net.Conn does.
//   - [conns-forgotten] A connection that is over (reset, or closed at
//     both ends, with nothing in flight) is forgotten by the next Heal,
//     Unblock, power loss or kill (and as connections double), and a
//     dial when it is done: the network holds what lives, however many
//     came before.
//   - [syn-retransmits] A dial whose SYN nothing answers (a powered-off
//     or frozen host, a partition either way) retransmits it on Linux's
//     schedule (synAt): it connects, or is refused, at the first
//     retransmission that gets through, and fails with ETIMEDOUT
//     132.544s after it began if none does.
//   - [reset-keeps-received] A reset doesn't destroy what its receiver
//     had received: Reads return that, then ECONNRESET.
//   - [error-once] A connection that is over reports its error
//     (ECONNRESET, ETIMEDOUT) to one operation; after it Reads return
//     EOF and Writes fail with EPIPE. A reset that arrives after the
//     peer's FIN is reported to no Read (EOF) and as EPIPE to Writes.
//   - [close-unread-resets] Closing a connection with input unread (by
//     Close, or by the kill of its process) resets it instead of sending
//     a FIN: the peer reads what was written before, then ECONNRESET,
//     never EOF; a close with nothing unread sends a FIN.
//   - [ip-hosts] A host named by an IP literal in canonical form has
//     *net.TCPAddr addresses (listener, both ends of a connection) and
//     *net.UDPAddr ones (a socket's local address, a datagram's source, a
//     connected socket's peer), with that IP and the port; dialing or
//     sending to that IP:port reaches it. Other names keep host:port
//     names.
//
// UDP (udp.go) is datagrams: whole or not at all, each after its own
// latency, lost or duplicated at the rates the link.udp-loss and
// link.udp-dup faults draw; partitions, crashed hosts and unbound ports
// drop them. Unlike a real kernel, a datagram to an unbound port draws no
// ICMP error, and addresses are host:port names, not *net.UDPAddr, unless
// the host is named by an IP. Its laws are verified by running simnet in
// whole simulations (its tests and devicetest's).
//
// Depends on: dst, device
package simnet

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"weak"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/sim"
)

// Options configure the network.
type Options struct {
	// MinLatency plus an exponential tail with mean MeanLatency (capped at
	// 10x) is each write's delay.
	MinLatency, MeanLatency time.Duration
	// Window is how many bytes one direction of a connection holds that
	// were written and not yet read: the sender's buffer, the wire and the
	// receiver's buffer together. A Write blocks while the window is full
	// ([write-window]). 0 draws one per run, log-uniformly from 64KiB to
	// 4MiB, from the configuration stream "window" (Describe names it).
	Window int
}

// link is one direction between two hosts.
type link struct {
	extra      time.Duration // a slow link's added latency (0: not slow)
	loss       float64       // a lossy link's chance of losing a segment or datagram
	udpBlocked bool          // drops every datagram (TCP flows)
	noted      bool          // its markers are counted (its first use)
	epExtra    time.Duration // a Shaper's episode: added latency until HealSlow (0: none)
	epLoss     float64       // a Shaper's episode: loss chance until HealLoss
	slowEp     []sim.Span    // each episode's slow span (HealSlow or StopFaults ends it)
	lossEp     []sim.Span    // each episode's lossy span (HealLoss or StopFaults ends it)
}

// eff is the link's added latency and loss chance as traffic sees them:
// the property's plus an episode's (a Shaper refuses to shape a link a
// property already degrades, so never both at once). With no episode
// this is the link as it was, draw for draw.
func (l *link) eff() (time.Duration, float64) { return l.extra + l.epExtra, l.loss + l.epLoss }

// link returns the link from one host to another, decided on first use by
// the link properties (faults.LinkSlow(), LinkLossy, LinkUDPBlock), each
// from a stream of its own and the link's (so the decision doesn't depend
// on traffic order, and stays put when a run is forked).
func (n *Network) link(from, to string) *link {
	if !n.linky {
		return &plainLink
	}
	l := n.decide(from, to)
	if !l.noted {
		l.noted = true
		if l.extra > 0 {
			n.note("a link is slow")
		}
		if l.udpBlocked {
			n.note("a link blocks UDP")
		}
	}
	return l
}

// decide is the link from one host to another, decided on first use
// (without its markers: link marks them at its first use).
func (n *Network) decide(from, to string) *link {
	k := [2]string{from, to}
	if l, ok := n.links[k]; ok {
		return l
	}
	key := from + ">" + to
	l := &link{}
	if inj, ok := n.env.Has(faults.LinkSlow(), key); ok {
		l.extra = inj.Size()
	}
	if inj, ok := n.env.Has(faults.LinkLossy(), key); ok {
		l.loss = inj.Level()
	}
	if _, ok := n.env.Has(faults.LinkUDPBlock(), key); ok {
		l.udpBlocked = true
	}
	n.links[k] = l
	return l
}

// plainLink is every link, when no link property is on.
var plainLink link

// Link reports the behaviour of the link from one host to another: its
// added latency, its chance of losing a segment, and whether it drops
// datagrams (while the network isn't calm).
func (n *Network) Link(from, to string) device.LinkInfo {
	l := n.link(from, to)
	return device.LinkInfo{Extra: l.extra, Loss: l.loss, UDPBlocked: l.udpBlocked}
}

// note marks an event a test may want to see happen: "a link is slow",
// "link lost a segment", "connection reset at heal".
func (n *Network) note(event string) { n.env.Mark(event) }

// Network connects hosts.
type Network struct {
	env     sim.Env
	w       *dst.World     // the fabric's: true time
	deaths  map[string]int // ProcessGone's, by process
	rng     *rand.Rand
	opts    Options
	hosts   map[string]*host
	blocked map[[2]string]bool
	pipes   []*pipe
	dials   []*dial
	links   map[[2]string]*link
	calm    bool                 // StopFaults: links no longer lose segments or datagrams, nor block UDP
	linky   bool                 // a link property is on: links may differ (else every link is plain)
	udpRng  *rand.Rand           // lossy links' datagram losses (its own stream: other draws stay put)
	calmAt  time.Duration        // when StopFaults made it calm
	spike   bool                 // link.latency-spike: the mean latency x20
	pruneAt int                  // newConn prunes once pipes reach this many
	pruned  []weak.Pointer[pipe] // the pipes prune forgot, for release: a parked goroutine may still hold one
}

// New returns a network with no hosts. Its streams are env's: Rand("")
// for its own draws, "udp-links" for lossy links' datagrams, and
// ConfigRand("link/A>B") for each link's behaviour.
func New(env sim.Env, opts Options) *Network {
	_, spike := env.Has(faults.LinkLatencySpike(), "")
	if spike {
		opts.MeanLatency *= 20
	}
	if opts.Window <= 0 {
		opts.Window = int(64 << 10 * math.Pow(64, env.ConfigRand("window").Float64()))
	}
	n := &Network{env: env, w: env.World(), rng: env.Rand(""), opts: opts,
		hosts: map[string]*host{}, blocked: map[[2]string]bool{}, links: map[[2]string]*link{}, spike: spike}
	n.linky = env.On(faults.LinkSlow()) || env.On(faults.LinkLossy()) || env.On(faults.LinkUDPBlock())
	return n
}

// host is one host's attachment to the network; it implements dst.Net.
type host struct {
	n         *Network
	name      string
	m         sim.Host
	w         *dst.World // the host's: its clock
	listeners map[int]*listener
	packets   map[int]*packetConn // UDP sockets by port
	nextPort  int
}

// passed reports whether the host's clock has reached deadline (a wall
// time of its clock: a step of the wall clock doesn't move it).
func (h *host) passed(deadline time.Time) bool { return h.w.Until(deadline) <= 0 }

// left is how long until the host's clock reaches deadline.
func (h *host) left(deadline time.Time) time.Duration { return h.w.Until(deadline) }

// Attach connects host m to the network under its name; the dst.Net
// it returns is the host's attachment.
func (n *Network) Attach(m sim.Host) device.HostNet {
	h := &host{n: n, name: m.Name(), m: m, w: m.World(), listeners: map[int]*listener{}, packets: map[int]*packetConn{}, nextPort: 40000}
	n.hosts[m.Name()] = h
	return h
}

// Crash and ProcessGone are device.HostNet's: the host's power loss and a
// process's death, as every component of a host hears them.
func (h *host) Crash()               { h.n.hostDown(h.name) }
func (h *host) ProcessGone(p string) { h.n.processGone(p) }

// Pause and Resume are sim.Pauser's: the whole host froze, kernel
// included, and runs again. Frozen, it answers nothing (sim.Host's
// Paused, read wherever something reaches it): what is sent to it waits
// unacknowledged, a SYN is retransmitted, and its peers' keep-alive
// probes go unanswered, so their timers start here as at a power loss.
// At Resume what waited arrives, in order ([freeze-answers-nothing]).
func (h *host) Pause() {
	for _, p := range h.n.pipes {
		if p.to.h == h && p.from.h != h {
			p.from.armKeepAlive()
			p.from.armRetransmit()
		}
	}
}

func (h *host) Resume() {
	for _, p := range h.n.pipes {
		if p.to.h == h {
			p.pump()
		}
		if p.from.h == h {
			p.from.armRetransmit() // its own timers run again
		}
	}
}

// processGone closes the sockets of process p (a kill), as the kernel
// closes them: what it wrote is still sent, then a FIN; data arriving
// later is answered with a reset; its ports are free.
func (n *Network) processGone(p string) {
	if n.deaths == nil {
		n.deaths = map[string]int{}
	}
	n.deaths[p]++
	n.prune()
	for _, d := range slices.Clone(n.dials) {
		if d.owner == p {
			d.drop()
		}
	}
	for _, pp := range n.pipes {
		if e := pp.from; e.owner == p && e.inc == e.h.m.Boots() && !e.closed {
			e.closed = true
			e.shut()
			e.w.Broadcast()
		}
	}
	for _, h := range n.sortedHosts() {
		for _, port := range slices.Sorted(maps.Keys(h.listeners)) {
			if l := h.listeners[port]; l.owner == p {
				l.closeNow()
			}
		}
		for _, port := range slices.Sorted(maps.Keys(h.packets)) {
			if pc := h.packets[port]; pc.owner == p {
				pc.close()
			}
		}
	}
}

// hostDown closes a host's sockets at a power loss, sending nothing: its
// peers hear silence, and nothing of this boot reaches the next. What a
// partition holds of what it sent was never on the far side's wire: it
// sat in the lost kernel's send queue, waiting to be retransmitted, and
// is gone with it ([power-loss-drops-held]); what is on an uncut link is
// on the wire, and still arrives.
func (n *Network) hostDown(host string) {
	n.prune()
	h := n.hosts[host]
	for _, d := range slices.Clone(n.dials) {
		if d.h == h {
			d.drop()
		}
	}
	for _, p := range n.pipes {
		if e := p.from; e.h == h && e.inc == h.m.Boots() && n.cut(host, p.to.h.name) {
			p.segs = nil
		}
	}
	for _, port := range slices.Sorted(maps.Keys(h.listeners)) {
		h.listeners[port].closeNow()
	}
	for _, port := range slices.Sorted(maps.Keys(h.packets)) {
		h.packets[port].close()
	}
	for _, p := range n.pipes {
		if p.to.h == h && p.from.h != h {
			p.from.armKeepAlive() // its peers' probes go unanswered from now
			p.from.armRetransmit()
		}
	}
}

func (n *Network) sortedHosts() []*host {
	var hs []*host
	for _, name := range slices.Sorted(maps.Keys(n.hosts)) {
		hs = append(hs, n.hosts[name])
	}
	return hs
}

// Block stops traffic from one host to another (one way).
func (n *Network) Block(from, to string) {
	n.blocked[[2]string{from, to}] = true
	n.env.Logf("network: block %s -> %s", from, to)
	for _, p := range n.pipes {
		if e := p.from; e.h.name == from && p.to.h.name == to || e.h.name == to && p.to.h.name == from {
			e.armKeepAlive()
			e.armRetransmit()
		}
	}
}

// partition cuts every path between the two groups, both ways (the
// package's tests; a test of a system uses Harness.Partition).
func (n *Network) partition(a, b []string) {
	for _, x := range a {
		for _, y := range b {
			n.Block(x, y)
			n.Block(y, x)
		}
	}
}

// Heal removes every block; held traffic flows again, in order, except on
// connections link.heal-reset resets.
func (n *Network) Heal() {
	n.prune()
	{
		for _, p := range n.pipes {
			a, b := p.from, p.to
			if a.h.name >= b.h.name {
				continue // each connection once, from its lower-named host's pipe (same-host ones never cross)
			}
			if a.err != nil || b.err != nil || (a.closed && b.closed) {
				continue // already broken, or done
			}
			if !n.blocked[[2]string{a.h.name, b.h.name}] && !n.blocked[[2]string{b.h.name, a.h.name}] {
				continue
			}
			if n.env.Happens(faults.LinkHealReset()) {
				a.abort()
				b.abort()
				n.note("connection reset at heal")
			}
		}
	}
	n.blocked = map[[2]string]bool{}
	n.env.Logf("network: heal")
	for _, p := range n.pipes {
		p.pump()
	}
}

// Unblock lets traffic from one host to another flow again (one
// way), held traffic first; a connection between them that is then
// blocked neither way may be reset (faults.LinkHealReset()), as at Heal.
func (n *Network) Unblock(from, to string) {
	k := [2]string{from, to}
	if !n.blocked[k] {
		return
	}
	delete(n.blocked, k)
	n.prune()
	if !n.blocked[[2]string{to, from}] {
		for _, p := range n.pipes {
			a, b := p.from, p.to
			if a.h.name >= b.h.name || !(a.h.name == from && b.h.name == to || a.h.name == to && b.h.name == from) {
				continue
			}
			if a.err != nil || b.err != nil || (a.closed && b.closed) {
				continue
			}
			if n.env.Happens(faults.LinkHealReset()) {
				a.abort()
				b.abort()
				n.note("connection reset at heal")
			}
		}
	}
	n.env.Logf("network: unblock %s -> %s", from, to)
	for _, p := range n.pipes {
		p.pump()
	}
}

// Slow adds extra latency to the link from one host to another (one way)
// until HealSlow (device.Shaper, for the link episodes): every send
// through the link is delayed by it, as a link.slow property's, but the
// episode ends and the link is normal again. It reports false, changing
// nothing, if the link is slow by the property or an episode is still
// slowing it (episodes never compound). The link's behaviour is decided
// now if nothing used it yet (as Link does), and every link may differ
// from here on (the network is no longer plain).
func (n *Network) Slow(from, to string, extra time.Duration) bool {
	l := n.shape(from, to)
	if l.extra > 0 || l.epExtra > 0 || extra <= 0 {
		return false
	}
	l.epExtra = extra
	l.slowEp = append(l.slowEp, sim.Span{From: n.env.Elapsed(), Open: true})
	n.env.Logf("network: link %s -> %s %v slower for a while", from, to, extra)
	return true
}

// HealSlow ends an episode's added latency on the link (device.Shaper),
// if one shapes it; a property's slowness is not the episode's to end.
func (n *Network) HealSlow(from, to string) {
	l, ok := n.links[[2]string{from, to}]
	if !ok || l.epExtra == 0 {
		return
	}
	l.epExtra = 0
	endEpSpan(&l.slowEp, n.env.Elapsed())
	n.env.Logf("network: link %s -> %s no longer slow", from, to)
}

// Lossy makes the link from one host to another (one way) lose a share
// level of its segments and datagrams until HealLoss (device.Shaper, for
// the link episodes): TCP retransmits, a datagram is gone, as a link.lossy
// property's, but the episode ends and the link is normal again. It
// reports false, changing nothing, if the link is lossy by the property
// or an episode is still losing on it (episodes never compound).
func (n *Network) Lossy(from, to string, level float64) bool {
	l := n.shape(from, to)
	if l.loss > 0 || l.epLoss > 0 || level <= 0 {
		return false
	}
	l.epLoss = level
	l.lossEp = append(l.lossEp, sim.Span{From: n.env.Elapsed(), Open: true})
	n.env.Logf("network: link %s -> %s loses %v for a while", from, to, level)
	return true
}

// HealLoss ends an episode's losses on the link (device.Shaper), if one
// shapes it; a property's lossiness is not the episode's to end.
func (n *Network) HealLoss(from, to string) {
	l, ok := n.links[[2]string{from, to}]
	if !ok || l.epLoss == 0 {
		return
	}
	l.epLoss = 0
	endEpSpan(&l.lossEp, n.env.Elapsed())
	n.env.Logf("network: link %s -> %s no longer lossy", from, to)
}

// shape is the link from one host to another as a Shaper shapes it:
// decided (its properties answered now, if any is on) and, the network
// no longer plain, every link free to differ from here on.
func (n *Network) shape(from, to string) *link {
	n.linky = true
	return n.decide(from, to)
}

// endEpSpan ends an episode's open span at now (Heal, StopFaults).
func endEpSpan(spans *[]sim.Span, now time.Duration) {
	if s := len(*spans); s > 0 && (*spans)[s-1].Open {
		(*spans)[s-1].To, (*spans)[s-1].Open = now, false
	}
}

// endEpisodes ends every link's episode shaping at once (StopFaults, a
// backstop to the phase's drain): the links are as the properties left
// them, and the episodes' spans on the timeline end here.
func (n *Network) endEpisodes() {
	for _, k := range slices.SortedFunc(maps.Keys(n.links), func(a, b [2]string) int { return cmp.Compare(a[0]+">"+a[1], b[0]+">"+b[1]) }) {
		l := n.links[k]
		if l.epExtra > 0 || l.epLoss > 0 {
			l.epExtra, l.epLoss = 0, 0
			endEpSpan(&l.slowEp, n.env.Elapsed())
			endEpSpan(&l.lossEp, n.env.Elapsed())
			n.env.Logf("network: link %s -> %s no longer shaped by an episode", k[0], k[1])
		}
	}
}

// Timeline is when links misbehaved, for the runner's timeline: a slow link
// all run ("slow"), a lossy one ("lossy") and one blocking UDP
// ("udp-blocked") until StopFaults, and, with a latency spike, every link
// all run ("slow", Target ""). Every link between attached hosts is
// listed, decided now if nothing used it yet (as Link does; the decision
// is the link's own, whenever it is made). (Blocks are the runner's own:
// it records them.)
func (n *Network) Timeline() []device.Period {
	var out []device.Period
	if n.linky {
		for _, a := range slices.Sorted(maps.Keys(n.hosts)) {
			for _, b := range slices.Sorted(maps.Keys(n.hosts)) {
				if a != b {
					n.decide(a, b)
				}
			}
		}
	}
	if n.spike {
		out = append(out, device.Period{What: "slow", Fault: faults.LinkLatencySpike().Name(), Span: sim.Span{Open: true}})
	}
	calm := sim.Span{Open: true}
	if n.calm {
		calm = sim.Span{To: n.calmAt}
	}
	for _, k := range slices.SortedFunc(maps.Keys(n.links), func(a, b [2]string) int { return cmp.Compare(a[0]+">"+a[1], b[0]+">"+b[1]) }) {
		l, key := n.links[k], k[0]+">"+k[1]
		if l.extra > 0 {
			out = append(out, device.Period{What: "slow", Target: key, Fault: faults.LinkSlow().Name(), Span: sim.Span{Open: true}})
		}
		if l.loss > 0 {
			out = append(out, device.Period{What: "lossy", Target: key, Fault: faults.LinkLossy().Name(), Span: calm})
		}
		if l.udpBlocked {
			out = append(out, device.Period{What: "udp-blocked", Target: key, Fault: faults.LinkUDPBlock().Name(), Span: calm})
		}
		for _, sp := range l.slowEp { // a Shaper's episodes: the runner names the injection
			out = append(out, device.Period{What: "slow", Target: key, Span: sp})
		}
		for _, sp := range l.lossEp {
			out = append(out, device.Period{What: "lossy", Target: key, Span: sp})
		}
	}
	return out
}

// Describe is the run's draws, for the failure report: each
// connection's window.
func (n *Network) Describe() string {
	return fmt.Sprintf("window %dKiB", n.opts.Window>>10)
}

// Latency is the network's latency: the floor and the tail's mean
// (link.latency-spike's included).
func (n *Network) Latency() (min, mean time.Duration) { return n.opts.MinLatency, n.opts.MeanLatency }

// Partitioned reports whether any path is blocked.
func (n *Network) partitioned() bool { return len(n.blocked) > 0 }

func (n *Network) cut(from, to string) bool { return n.blocked[[2]string{from, to}] }

func (n *Network) latency() time.Duration {
	mean := float64(n.opts.MeanLatency)
	tail := time.Duration(min(n.rng.ExpFloat64()*mean, 10*mean))
	return n.opts.MinLatency + tail
}

// ---- addresses ----

type addr struct {
	host string
	port int
}

func (a addr) Network() string { return "tcp" }
func (a addr) String() string  { return net.JoinHostPort(a.host, strconv.Itoa(a.port)) }

// hostIP is the IP a host is named by, if its name is an IP literal in
// canonical form (what net.IP.String prints): then its addresses are the
// net package's own types.
func hostIP(host string) net.IP {
	ip := net.ParseIP(host)
	if ip == nil || ip.String() != host {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

// tcp is a as the net package's code sees it: a *net.TCPAddr for a host
// named by its IP, else a itself.
func (a addr) tcp() net.Addr {
	if ip := hostIP(a.host); ip != nil {
		return &net.TCPAddr{IP: ip, Port: a.port}
	}
	return a
}

func (h *host) resolve(address string) (addr, error) {
	host, ps, err := net.SplitHostPort(address)
	if err != nil {
		return addr{}, err
	}
	port, err := strconv.Atoi(ps)
	if err != nil || port < 0 || port > 65535 {
		return addr{}, fmt.Errorf("invalid port %q", ps)
	}
	switch host {
	case "", "localhost", "127.0.0.1", "::1", "0.0.0.0", "::":
		host = h.name
	}
	return addr{host, port}, nil
}

func checkNetwork(network string) error {
	switch network {
	case "tcp", "tcp4", "tcp6":
		return nil
	}
	return net.UnknownNetworkError(network)
}

// What the runner reads of a simnet.
var (
	_ device.Network          = (*Network)(nil)
	_ device.Shaper           = (*Network)(nil)
	_ device.LinkReporter     = (*Network)(nil)
	_ device.TimelineReporter = (*Network)(nil)
	_ device.LatencyReporter  = (*Network)(nil)
	_ device.Releaser         = (*Network)(nil)
)

// StopFaults turns off random connection resets and ends every episode's
// shaping (the runner's recovery phase; the phase's drain heals each
// episode, this a backstop).
func (n *Network) StopFaults() {
	if !n.calm {
		n.calmAt = n.env.Elapsed()
	}
	n.calm = true // lossy links stop losing, UDP blocks lift; slow links stay slow (a property, not a fault)
	n.endEpisodes()
}

func newCond() *dst.Cond { return dst.NewCond(sim.NoLock{}) }

// owner is the process a socket of h made now belongs to: the caller, if
// it is a process of h; else h's main process (a goroutine of no process
// of h making sockets on it, as a test may).
func (h *host) owner() string {
	if c := h.n.env.Caller(); c == h.name || strings.HasPrefix(c, h.name+"/") {
		return c
	}
	return h.name
}
