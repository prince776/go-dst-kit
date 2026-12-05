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
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"syscall"
	"time"
	"weak"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault/faults"
)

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
	if at := nextAfter(retransmitAt, waited, 0, true); at >= waited {
		return since + at, true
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
		to.take(seg)
	}
	p.pump()
}

// take is what the arrival of one segment does to this end, once the pipe
// has let it through: a reset aborts it; an end already over, or of a boot
// or close that forgot the connection, answers with a reset; a FIN is EOF;
// bytes land in its buffer, or, with its read side shut, are dropped and
// hold no window ([half-close]).
func (e *endpoint) take(seg segment) {
	if seg.rst {
		e.abort()
		return
	}
	if e.err != nil {
		// This end is over (reset, or timed out): its kernel has no
		// socket for the segment and answers with a reset.
		e.peer.out.segs = nil
		e.out.push(segment{rst: true})
		return
	}
	if e.h.m.Boots() != e.inc || (e.closed && !seg.fin) {
		// The host restarted, or this end was closed: it answers
		// with a reset, behind whatever it already sent.
		e.peer.out.segs = nil
		e.out.push(segment{rst: true})
		e.err = syscall.ECONNRESET
		return
	}
	switch {
	case seg.fin:
		e.eof = true
	case e.rshut:
		// Read's side is shut: the bytes are taken and dropped, so
		// they hold no window ([half-close]).
		o := e.peer.out
		if o.unread = max(o.unread-len(seg.data), 0); o.waiting > 0 {
			e.peer.w.Broadcast()
		}
	default:
		e.buf = append(e.buf, seg.data...)
	}
	e.w.Broadcast()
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
