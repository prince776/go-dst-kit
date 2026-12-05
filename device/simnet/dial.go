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
	"context"
	"net"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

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
	return h.DialContext(context.Background(), network, address)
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
