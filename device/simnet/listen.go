package simnet

// listen.go: the listener and Accept. The package's model and
// laws are simnet.go's doc.

import (
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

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
	local  bool // bound to loopback: its own host's dials only ([loopback-is-local])
	// deadline is SetDeadline's: Accept gives up once it has passed.
	deadline time.Time
}

// Listen is net.Listen on this host.
func (h *host) Listen(network, address string) (net.Listener, error) {
	h.n.w.Gosched()
	opErr := func(err error) error { return &net.OpError{Op: "listen", Net: network, Err: err} }
	if h.n.hosts == nil {
		return nil, opErr(net.ErrClosed) // released ([late-callers-survive])
	}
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
	l := &listener{h: h, a: a, w: newCond(), owner: h.owner(), inc: h.m.Boots(), local: loopback(address)}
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
