package devicetest_test

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/devicetest"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/sim"
)

// addrNet is simnet whose connections' addresses are wrong in one way:
// accepted connections report a wildcard local address ("[::]:PORT"), or
// every address getter yields to the scheduler first.
type addrNet struct {
	*simnet.Network
	wildcard, yields bool
}

func (n addrNet) Attach(h sim.Host) device.HostNet {
	return addrHost{HostNet: n.Network.Attach(h), n: n, host: h}
}

type addrHost struct {
	device.HostNet
	n    addrNet
	host sim.Host
}

func (h addrHost) Unwrap() any { return h.HostNet }

func (h addrHost) Dial(network, address string) (net.Conn, error) {
	c, err := h.HostNet.Dial(network, address)
	if err != nil {
		return nil, err
	}
	return addrConn{Conn: c, h: h}, nil
}

func (h addrHost) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	c, err := h.HostNet.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return addrConn{Conn: c, h: h}, nil
}

func (h addrHost) Listen(network, address string) (net.Listener, error) {
	ln, err := h.HostNet.Listen(network, address)
	if err != nil {
		return nil, err
	}
	return addrListener{Listener: ln, h: h}, nil
}

type addrListener struct {
	net.Listener
	h addrHost
}

func (l addrListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return addrConn{Conn: c, h: l.h, accepted: true}, nil
}

type addrConn struct {
	net.Conn
	h        addrHost
	accepted bool
}

func (c addrConn) Unwrap() any { return c.Conn }

func (c addrConn) LocalAddr() net.Addr {
	if c.h.n.yields {
		c.h.host.World().Gosched()
	}
	if c.h.n.wildcard && c.accepted {
		_, port, _ := strings.Cut(c.Conn.LocalAddr().String(), ":")
		return wildAddr("[::]:" + port)
	}
	return c.Conn.LocalAddr()
}

func (c addrConn) RemoteAddr() net.Addr {
	if c.h.n.yields {
		c.h.host.World().Gosched()
	}
	return c.Conn.RemoteAddr()
}

type wildAddr string

func (a wildAddr) Network() string { return "tcp" }
func (a wildAddr) String() string  { return string(a) }

// Verifies: [suite-catches]
// Fails if: the Net suite reports net/addrs-pair or net/addr-getters-quiet
// for the built-in network or the OS's, or (negative) misses a network
// whose accepted connections report a wildcard local address, or one whose
// address getters yield to the scheduler, or blames another check for
// them. The kit names the write that woke a read by pairing the two ends'
// addresses, in runs that ask each connection for them once.
func TestAddrChecksCatch(t *testing.T) {
	devicetest.InProcessForTest(t)
	expect := func(name string, mk func(env sim.Env) device.Network, want []string) {
		t.Helper()
		r := &recorder{TB: t}
		devicetest.Net(r, mk)
		if got := r.checks(); !slices.Equal(got, want) {
			t.Errorf("%s: failed checks %v, want %v; errors:\n%s", name, got, want, strings.Join(r.errs, "\n"))
		}
	}
	expect("simnet", dsttest.DefaultNetwork, nil)
	expect("a wildcard local address", func(env sim.Env) device.Network {
		return addrNet{Network: dsttest.DefaultNetwork(env).(*simnet.Network), wildcard: true}
	}, []string{"net/addrs-pair"})
	expect("getters that yield", func(env sim.Env) device.Network {
		return addrNet{Network: dsttest.DefaultNetwork(env).(*simnet.Network), yields: true}
	}, []string{"net/addr-getters-quiet"})
}
