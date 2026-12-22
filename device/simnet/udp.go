package simnet

import (
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// UDP: datagrams between hosts. Each datagram is delivered whole or not at
// all, after its own latency (so datagrams reorder). With link.udp-loss
// and link.udp-dup, datagrams are lost and duplicated; a slow link
// (link.slow) delays them, a lossy link (link.lossy) loses them, and a
// link that blocks UDP drops them all until the network is calm. A
// partition, a crashed host, or a port nobody listens on drops them (UDP
// never holds traffic); a paused host's datagrams wait in its receive
// buffer, which holds udpBuffer of them and drops the rest.

const (
	udpBuffer = 256   // datagrams a socket's receive buffer holds
	maxUDP    = 65507 // the largest UDP payload over IPv4
)

func isUDP(network string) bool {
	switch network {
	case "udp", "udp4", "udp6":
		return true
	}
	return false
}

// udpAddr is a UDP address on the simulated network.
type udpAddr struct{ addr }

func (a udpAddr) Network() string { return "udp" }

// udp is a as the net package's code sees it: a *net.UDPAddr for a host
// named by its IP, else a itself.
func (a udpAddr) udp() net.Addr {
	if ip := hostIP(a.host); ip != nil {
		return &net.UDPAddr{IP: ip, Port: a.port}
	}
	return a
}

type datagram struct {
	from udpAddr
	data []byte
}

// packetConn is a UDP socket: net.PacketConn.
type packetConn struct {
	n           *Network
	h           *host
	w           *dst.Cond // ReadFrom's
	inc         int       // the host's boot that owns it
	owner       string    // the process that owns it
	born        int       // its owner's deaths when it was made
	a           udpAddr
	buf         []datagram
	closed      bool
	local       bool // bound to loopback ([loopback-is-local])
	rdl, wdl    time.Time
	deadlineGen int
}

// ListenPacket is net.ListenPacket on this host (UDP only).
func (h *host) ListenPacket(network, address string) (net.PacketConn, error) {
	h.n.w.Gosched()
	opErr := func(err error) error { return &net.OpError{Op: "listen", Net: network, Err: err} }
	if !isUDP(network) {
		return nil, opErr(net.UnknownNetworkError(network))
	}
	a, err := h.resolve(address)
	if err != nil {
		return nil, opErr(err)
	}
	if a.host != h.name {
		return nil, opErr(fmt.Errorf("can't listen on %s from host %s", a.host, h.name))
	}
	pc, err := h.bindUDP(a.port, opErr)
	if err != nil {
		return nil, err // a nil interface, not a nil *packetConn
	}
	pc.local = loopback(address)
	return pc, nil
}

func (h *host) bindUDP(port int, opErr func(error) error) (*packetConn, error) {
	if port == 0 {
		for h.packets[h.nextPort] != nil {
			h.nextPort++
		}
		port = h.nextPort
		h.nextPort++
	}
	if h.packets[port] != nil {
		return nil, opErr(syscall.EADDRINUSE)
	}
	if h.n.hosts == nil {
		return nil, opErr(net.ErrClosed) // released ([late-callers-survive])
	}
	pc := &packetConn{n: h.n, h: h, w: newCond(), inc: h.m.Boots(), owner: h.owner(), a: udpAddr{addr{h.name, port}}}
	pc.born = h.n.deaths[pc.owner]
	h.packets[port] = pc
	return pc, nil
}

func (pc *packetConn) opErr(op string, err error) error {
	return &net.OpError{Op: op, Net: "udp", Source: pc.a, Err: err}
}

// ReadFrom is net.PacketConn.ReadFrom: one datagram, truncated to len(p).
func (pc *packetConn) live(op string) {
	pc.n.misused(op+" on "+pc.a.String(), pc.h, pc.owner, pc.inc, pc.born)
}

func (pc *packetConn) ReadFrom(p []byte) (int, net.Addr, error) {
	pc.live("read")
	pc.n.w.Gosched()
	if !pc.closed && !pc.rdl.IsZero() && pc.h.passed(pc.rdl) {
		// A deadline already past wins over queued datagrams, as Go
		// checks it before reading ([deadline-wins]).
		return 0, nil, pc.opErr("read", os.ErrDeadlineExceeded)
	}
	for {
		switch {
		case pc.closed:
			return 0, nil, pc.opErr("read", net.ErrClosed)
		case len(pc.buf) > 0:
			d := pc.buf[0]
			pc.buf = pc.buf[1:]
			return copy(p, d.data), d.from.udp(), nil
		}
		if pc.wait(pc.rdl, "read from udp "+pc.a.String()) {
			return 0, nil, pc.opErr("read", os.ErrDeadlineExceeded)
		}
	}
}

// wait parks until woken or the deadline passes; it reports a timeout.
func (pc *packetConn) wait(deadline time.Time, why string) bool {
	if deadline.IsZero() {
		pc.w.WaitAs(why)
		return false
	}
	if pc.h.passed(deadline) {
		return true
	}
	pc.w.WaitAsFor(why, pc.h.left(deadline))
	return pc.h.passed(deadline)
}

// WriteTo is net.PacketConn.WriteTo. It never blocks: the datagram is
// handed to the network, which may lose, duplicate or delay it.
func (pc *packetConn) WriteTo(p []byte, to net.Addr) (int, error) {
	pc.live("write")
	n := pc.n
	n.w.Gosched()
	switch {
	case pc.closed:
		return 0, pc.opErr("write", net.ErrClosed)
	case !pc.wdl.IsZero() && pc.h.passed(pc.wdl):
		return 0, pc.opErr("write", os.ErrDeadlineExceeded)
	case len(p) > maxUDP:
		return 0, pc.opErr("write", syscall.EMSGSIZE)
	}
	if to == nil {
		return 0, pc.opErr("write", fmt.Errorf("no destination address"))
	}
	dst, err := pc.h.resolve(to.String())
	if err != nil {
		return 0, pc.opErr("write", err)
	}
	if n.hosts[dst.host] == nil {
		return 0, pc.opErr("write", &net.DNSError{Err: "no such host", Name: dst.host, IsNotFound: true})
	}
	if pc.local && dst.host != pc.h.name {
		return 0, pc.opErr("write", syscall.EINVAL) // no route from loopback
	}
	var l *link
	{
		l = n.link(pc.h.name, dst.host)
		if l.udpBlocked && !n.calm {
			n.env.Logf("network: link %s -> %s blocks UDP; dropped a datagram", pc.h.name, dst.host)
			n.note("link blocked a datagram")
			return len(p), nil
		}
	}
	copies := 1
	if n.env.Happens(faults.LinkUDPDup()) {
		copies = 2
	}
	for range copies {
		if n.env.Happens(faults.LinkUDPLoss()) {
			n.env.Logf("network: lost a datagram %s -> %s", pc.a, dst)
			continue
		}
		d := n.latency()
		if l != nil {
			d += l.extra
			// The link's loss draws come from their own stream, after the
			// network's, so they move no other draw.
			if l.loss > 0 && !n.calm {
				if n.udpRng == nil {
					n.udpRng = n.env.Rand("udp-links")
				}
				if n.udpRng.Float64() < l.loss {
					n.env.Logf("network: lossy link %s -> %s lost a datagram", pc.h.name, dst.host)
					n.note("link lost a datagram")
					continue
				}
			}
		}
		data := append([]byte(nil), p...) // the receiver gets its own copy
		from := pc.a
		n.at(n.env.Elapsed()+d, func() { n.deliverUDP(from, dst, data) })
	}
	return len(p), nil
}

func (n *Network) deliverUDP(from udpAddr, to addr, data []byte) {
	if n.cut(from.host, to.host) {
		return // partitions drop datagrams
	}
	h := n.hosts[to.host]
	if h == nil || !h.m.Up() {
		return
	}
	pc := h.packets[to.port]
	if pc == nil || pc.closed || pc.inc != h.m.Boots() || pc.local && from.host != to.host {
		return // nobody listens there
	}
	if len(pc.buf) >= udpBuffer {
		n.env.Logf("network: %s's receive buffer is full; dropped a datagram", pc.a)
		return
	}
	pc.buf = append(pc.buf, datagram{from: from, data: data})
	pc.w.Broadcast()
}

func (pc *packetConn) Close() error {
	pc.live("close")
	pc.n.w.Gosched()
	pc.close()
	return nil
}

func (pc *packetConn) close() {
	if pc.closed {
		return
	}
	pc.closed = true
	pc.buf = nil // no ReadFrom gets them now; a goroutine still holding pc keeps a shell
	if pc.h.packets[pc.a.port] == pc {
		delete(pc.h.packets, pc.a.port)
	}
	pc.w.Broadcast()
}

func (pc *packetConn) LocalAddr() net.Addr { return pc.a.udp() }

// SetReadBuffer and SetWriteBuffer are accepted and change nothing: the
// socket's buffer is udpBuffer datagrams ([socket-options]).
func (pc *packetConn) SetReadBuffer(int) error  { return pc.option() }
func (pc *packetConn) SetWriteBuffer(int) error { return pc.option() }

func (pc *packetConn) option() error {
	pc.live("set")
	if pc.closed {
		return pc.opErr("set", net.ErrClosed)
	}
	return nil
}

func (pc *packetConn) SetDeadline(t time.Time) error {
	pc.rdl, pc.wdl = t, t
	pc.deadlineChanged()
	return nil
}

func (pc *packetConn) SetReadDeadline(t time.Time) error {
	pc.rdl = t
	pc.deadlineChanged()
	return nil
}

func (pc *packetConn) SetWriteDeadline(t time.Time) error {
	pc.wdl = t
	pc.deadlineChanged()
	return nil
}

func (pc *packetConn) deadlineChanged() {
	pc.deadlineGen++
	pc.w.Broadcast() // waiters recheck against the new deadline
}

// udpConn is a connected UDP socket (Dial("udp", ...)): it sends to its
// peer and, as on real systems, receives only from it.
type udpConn struct {
	*packetConn
	peer udpAddr
}

func (h *host) dialUDP(network, address string) (net.Conn, error) {
	h.n.w.Gosched()
	opErr := func(err error) error { return &net.OpError{Op: "dial", Net: network, Err: err} }
	to, err := h.resolve(address)
	if err != nil {
		return nil, opErr(err)
	}
	if h.n.hosts[to.host] == nil {
		return nil, opErr(&net.DNSError{Err: "no such host", Name: to.host, IsNotFound: true})
	}
	pc, err := h.bindUDP(0, opErr)
	if err != nil {
		return nil, err
	}
	return &udpConn{packetConn: pc, peer: udpAddr{to}}, nil
}

func (c *udpConn) Read(p []byte) (int, error) {
	for {
		k, from, err := c.ReadFrom(p)
		if err != nil {
			return k, err
		}
		if from.String() == c.peer.String() {
			return k, nil
		}
	}
}

func (c *udpConn) Write(p []byte) (int, error) { return c.WriteTo(p, c.peer) }
func (c *udpConn) RemoteAddr() net.Addr        { return c.peer.udp() }

var (
	_ net.PacketConn = (*packetConn)(nil)
	_ net.Conn       = (*udpConn)(nil)
)
