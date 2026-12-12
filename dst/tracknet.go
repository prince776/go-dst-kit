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
