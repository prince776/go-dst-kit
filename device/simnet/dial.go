package simnet

// dial.go: dialing, and the SYN retransmission schedule. The
// package's model and laws are simnet.go's doc.

import (
	"context"
	"net"
	"os"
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
	return h.DialContext(dst.WithWorld(context.Background(), h.w), network, address)
}

// DialContext is net.Dialer.DialContext; the context's deadline and
// cancellation follow the World.
//
//go:norace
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
	// Resolved: the errors from here on name the address, as Go's do.
	opErr = func(err error) error { return &net.OpError{Op: "dial", Net: network, Addr: to.tcp(), Err: err} }
	if err := ctx.Err(); err != nil {
		return nil, opErr(err)
	}
	d := &dial{h: h, to: to, w: newCond(), owner: h.owner(), start: n.env.Elapsed()}
	n.dials = append(n.dials, d)
	defer n.forgetDial(d)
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
//
//go:norace
func (d *dial) send() {
	n := d.h.n
	n.at(n.env.Elapsed()+n.latency(), d.arrive)
}

// arrive is the SYN reaching the listener's host (or not).
//
//go:norace
func (d *dial) arrive() {
	n := d.h.n
	if d.done {
		return
	}
	if n.cut(d.h.name, d.to.host) {
		d.lost() // in the partition
		return
	}
	dst := n.hosts[d.to.host]
	if !dst.m.Up() || dst.m.Paused() {
		d.lost() // power loss, or a frozen host, is silence
		return
	}
	if d.b != nil && d.b.inc == dst.m.Boots() && d.b.err == nil {
		// A SYN of a connection the listener already has (its reply
		// was lost): answered again, never a second connection.
		d.reply(d.a, nil)
		return
	}
	l := dst.listeners[d.to.port]
	if l == nil {
		d.reply(nil, syscall.ECONNREFUSED)
		return
	}
	local := addr{d.h.name, d.h.nextPort}
	d.h.nextPort++
	d.a, d.b = newConn(n, d.h, local, d.owner, dst, d.to, l.owner)
	l.queue = append(l.queue, d.b)
	l.w.Signal()
	d.reply(d.a, nil)
}

// reply sends the listener's answer back to the dialer, after a latency:
// a partition drops it.
//
//go:norace
func (d *dial) reply(c *endpoint, err error) {
	n := d.h.n
	r := &dialReply{d, c, err}
	n.at(n.env.Elapsed()+n.latency(), r.fire)
}

// dialReply is one answer to a SYN on its way back. (Methods, not
// closures: go:norace covers a function's own body only; see conn.go's
// pipe.pump.)
type dialReply struct {
	d   *dial
	c   *endpoint
	err error
}

//go:norace
func (r *dialReply) fire() {
	d := r.d
	if d.done {
		return
	}
	if d.h.n.cut(d.to.host, d.h.name) {
		d.lost()
		return
	}
	d.finish(r.c, r.err)
}

// lost arms the dial's retransmission timer, if none is pending: nothing
// answered its SYN. The timer sends the SYN again at the kernel's next
// time for it, or fails the dial with ETIMEDOUT at the last.
//
//go:norace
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

//go:norace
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
//
//go:norace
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
//
//go:norace
func (d *dial) drop() {
	d.done = true
	d.h.n.forgetDial(d)
}

// forgetDial removes d from the dials in progress (slices.DeleteFunc, in a
// loop the race detector doesn't see).
//
//go:norace
func (n *Network) forgetDial(d *dial) {
	k := 0
	for _, x := range n.dials {
		if x != d {
			n.dials[k] = x
			k++
		}
	}
	for i := k; i < len(n.dials); i++ {
		n.dials[i] = nil
	}
	n.dials = n.dials[:k]
}
