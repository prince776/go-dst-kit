package dst

import (
	"context"
	"net"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// trackNet wraps a simulated World's network, registering every handle
// it makes ([leak-registered]); everything else forwards verbatim, and
// Unwrap keeps what it wraps reachable through As ([as-unwraps]), so
// the helpers in net.go find the wrapped network's optional methods
// (CloseWrite, SetNoDelay, ...).
type trackNet struct {
	Net
	th trackHandle
}

func newTrackNet(n Net, reg *resourcetrack.Registry, m *sched.Machine) *trackNet {
	return &trackNet{Net: n, th: trackHandle{reg: reg, m: m}}
}

// Unwrap is the wrapped network.
func (t *trackNet) Unwrap() any { return t.Net }

func (t *trackNet) Listen(network, address string) (net.Listener, error) {
	ln, err := t.Net.Listen(network, address)
	if err != nil {
		return nil, err
	}
	return newTrackedListener(t.th, address, ln), nil
}

func (t *trackNet) Dial(network, address string) (net.Conn, error) {
	c, err := t.Net.Dial(network, address)
	if err != nil {
		return nil, err
	}
	return newTrackedConn(t.th, address, c), nil
}

func (t *trackNet) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	c, err := t.Net.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return newTrackedConn(t.th, address, c), nil
}

func (t *trackNet) ListenPacket(network, address string) (net.PacketConn, error) {
	pc, err := t.Net.ListenPacket(network, address)
	if err != nil {
		return nil, err
	}
	return newTrackedPacketConn(t.th, address, pc), nil
}

var (
	_ Net       = (*trackNet)(nil)
	_ Unwrapper = (*trackNet)(nil)
)

// trackListener is a listening socket: Close unregisters it and Accept
// registers each connection it takes, everything else forwarding
// verbatim.
type trackListener struct {
	net.Listener
	trackClose
}

func newTrackedListener(th trackHandle, address string, ln net.Listener) *trackListener {
	tl := &trackListener{Listener: ln}
	tl.trackClose.th = th
	tl.trackClose.entry = newTracked(th, resourcetrack.KindListener, address, tl)
	return tl
}

// Unwrap is the wrapped listener.
func (t *trackListener) Unwrap() any { return t.Listener }

// Accept takes the next connection as the wrapped listener does, and
// registers it (named by its peer's address).
func (t *trackListener) Accept() (net.Conn, error) {
	c, err := t.Listener.Accept()
	if err != nil {
		return nil, err
	}
	name := ""
	if ra := c.RemoteAddr(); ra != nil {
		name = ra.String()
	}
	return newTrackedConn(t.th, name, c), nil
}

// Close closes the listener and unregisters it; a second Close
// forwards like the wrapped listener's.
func (t *trackListener) Close() error {
	t.trackClose.close()
	return t.Listener.Close()
}

var (
	_ net.Listener = (*trackListener)(nil)
	_ Unwrapper    = (*trackListener)(nil)
)

// trackConn is a connection: Close unregisters it, everything else
// forwards verbatim.
type trackConn struct {
	net.Conn
	trackClose
}

func newTrackedConn(th trackHandle, address string, c net.Conn) *trackConn {
	tc := &trackConn{Conn: c}
	tc.trackClose.th = th
	tc.trackClose.entry = newTracked(th, resourcetrack.KindConn, address, tc)
	return tc
}

// Unwrap is the wrapped connection.
func (t *trackConn) Unwrap() any { return t.Conn }

// Close closes the connection and unregisters it; a second Close
// forwards like the wrapped connection's.
func (t *trackConn) Close() error {
	t.trackClose.close()
	return t.Conn.Close()
}

var (
	_ net.Conn  = (*trackConn)(nil)
	_ Unwrapper = (*trackConn)(nil)
)

// trackPacketConn is a packet connection (UDP): Close unregisters it,
// everything else forwards verbatim.
type trackPacketConn struct {
	net.PacketConn
	trackClose
}

func newTrackedPacketConn(th trackHandle, address string, pc net.PacketConn) *trackPacketConn {
	tp := &trackPacketConn{PacketConn: pc}
	tp.trackClose.th = th
	tp.trackClose.entry = newTracked(th, resourcetrack.KindPacketConn, address, tp)
	return tp
}

// Unwrap is the wrapped packet connection.
func (t *trackPacketConn) Unwrap() any { return t.PacketConn }

// Close closes the packet connection and unregisters it; a second Close
// forwards like the wrapped one's.
func (t *trackPacketConn) Close() error {
	t.trackClose.close()
	return t.PacketConn.Close()
}

var (
	_ net.PacketConn = (*trackPacketConn)(nil)
	_ Unwrapper      = (*trackPacketConn)(nil)
)
