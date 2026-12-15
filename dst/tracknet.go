package dst

import (
	"context"
	"net"

	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// trackNet wraps a simulated World's network, registering every handle
// it makes ([leak-registered]), each call as device code with race
// detection on (trackrace.go); everything else forwards verbatim, and
// Unwrap keeps what it wraps reachable through As ([as-unwraps]), so
// the helpers in net.go find the wrapped network's optional methods
// (CloseWrite, SetNoDelay, ...).
type trackNet struct {
	Net
	th trackHandle
}

// newTrackNet wraps n: reg nil with tracking off, s nil with race
// detection off (not both: then nothing is wrapped).
func newTrackNet(n Net, reg *resourcetrack.Registry, m *sched.Machine, s *sched.Scheduler) *trackNet {
	return &trackNet{Net: n, th: trackHandle{reg: reg, m: m, s: s}}
}

// Unwrap is the wrapped network.
func (t *trackNet) Unwrap() any { return t.Net }

func (t *trackNet) Listen(network, address string) (net.Listener, error) {
	var ln net.Listener
	var err error
	if rs := t.th.race(); rs != nil {
		ln, err = devmark.Ret2x2(rs, t.Net.Listen, network, address)
	} else {
		ln, err = t.Net.Listen(network, address)
	}
	if err != nil {
		return nil, err
	}
	tl := newTrackedListener(t.th, address, ln)
	if t.th.lg != nil {
		if cs, ok := tl.(closeStater); ok {
			cs.closeState().ll = t.th.linkListen(address)
		}
	}
	return tl, nil
}

func (t *trackNet) Dial(network, address string) (net.Conn, error) {
	var c net.Conn
	var err error
	k := t.th.linkBegin()
	if rs := t.th.race(); rs != nil {
		c, err = devmark.Ret2x2(rs, t.Net.Dial, network, address)
	} else {
		c, err = t.Net.Dial(network, address)
	}
	if err != nil {
		return nil, err
	}
	return t.th.linkDialed(newTrackedConn(t.th, address, c), network, address, k), nil
}

func (t *trackNet) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	var c net.Conn
	var err error
	k := t.th.linkBegin()
	if rs := t.th.race(); rs != nil {
		c, err = devmark.Ret3x2(rs, t.Net.DialContext, ctx, network, address)
	} else {
		c, err = t.Net.DialContext(ctx, network, address)
	}
	if err != nil {
		return nil, err
	}
	return t.th.linkDialed(newTrackedConn(t.th, address, c), network, address, k), nil
}

func (t *trackNet) ListenPacket(network, address string) (net.PacketConn, error) {
	var pc net.PacketConn
	var err error
	if rs := t.th.race(); rs != nil {
		pc, err = devmark.Ret2x2(rs, t.Net.ListenPacket, network, address)
	} else {
		pc, err = t.Net.ListenPacket(network, address)
	}
	if err != nil {
		return nil, err
	}
	tp := newTrackedPacketConn(t.th, address, pc)
	if t.th.lg != nil {
		if cs, ok := tp.(closeStater); ok {
			cs.closeState().pl = newPCLink(t.th.lg, tp)
		}
	}
	return tp, nil
}

var (
	_ Net       = (*trackNet)(nil)
	_ Unwrapper = (*trackNet)(nil)
)
