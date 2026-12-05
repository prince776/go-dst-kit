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
	"net"
	"syscall"
	"time"
)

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

// nextAfter is the next firing of a schedule (retransmitAt) after waited:
// the first entry at or past it, or def if none is left. nextRetransmission
// uses at >= waited (a retransmission due now fires now); armRetransmit
// starts its timer strictly after (at > waited).
func nextAfter(schedule []time.Duration, waited, def time.Duration, atOrPast bool) time.Duration {
	for _, at := range schedule {
		if atOrPast && at >= waited || !atOrPast && at > waited {
			return at
		}
	}
	return def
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
	next := nextAfter(retransmitAt, waited, retransmitGiveUp, false)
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
