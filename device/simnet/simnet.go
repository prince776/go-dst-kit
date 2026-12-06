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
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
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
}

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

// ---- listening ----

type listener struct {
	h      *host
	w      *dst.Cond // Accept's
	owner  string    // the process listening
	inc    int       // the host's boot that owns it
	born   int       // its owner's deaths when it was made
	a      addr
	queue  []*endpoint
	closed bool
	// deadline is SetDeadline's: Accept gives up once it has passed.
	deadline time.Time
}

// Listen is net.Listen on this host.
func (h *host) Listen(network, address string) (net.Listener, error) {
	h.n.w.Gosched()
	opErr := func(err error) error { return &net.OpError{Op: "listen", Net: network, Err: err} }
	if err := checkNetwork(network); err != nil {
		return nil, opErr(err)
	}
	a, err := h.resolve(address)
	if err != nil {
		return nil, opErr(err)
	}
	if a.host != h.name {
		return nil, opErr(fmt.Errorf("can't listen on %s from host %s", a.host, h.name))
	}
	if a.port == 0 {
		for h.listeners[h.nextPort] != nil {
			h.nextPort++
		}
		a.port = h.nextPort
		h.nextPort++
	}
	if h.listeners[a.port] != nil {
		return nil, opErr(syscall.EADDRINUSE)
	}
	l := &listener{h: h, a: a, w: newCond(), owner: h.owner(), inc: h.m.Boots()}
	l.born = h.n.deaths[l.owner]
	h.listeners[a.port] = l
	return l, nil
}

func (l *listener) Addr() net.Addr { return l.a.tcp() }

func (l *listener) live(op string) {
	l.h.n.misused(op+" on "+l.a.String(), l.h, l.owner, l.inc, l.born)
}

func (l *listener) Accept() (net.Conn, error) {
	l.live("accept")
	l.h.n.w.Gosched()
	for {
		if l.closed {
			return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: l.a, Err: net.ErrClosed}
		}
		if len(l.queue) > 0 {
			e := l.queue[0]
			l.queue = l.queue[1:]
			return e, nil
		}
		if l.deadline.IsZero() {
			l.w.WaitAs("accept on " + l.a.String())
			continue
		}
		if l.h.passed(l.deadline) {
			return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: l.a, Err: os.ErrDeadlineExceeded}
		}
		l.w.WaitAsFor("accept on "+l.a.String(), l.h.left(l.deadline))
	}
}

// SetDeadline is (*net.TCPListener).SetDeadline: an Accept waiting, or
// made, once t has passed fails with a timeout ([accept-deadline]).
func (l *listener) SetDeadline(t time.Time) error {
	l.live("set deadline")
	if l.closed {
		return &net.OpError{Op: "set", Net: "tcp", Addr: l.a, Err: net.ErrClosed}
	}
	l.deadline = t
	l.w.Broadcast() // a waiting Accept rechecks against it
	return nil
}

func (l *listener) Close() error {
	l.live("close")
	l.h.n.w.Gosched()
	if l.closed {
		return &net.OpError{Op: "close", Net: "tcp", Addr: l.a, Err: net.ErrClosed}
	}
	l.closeNow()
	return nil
}

func (l *listener) closeNow() {
	l.closed = true
	if l.h.listeners[l.a.port] == l {
		delete(l.h.listeners, l.a.port)
	}
	for _, e := range l.queue {
		e.reset() // never accepted
	}
	l.queue = nil
	l.w.Broadcast()
}

// ---- dialing ----

type dial struct {
	h     *host
	w     *dst.Cond // DialContext's
	owner string    // the process dialing
	to    addr
	done  bool
	conn  *endpoint
	err   error
	// The SYN is retransmitted on the kernel's schedule, counted from the
	// dial's start, while nothing answers it (synAt): tries is how many
	// times the timer fired, waiting whether one is pending.
	start   time.Duration
	tries   int
	waiting bool
	// a and b are the connection's ends, once a SYN reached the listener:
	// a later SYN of the same dial is answered with it again.
	a, b *endpoint
}

// synAt is when a SYN nothing answers is retransmitted, after the dial
// began, and synGiveUp when the dial fails with ETIMEDOUT: Linux's
// schedule since v6.5 with its defaults (tcp_syn_retries 6,
// tcp_syn_linear_timeouts 4, an initial timeout of 1s): the timer fires
// after 1s four times, then after 2s, 4s, 8s, 16s, 32s and 64s, each late
// by the timer wheel (wheel); the first nine firings retransmit, the
// tenth gives up, 132.544s after the dial began (a real kernel:
// tools/oracle/net).
var synAt, synGiveUp = func() ([]time.Duration, time.Duration) {
	var at []time.Duration
	t := time.Duration(0)
	for _, s := range []int{1, 1, 1, 1, 2, 4, 8, 16, 32, 64} {
		t += wheel(time.Duration(s) * time.Second)
		at = append(at, t)
	}
	return at[:len(at)-1], at[len(at)-1]
}()

// Dial is net.Dial.
func (h *host) Dial(network, address string) (net.Conn, error) {
	return h.DialContext(dst.WithWorld(context.Background(), h.w), network, address)
}

// DialContext is net.Dialer.DialContext; the context's deadline and
// cancellation follow the World.
func (h *host) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if isUDP(network) {
		return h.dialUDP(network, address) // connectionless: nothing to wait for
	}
	n := h.n
	n.w.Gosched()
	opErr := func(err error) error { return &net.OpError{Op: "dial", Net: network, Err: err} }
	if err := checkNetwork(network); err != nil {
		return nil, opErr(err)
	}
	to, err := h.resolve(address)
	if err != nil {
		return nil, opErr(err)
	}
	if n.hosts[to.host] == nil {
		return nil, opErr(&net.DNSError{Err: "no such host", Name: to.host, IsNotFound: true})
	}
	if err := ctx.Err(); err != nil {
		return nil, opErr(err)
	}
	d := &dial{h: h, to: to, w: newCond(), owner: h.owner(), start: n.env.Elapsed()}
	n.dials = append(n.dials, d)
	defer func() { n.dials = slices.DeleteFunc(n.dials, func(x *dial) bool { return x == d }) }()
	d.send()
	stopCtx := dst.AfterDone(ctx, func() { d.finish(nil, ctx.Err()) })
	deadline, hasDeadline := ctx.Deadline()
	for !d.done {
		if !hasDeadline {
			d.w.WaitAs("dial " + to.String())
			continue
		}
		if h.passed(deadline) {
			d.finish(nil, os.ErrDeadlineExceeded)
			break
		}
		d.w.WaitAsFor("dial "+to.String(), h.left(deadline))
	}
	stopCtx()
	if d.err != nil {
		return nil, opErr(d.err)
	}
	return d.conn, nil
}

// send delivers the connection request (a SYN) after a latency. A
// partition drops it, or the reply to it; a powered-off or frozen host
// doesn't answer it. Then it is retransmitted on the kernel's timer
// (lost), until something answers or the timer gives up
// ([syn-retransmits]); nothing else sends it again, a Heal included. A
// dial whose process dies, or whose host loses power, is dropped then
// (ProcessGone, Crash: [dial-dies-with-boot]).
func (d *dial) send() {
	n := d.h.n
	n.at(n.env.Elapsed()+n.latency(), func() {
		if d.done {
			return
		}
		if n.cut(d.h.name, d.to.host) {
			d.lost() // in the partition
			return
		}
		dst := n.hosts[d.to.host]
		reply := func(fn func()) {
			n.at(n.env.Elapsed()+n.latency(), func() {
				if d.done {
					return
				}
				if n.cut(d.to.host, d.h.name) {
					d.lost()
					return
				}
				fn()
			})
		}
		if !dst.m.Up() || dst.m.Paused() {
			d.lost() // power loss, or a frozen host, is silence
			return
		}
		if d.b != nil && d.b.inc == dst.m.Boots() && d.b.err == nil {
			// A SYN of a connection the listener already has (its reply
			// was lost): answered again, never a second connection.
			reply(func() { d.finish(d.a, nil) })
			return
		}
		l := dst.listeners[d.to.port]
		if l == nil {
			reply(func() { d.finish(nil, syscall.ECONNREFUSED) })
			return
		}
		local := addr{d.h.name, d.h.nextPort}
		d.h.nextPort++
		d.a, d.b = newConn(n, d.h, local, d.owner, dst, d.to, l.owner)
		l.queue = append(l.queue, d.b)
		l.w.Signal()
		reply(func() { d.finish(d.a, nil) })
	})
}

// lost arms the dial's retransmission timer, if none is pending: nothing
// answered its SYN. The timer sends the SYN again at the kernel's next
// time for it, or fails the dial with ETIMEDOUT at the last.
func (d *dial) lost() {
	if d.waiting || d.done {
		return
	}
	n := d.h.n
	next := synGiveUp
	if d.tries < len(synAt) {
		next = synAt[d.tries]
	}
	d.waiting = true
	n.at(max(d.start+next, n.env.Elapsed()), d.fire)
}

func (d *dial) fire() {
	d.waiting = false
	if d.done {
		return
	}
	n := d.h.n
	if d.h.m.Paused() {
		// The dialer's own host is frozen: its timer fires when it runs
		// again (looked at once a second).
		d.waiting = true
		n.at(n.env.Elapsed()+time.Second, d.fire)
		return
	}
	if d.tries >= len(synAt) {
		d.finish(nil, syscall.ETIMEDOUT)
		return
	}
	d.tries++
	d.send()
}

// finish ends the dial. One that fails after its SYN reached the listener
// (a deadline, the context) resets the connection the listener has.
func (d *dial) finish(c *endpoint, err error) {
	if d.done {
		return
	}
	d.done, d.conn, d.err = true, c, err
	if c == nil && d.a != nil {
		d.a.reset()
	}
	d.w.Broadcast()
}

// drop ends a dial whose process or boot died: nobody waits for it.
func (d *dial) drop() {
	d.done = true
	n := d.h.n
	n.dials = slices.DeleteFunc(n.dials, func(x *dial) bool { return x == d })
}

// ---- connections ----

type segment struct {
	data []byte
	fin  bool
	rst  bool
	due  time.Duration
	sent time.Duration // when it was first transmitted (the retransmission timeout counts from it)
}

// pipe is one direction of a connection.
type pipe struct {
	n        *Network
	from, to *endpoint
	segs     []segment
	lastDue  time.Duration
	armed    bool
	rto      time.Duration // the retransmission timeout while losses repeat (lossy links)
	unread   int           // bytes written and not yet read (Options.Window bounds it)
	void     bool          // a segment went to a powered-off host: sent, never to be acknowledged
	unacked  bool          // a segment arrived whose ACK couldn't come back (the way back is cut): retransmitted until one does
	lost     time.Duration // when the oldest segment of void or unacked was first transmitted
	stalled  bool          // the head segment reached a cut or a frozen host: only a retransmission delivers it now
	waiting  int           // Writes blocked on a full window
}

type endpoint struct {
	n           *Network
	h           *host
	w           *dst.Cond // Read's and Write's
	writing     bool      // a Write holds the connection ([writes-whole])
	writers     *dst.Cond // Writes waiting for it
	inc         int       // the host's boot that owns this end
	owner       string    // the process that owns it
	born        int       // its owner's deaths when it was made
	local, rem  addr
	peer        *endpoint
	out         *pipe
	buf         []byte
	eof         bool
	err         error // the connection is over: reset, or timed out
	told        bool  // err was reported: later Reads say EOF, later Writes EPIPE ([error-once])
	closed      bool
	linger0     bool // SetLinger(0): Close resets ([socket-options])
	ka          keepAlive
	heard       time.Duration // when this end last received anything: data, a FIN, the ACK of what it sent
	kaArmed     bool          // a probe is due (a timer is pending)
	kaSent      int           // probes sent and unanswered
	rtArmed     bool          // a retransmission is due (a timer is pending)
	wshut       bool          // CloseWrite: the FIN is sent, Writes fail ([half-close])
	rshut       bool          // CloseRead: Reads say EOF, what arrives is dropped
	rdl, wdl    time.Time
	deadlineGen int
}

func newConn(n *Network, ha *host, aa addr, oa string, hb *host, ab addr, ob string) (*endpoint, *endpoint) {
	a := &endpoint{n: n, h: ha, w: newCond(), inc: ha.m.Boots(), owner: oa, local: aa, rem: ab}
	b := &endpoint{n: n, h: hb, w: newCond(), inc: hb.m.Boots(), owner: ob, local: ab, rem: aa}
	a.born, b.born = n.deaths[oa], n.deaths[ob]
	a.ka, b.ka = defaultKeepAlive, defaultKeepAlive
	a.heard, b.heard = n.env.Elapsed(), n.env.Elapsed()
	a.peer, b.peer = b, a
	a.out = &pipe{n: n, from: a, to: b}
	b.out = &pipe{n: n, from: b, to: a}
	if len(n.pipes) >= n.pruneAt {
		n.prune()
		n.pruneAt = max(64, 2*len(n.pipes))
	}
	n.pipes = append(n.pipes, a.out, b.out)
	return a, b
}

// prune forgets the connections that are over: reset at an end, or
// closed at both, with nothing in flight either way. Heal and Unblock
// skip exactly those before drawing, so forgetting them changes no draw;
// nothing else of them is reachable ([conns-forgotten]).
func (n *Network) prune() {
	n.pruned = slices.DeleteFunc(n.pruned, func(w weak.Pointer[pipe]) bool { return w.Value() == nil })
	n.pipes = slices.DeleteFunc(n.pipes, func(p *pipe) bool {
		a, b := p.from, p.to
		over := (a.err != nil || b.err != nil || a.closed && b.closed) && len(a.out.segs) == 0 && len(b.out.segs) == 0
		if over {
			n.pruned = append(n.pruned, weak.Make(p))
		}
		return over
	})
}

// Release empties the network once the run's Result is complete
// (device.Releaser): every
// connection it can reach (live, pruned but still held, queued at a
// listener, being dialed) loses its unread and in-flight data, every UDP
// socket its datagrams, and the network its tables. A goroutine the run
// left parked may hold a connection in its frame; it keeps a shell.
// Nothing uses the network again ([released-runs-hollow]).
func (n *Network) Release() {
	hollow := func(e *endpoint) {
		if e == nil || e.peer == nil {
			return // nil, or hollowed already
		}
		for _, x := range []*endpoint{e, e.peer} {
			x.out.segs, x.out.n, x.out.from, x.out.to = nil, nil, nil, nil
			x.buf, x.err, x.n, x.h, x.out = nil, nil, nil, nil, nil
		}
		e.peer.peer, e.peer = nil, nil
	}
	for _, p := range n.pipes {
		hollow(p.from)
	}
	for _, w := range n.pruned {
		if p := w.Value(); p != nil {
			hollow(p.from)
		}
	}
	for _, d := range n.dials {
		hollow(d.conn)
		hollow(d.a)
	}
	for _, h := range n.hosts {
		for _, l := range h.listeners {
			for _, e := range l.queue {
				hollow(e)
			}
			l.queue = nil
		}
		for _, pc := range h.packets {
			pc.buf = nil
		}
		h.listeners, h.packets = nil, nil
	}
	n.hosts, n.pipes, n.pruned, n.dials, n.links, n.deaths, n.blocked = nil, nil, nil, nil, nil, nil, nil
}

func (p *pipe) push(seg segment) {
	n := p.n
	d := n.latency()
	{
		l := n.link(p.from.h.name, p.to.h.name)
		if l.extra > 0 {
			d += l.extra
		}
		if l.loss > 0 && !n.calm && n.rng.Float64() < l.loss {
			// Lost, and retransmitted after a timeout that doubles while
			// losses repeat: the stream waits, in order.
			p.rto = min(max(200*time.Millisecond, 2*p.rto), 3200*time.Millisecond)
			d += p.rto
			n.note("link lost a segment")
		} else {
			p.rto = 0
		}
	}
	seg.sent = n.env.Elapsed()
	seg.due = max(seg.sent+d, p.lastDue)
	p.lastDue = seg.due
	p.segs = append(p.segs, seg)
	p.pump()
	p.from.armRetransmit()
}

func (p *pipe) pump() {
	if p.armed || len(p.segs) == 0 {
		return
	}
	at := p.segs[0].due
	if p.stalled {
		// Nothing tells the sender the path is open again: what a cut or
		// a freeze stopped arrives at its next retransmission. What it
		// writes meanwhile waits behind that (after a timeout the kernel
		// sends one segment at a time).
		next, any := p.nextRetransmission()
		if !any {
			return // none is left: the sender's timer ends the connection
		}
		at = max(at, next)
	}
	p.armed = true
	p.n.at(at, func() {
		p.armed = false
		p.deliver()
	})
}

// nextRetransmission is when the sender next retransmits its oldest
// undelivered segment (retransmitAt, counted from its first
// transmission), if it retransmits again before giving up.
func (p *pipe) nextRetransmission() (time.Duration, bool) {
	since := p.segs[0].sent
	waited := p.n.env.Elapsed() - since
	for _, at := range retransmitAt {
		if at >= waited {
			return since + at, true
		}
	}
	return 0, false
}

func (p *pipe) deliver() {
	n := p.n
	for len(p.segs) > 0 && p.segs[0].due <= n.env.Elapsed() {
		if n.cut(p.from.h.name, p.to.h.name) {
			p.stalled = true
			return // stalled; Heal pumps again
		}
		to := p.to
		if !to.h.m.Up() {
			p.owe(p.segs[0].sent)
			p.segs = nil // power loss is silence
			p.void = true
			return
		}
		if to.h.m.Paused() {
			p.stalled = true
			return // a frozen host takes nothing in and answers nothing; its Resume pumps again
		}
		p.stalled = false
		seg := p.segs[0]
		p.segs = p.segs[1:]
		// Both ends hear the other: the segment, and its ACK (if the way
		// back is open). Keep-alive counts idleness from here.
		to.heard = n.env.Elapsed()
		if !n.cut(to.h.name, p.from.h.name) {
			p.from.heard = to.heard
			p.unacked = false
		} else if !seg.rst {
			// It arrived, and the sender can't know: it goes on
			// retransmitting until an ACK comes back or it gives up.
			p.owe(seg.sent)
			p.unacked = true
		}
		if seg.rst {
			to.abort()
			continue
		}
		if to.err != nil {
			// This end is over (reset, or timed out): its kernel has no
			// socket for the segment and answers with a reset.
			p.segs = nil
			to.out.push(segment{rst: true})
			continue
		}
		if to.h.m.Boots() != to.inc || (to.closed && !seg.fin) {
			// The host restarted, or this end was closed: it answers
			// with a reset, behind whatever it already sent.
			p.segs = nil
			to.out.push(segment{rst: true})
			to.err = syscall.ECONNRESET
			continue
		}
		switch {
		case seg.fin:
			to.eof = true
		case to.rshut:
			// Read's side is shut: the bytes are taken and dropped, so
			// they hold no window ([half-close]).
			if p.unread = max(p.unread-len(seg.data), 0); p.waiting > 0 {
				p.from.w.Broadcast()
			}
		default:
			to.buf = append(to.buf, seg.data...)
		}
		to.w.Broadcast()
	}
	p.pump()
}

// owe records that a segment first transmitted at sent stays
// unacknowledged with nothing left to deliver (it went to a powered-off
// host, or its ACK was cut off): lost keeps the oldest such.
func (p *pipe) owe(sent time.Duration) {
	if !p.void && !p.unacked {
		p.lost = sent
	}
}

// abort breaks the connection at this end, as a reset arriving does:
// what it hasn't sent is discarded; what it received stays readable,
// and then the next operation fails with ECONNRESET ([reset-keeps-received]).
func (e *endpoint) abort() {
	if e.err == nil {
		e.err = syscall.ECONNRESET
		// A reset that arrives after the peer's FIN (the kernel's
		// CLOSE_WAIT) reports nothing to a Read, which is at EOF
		// already, and EPIPE to a Write ([error-once]).
		e.told = e.eof
	}
	e.out.segs = nil
	e.w.Broadcast()
}

// reset aborts this end and tells the peer.
func (e *endpoint) reset() {
	if e.err == nil {
		e.abort()
		e.out.push(segment{rst: true})
	}
}

// report is the error an operation on a connection that is over gets,
// as the kernel reports it: the error itself once (sk_err is cleared by
// the call that returns it), and EPIPE to every Write after ([error-once];
// Read says EOF then).
func (e *endpoint) report() error {
	if e.told {
		return syscall.EPIPE
	}
	e.told = true
	return e.err
}

func (e *endpoint) opErr(op string, err error) error {
	return &net.OpError{Op: op, Net: "tcp", Source: e.local, Addr: e.rem, Err: err}
}

// wait parks until woken or the deadline passes; it reports a timeout.
func (e *endpoint) wait(deadline time.Time, why string) bool {
	if !deadline.IsZero() {
		if e.h.passed(deadline) {
			return true
		}
		e.w.WaitAsFor(why, e.h.left(deadline))
		return e.h.passed(deadline)
	}
	e.w.WaitAs(why)
	return false
}

// misused fails the run if the socket's process is dead
// ([after-kill-fails]): only a goroutine outliving it, through Go memory
// the real process couldn't share (a package variable kept across a
// restart, a socket passed to another process), could use it.
func (n *Network) misused(what string, h *host, owner string, inc, born int) {
	if h.m.Boots() != inc || n.deaths[owner] != born {
		n.env.Misuse(fmt.Sprintf("%s, a socket of %s, used after that process died (kept in memory across it?)", what, owner))
	}
}

func (e *endpoint) live(op string) {
	e.n.misused(op+" on "+e.local.String()+"->"+e.rem.String(), e.h, e.owner, e.inc, e.born)
}

func (e *endpoint) Read(p []byte) (int, error) {
	e.live("read")
	e.n.w.Gosched()
	for {
		switch {
		case e.closed:
			return 0, e.opErr("read", net.ErrClosed)
		case e.rshut:
			return 0, io.EOF
		case len(e.buf) > 0:
			k := copy(p, e.buf)
			e.buf = e.buf[k:]
			if o := e.peer.out; o.unread > 0 {
				o.unread = max(o.unread-k, 0)
				if o.waiting > 0 {
					e.peer.w.Broadcast() // room in the window
				}
			}
			return k, nil
		case e.err != nil:
			if e.told {
				return 0, io.EOF
			}
			return 0, e.opErr("read", e.report())
		case e.eof:
			return 0, io.EOF
		case len(p) == 0:
			return 0, nil
		}
		if e.wait(e.rdl, "read from "+e.rem.String()) {
			return 0, e.opErr("read", os.ErrDeadlineExceeded)
		}
	}
}

func (e *endpoint) Write(p []byte) (int, error) {
	e.live("write")
	n := e.n
	n.w.Gosched()
	// One Write at a time, whole: a Write parked on a full window keeps
	// the connection, so another goroutine's bytes never land inside its
	// own, as Go's write lock on a net.Conn ([writes-whole]).
	for e.writing {
		if e.writers == nil {
			e.writers = newCond()
		}
		e.writers.WaitAs("write to " + e.rem.String() + " (another Write)")
	}
	e.writing = true
	defer func() {
		e.writing = false
		if e.writers != nil {
			e.writers.Signal()
		}
	}()
	written := 0
	var rto, probe time.Duration // a full window's probe timer
	for {
		switch {
		case e.closed:
			return written, e.opErr("write", net.ErrClosed)
		case e.err != nil:
			return written, e.opErr("write", e.report())
		case e.wshut:
			return written, e.opErr("write", syscall.EPIPE)
		case !e.wdl.IsZero() && e.h.passed(e.wdl):
			return written, e.opErr("write", os.ErrDeadlineExceeded)
		}
		if len(p) == 0 {
			return written, nil
		}
		o := e.out
		if room := n.opts.Window - o.unread; room <= 0 {
			if !e.windowWait(&rto, &probe) {
				return written, e.opErr("write", e.report())
			}
			continue
		}
		if n.env.Happens(faults.LinkReset()) {
			n.env.Logf("network: reset %s -> %s", e.local, e.rem)
			e.reset()
			return written, e.opErr("write", e.report())
		}
		k := min(n.opts.Window-o.unread, len(p))
		o.push(segment{data: slices.Clone(p[:k])})
		o.unread += k
		p, written = p[k:], written+k
		if len(p) == 0 {
			return written, nil
		}
	}
}

// windowWait parks a Write on a full window until the peer reads, the
// write deadline, or the next probe: a window probe, as TCP's persist
// timer sends (after 200ms, doubling up to 3.2s), which a peer that has
// rebooted since answers with a reset. It reports false if the
// connection was reset.
func (e *endpoint) windowWait(rto, probe *time.Duration) bool {
	n := e.n
	now := n.env.Elapsed()
	switch {
	case *probe == 0:
		*rto = 200 * time.Millisecond
		*probe = now + *rto
	case now >= *probe:
		if pe := e.peer; pe.h.m.Up() && !pe.h.m.Paused() && pe.h.m.Boots() != pe.inc {
			e.abort() // the probe draws the rebooted peer's reset
			return false
		}
		*rto = min(2**rto, 3200*time.Millisecond)
		*probe = now + *rto
	}
	d := *probe - now
	if !e.wdl.IsZero() {
		d = min(d, e.h.left(e.wdl))
	}
	e.out.waiting++
	e.w.WaitAsFor("write to "+e.rem.String()+" (window full)", d)
	e.out.waiting--
	return true
}

func (e *endpoint) Close() error {
	e.live("close")
	e.n.w.Gosched()
	if e.closed {
		return e.opErr("close", net.ErrClosed)
	}
	e.closed = true
	if e.linger0 && e.err == nil {
		// SO_LINGER 0: what wasn't sent is discarded and the peer gets a
		// reset, not a FIN ([socket-options]).
		e.out.segs = nil
		e.buf = nil
		e.err = syscall.ECONNRESET
		e.out.push(segment{rst: true})
	} else {
		e.shut()
	}
	e.w.Broadcast()
	return nil
}

// The socket options of *net.TCPConn. SetLinger(0) changes what Close
// does; the others change nothing a program can see here (no Nagle
// delay, no socket buffer other than Options.Window, is modelled) and
// are accepted. All fail on a closed connection, as the net package's
// do ([socket-options]).

func (e *endpoint) option() error {
	e.live("set")
	if e.closed {
		return e.opErr("set", net.ErrClosed)
	}
	return nil
}

func (e *endpoint) SetLinger(sec int) error {
	if err := e.option(); err != nil {
		return err
	}
	e.linger0 = sec == 0
	return nil
}

// keepAlive is a connection's keep-alive settings, as the kernel holds
// them (SO_KEEPALIVE, TCP_KEEPIDLE, TCP_KEEPINTVL, TCP_KEEPCNT).
type keepAlive struct {
	on             bool
	idle, interval time.Duration
	count          int
}

// defaultKeepAlive is what the net package sets on every TCP connection
// it dials or accepts (net.Dialer.KeepAlive and net.ListenConfig.KeepAlive
// left zero): on, 15s idle, 15s between probes, 9 probes (Go 1.25's
// defaultTCPKeepAliveIdle, defaultTCPKeepAliveInterval and
// defaultTCPKeepAliveCount).
var defaultKeepAlive = keepAlive{on: true, idle: 15 * time.Second, interval: 15 * time.Second, count: 9}

// SetKeepAlive turns the connection's keep-alive probes on or off
// ([keep-alive]).
func (e *endpoint) SetKeepAlive(on bool) error {
	if err := e.option(); err != nil {
		return err
	}
	e.ka.on = on
	e.armKeepAlive()
	return nil
}

// SetKeepAlivePeriod sets the idle time before the first probe, as
// (*net.TCPConn).SetKeepAlivePeriod does: zero is the default 15s, a
// negative one changes nothing, and the kernel counts in whole seconds
// (rounded up).
func (e *endpoint) SetKeepAlivePeriod(d time.Duration) error {
	if err := e.option(); err != nil {
		return err
	}
	e.ka.idle = keepAliveTime(d, e.ka.idle, defaultKeepAlive.idle)
	return nil
}

// SetKeepAliveConfig is (*net.TCPConn).SetKeepAliveConfig: Enable turns
// the probes on or off; of Idle, Interval and Count, zero is the default
// and a negative one changes nothing.
func (e *endpoint) SetKeepAliveConfig(c net.KeepAliveConfig) error {
	if err := e.option(); err != nil {
		return err
	}
	e.ka.on = c.Enable
	e.ka.idle = keepAliveTime(c.Idle, e.ka.idle, defaultKeepAlive.idle)
	e.ka.interval = keepAliveTime(c.Interval, e.ka.interval, defaultKeepAlive.interval)
	switch {
	case c.Count == 0:
		e.ka.count = defaultKeepAlive.count
	case c.Count > 0:
		e.ka.count = c.Count
	}
	e.armKeepAlive()
	return nil
}

func keepAliveTime(d, now, def time.Duration) time.Duration {
	switch {
	case d == 0:
		return def
	case d < 0:
		return now
	}
	return (d + time.Second - 1) / time.Second * time.Second
}

// gone reports whether this end is no longer a socket of a running
// kernel: closed, broken, or of a boot or a process that is over.
func (e *endpoint) gone() bool {
	return e.n == nil || e.closed || e.err != nil || !e.h.m.Up() || e.h.m.Boots() != e.inc || e.n.deaths[e.owner] != e.born
}

// answered reports whether the peer's host would get a packet of this
// end's now and its answer come back: it has power, and the link is cut
// neither way, and it isn't frozen whole. (A host with a paused process
// answers: its kernel runs.)
func (e *endpoint) answered() bool {
	pe := e.peer
	return pe.h.m.Up() && !pe.h.m.Paused() && !e.n.cut(e.h.name, pe.h.name) && !e.n.cut(pe.h.name, e.h.name)
}

// armKeepAlive starts this end's keep-alive probes if they may go
// unanswered: called when its peer's host loses power or a link between
// them is cut (and when keep-alive is set). While the peer answers,
// probes change nothing, so none is simulated: the first one that
// matters is the next on the kernel's schedule, an idle time after this
// end last heard from the peer, and every idle time since (each
// answered).
func (e *endpoint) armKeepAlive() {
	if e.kaArmed || !e.ka.on || e.gone() {
		return
	}
	now := e.n.env.Elapsed()
	idle := wheel(e.ka.idle) // the kernel's timers fire late (wheel)
	next := e.heard + idle
	if next < now {
		next = e.heard + (now-e.heard+idle-1)/idle*idle
	}
	e.kaArmed, e.kaSent = true, 0
	e.n.env.After(next-now, e.keepAliveProbe)
}

// keepAliveProbe is the kernel's keep-alive timer firing
// (tcp_keepalive_timer): a probe is sent, unless the last count of them
// went unanswered, which ends the connection with ETIMEDOUT; or unless
// data is unacknowledged, when the kernel leaves the connection to its
// retransmission timer (retransmit). A host that has rebooted answers
// the probe with a reset.
func (e *endpoint) keepAliveProbe() {
	e.kaArmed = false
	if !e.ka.on || e.gone() {
		return
	}
	n, pe := e.n, e.peer
	if e.h.m.Paused() {
		// This end's own host is frozen: its kernel's timer doesn't run.
		e.kaArmed = true
		n.env.After(wheel(e.ka.interval), e.keepAliveProbe)
		return
	}
	if e.kaSent >= e.ka.count {
		// Nothing came back since the last probe, whatever the link is
		// now: the timer finds every probe unanswered.
		n.env.Logf("network: keep-alive timed out %s -> %s after %d probes", e.local, e.rem, e.kaSent)
		n.note("connection timed out (keep-alive)")
		e.err = syscall.ETIMEDOUT
		e.w.Broadcast()
		return
	}
	if _, owed := e.out.unacknowledged(); owed {
		return // no probes while data is unacknowledged: the retransmission timer's ([retransmission-timeout])
	}
	if e.answered() {
		if pe.h.m.Boots() != pe.inc {
			n.env.Logf("network: keep-alive probe %s -> %s answered with a reset (the host rebooted)", e.local, e.rem)
			n.note("keep-alive probe drew a reset")
			e.abort()
			return
		}
		e.heard = n.env.Elapsed() // answered: alive, and nothing to simulate until the next cut
		return
	}
	e.kaSent++
	e.kaArmed = true
	n.env.After(wheel(e.ka.interval), e.keepAliveProbe)
}

// The retransmission timer's schedule (Linux, tcp_retries2 = 15, a
// round trip far below the 200ms minimum timeout, one segment
// outstanding): how long after a segment was first transmitted each
// retransmission of it goes out, and when the timer gives up. A first
// retransmission after 200ms (a tail loss probe), then the timeout:
// 200ms, doubling at each retransmission up to 120s (TCP_RTO_MIN,
// TCP_RTO_MAX), each firing late by the kernel's timer wheel (wheel).
// The timer gives up the first time it fires 924.6s or more after the
// first retransmission (tcp_retries2's "hypothetical timeout",
// Documentation/networking/ip-sysctl.rst; tcp_write_timeout): the 16th
// retransmission's time, 949.688s after the send. A real kernel
// measured 948.6s (tools/oracle/net/rto.sh).
var retransmitAt, retransmitGiveUp = func() ([]time.Duration, time.Duration) {
	at := []time.Duration{wheel(200 * time.Millisecond)}
	rto := 200 * time.Millisecond
	for at[len(at)-1]-at[0] < 924600*time.Millisecond {
		at = append(at, at[len(at)-1]+wheel(rto))
		rto = min(2*rto, 120*time.Second)
	}
	return at[:len(at)-1], at[len(at)-1]
}()

// wheel is when a kernel timer armed for d fires: Linux's timer wheel
// (HZ=1000) rounds an expiry up to the granularity of the level its
// delay falls in, strictly after it (kernel/time/timer.c, calc_index):
// 1ms below 63ms, 8ms below 504ms, 64ms below 4.032s, 512ms below
// 32.256s, 4.096s below 258.048s; so a 120s timer fires after 122.88s.
// (The kernel rounds the absolute expiry; rounding the delay, as here,
// is as if each timer were armed on the level's boundary.)
func wheel(d time.Duration) time.Duration {
	ticks := int64(d / time.Millisecond)
	shift := 0
	for ticks >= 63<<shift {
		shift += 3
	}
	return time.Duration((ticks>>shift+1)<<shift) * time.Millisecond
}

// unacknowledged reports whether anything this direction sent is
// unacknowledged, and when the oldest of it was first transmitted.
func (p *pipe) unacknowledged() (since time.Duration, owed bool) {
	switch {
	case p.void || p.unacked:
		return p.lost, true
	case len(p.segs) > 0:
		return p.segs[0].sent, true
	}
	return 0, false
}

// armRetransmit starts this end's retransmission timer if what it sent
// may stay unacknowledged: called when it sends, and when its peer's host
// loses power or freezes, a link between them is cut, or its own host
// resumes. While the peer answers, a segment is acknowledged when it
// arrives and no timer is simulated.
func (e *endpoint) armRetransmit() {
	if e.rtArmed || e.gone() || e.h.m.Paused() || e.answered() {
		return
	}
	since, owed := e.out.unacknowledged()
	if !owed {
		return
	}
	waited := e.n.env.Elapsed() - since
	next := retransmitGiveUp
	for _, at := range retransmitAt {
		if at > waited {
			next = at
			break
		}
	}
	e.rtArmed = true
	e.n.env.After(max(next-waited, 0), e.retransmit)
}

// retransmit is the kernel's retransmission timer firing
// (tcp_retransmit_timer): the oldest unacknowledged segment is sent
// again, unless nobody acknowledged it for retransmitGiveUp, which ends
// the connection with ETIMEDOUT (tcp_write_err; no reset is sent). A
// retransmission that gets through is acknowledged, or, by a host that
// has rebooted, answered with a reset.
func (e *endpoint) retransmit() {
	e.rtArmed = false
	if e.gone() || e.h.m.Paused() {
		return // (a frozen host's timer doesn't run; Resume arms it again)
	}
	n, pe, o := e.n, e.peer, e.out
	since, owed := o.unacknowledged()
	if !owed {
		return
	}
	if n.env.Elapsed()-since >= retransmitGiveUp {
		// The timer gives up without sending again, whatever the path
		// is now (tcp_write_timeout comes before the retransmission).
		n.env.Logf("network: retransmission timed out %s -> %s: unacknowledged for %v", e.local, e.rem, n.env.Elapsed()-since)
		n.note("connection timed out (retransmission)")
		e.err = syscall.ETIMEDOUT
		o.segs = nil
		e.w.Broadcast()
		return
	}
	if e.answered() {
		if pe.h.m.Boots() != pe.inc {
			n.env.Logf("network: retransmission %s -> %s answered with a reset (the host rebooted)", e.local, e.rem)
			n.note("retransmission drew a reset")
			e.abort()
			return
		}
		// What is held is on its way again (Heal pumped it); what had
		// arrived unacknowledged is acknowledged now.
		o.unacked = false
		e.heard = n.env.Elapsed()
		return
	}
	e.armRetransmit()
}

func (e *endpoint) SetNoDelay(bool) error    { return e.option() }
func (e *endpoint) SetReadBuffer(int) error  { return e.option() }
func (e *endpoint) SetWriteBuffer(int) error { return e.option() }

// shut is the kernel's close of a socket (a Close, or the process's
// death): a FIN behind what was written; but with input the process
// never read, a reset instead, as Linux sends ([close-unread-resets]):
// what was written still goes first, and the reset discards what the
// peer hasn't read yet.
func (e *endpoint) shut() {
	if e.err != nil {
		return
	}
	if len(e.buf) > 0 {
		e.buf = nil
		e.err = syscall.ECONNRESET
		e.out.push(segment{rst: true})
		return
	}
	if !e.wshut { // else CloseWrite sent it
		e.out.push(segment{fin: true})
	}
}

// CloseWrite is (*net.TCPConn).CloseWrite, shutdown(SHUT_WR): the peer
// reads what was written and then EOF, and can still write; this end can
// still read, and its Writes fail with EPIPE ([half-close]).
func (e *endpoint) CloseWrite() error {
	e.live("close")
	e.n.w.Gosched()
	switch {
	case e.closed:
		return e.opErr("close", net.ErrClosed)
	case e.err != nil:
		return e.opErr("close", syscall.ENOTCONN)
	case !e.wshut:
		e.wshut = true
		e.out.push(segment{fin: true})
		e.w.Broadcast() // a Write parked on the window fails now
	}
	return nil
}

// CloseRead is (*net.TCPConn).CloseRead, shutdown(SHUT_RD): this end's
// Reads return EOF from now on, what it hadn't read is dropped, and so
// is what arrives later (the peer's Writes still succeed); it can still
// write ([half-close]).
func (e *endpoint) CloseRead() error {
	e.live("close")
	e.n.w.Gosched()
	switch {
	case e.closed:
		return e.opErr("close", net.ErrClosed)
	case e.err != nil:
		return e.opErr("close", syscall.ENOTCONN)
	}
	e.rshut = true
	e.buf = nil
	if o := e.peer.out; o.unread > 0 {
		// Queued segments still count; what was delivered is dropped.
		queued := 0
		for _, seg := range o.segs {
			queued += len(seg.data)
		}
		if o.unread = min(o.unread, queued); o.waiting > 0 {
			e.peer.w.Broadcast()
		}
	}
	e.w.Broadcast()
	return nil
}

func (e *endpoint) LocalAddr() net.Addr  { return e.local.tcp() }
func (e *endpoint) RemoteAddr() net.Addr { return e.rem.tcp() }

func (e *endpoint) SetDeadline(t time.Time) error {
	e.SetReadDeadline(t)
	return e.SetWriteDeadline(t)
}

func (e *endpoint) SetReadDeadline(t time.Time) error {
	e.rdl = t
	e.deadlineGen++
	e.w.Broadcast() // a blocked Read rechecks against the new deadline
	return nil
}

func (e *endpoint) SetWriteDeadline(t time.Time) error {
	e.wdl = t
	return nil
}

var _ net.Conn = (*endpoint)(nil)

// What the runner reads of a simnet.
var (
	_ device.Network          = (*Network)(nil)
	_ device.LinkReporter     = (*Network)(nil)
	_ device.TimelineReporter = (*Network)(nil)
	_ device.LatencyReporter  = (*Network)(nil)
	_ device.Releaser         = (*Network)(nil)
)

// StopFaults turns off random connection resets (the runner's recovery
// phase).
func (n *Network) StopFaults() {
	if !n.calm {
		n.calmAt = n.env.Elapsed()
	}
	n.calm = true // lossy links stop losing, UDP blocks lift; slow links stay slow (a property, not a fault)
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
