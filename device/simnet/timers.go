package simnet

// timers.go: every TCP timer in one place (keep-alive, the
// retransmission timeout, the timer-wheel rounding). The package's model
// and laws are simnet.go's doc.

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
