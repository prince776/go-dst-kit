package dst

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/prince776/go-dst-kit/internal/devmark"
)

// Net is a network between hosts, with the net package's interfaces.
// The real World's is the operating system's; a simulated World's
// connects simulated hosts by name, with latency, partitions and
// connection failures.
type Net interface {
	Listen(network, address string) (net.Listener, error)
	Dial(network, address string) (net.Conn, error)
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	// ListenPacket is net.ListenPacket (UDP). Dial("udp", ...) gives a
	// connected UDP socket.
	ListenPacket(network, address string) (net.PacketConn, error)
}

// CloseWrite shuts down the writing side of c, as (*net.TCPConn).CloseWrite
// does: the peer reads what was written and then EOF, and c can still
// read. It works on any connection with a CloseWrite method (a
// *net.TCPConn, a *net.UnixConn, a *tls.Conn, a simulated World's
// connection); another returns errors.ErrUnsupported. Code that has a
// net.Conn from a World's Net calls this where it would call
// c.(*net.TCPConn).CloseWrite(): a simulated connection is no
// *net.TCPConn.
func CloseWrite(c net.Conn) error {
	if x, ok := c.(interface{ CloseWrite() error }); ok {
		return x.CloseWrite()
	}
	if x, s, ok := asDev[interface{ CloseWrite() error }](c); ok {
		if s != nil {
			return devmark.Ret0(s, x.CloseWrite) // race detection (trackrace.go)
		}
		return x.CloseWrite()
	}
	return errors.ErrUnsupported
}

// CloseRead shuts down the reading side of c, as (*net.TCPConn).CloseRead
// does: c's Reads return EOF from then on, and it can still write. It
// works on any connection with a CloseRead method; another returns
// errors.ErrUnsupported.
func CloseRead(c net.Conn) error {
	if x, ok := c.(interface{ CloseRead() error }); ok {
		return x.CloseRead()
	}
	if x, s, ok := asDev[interface{ CloseRead() error }](c); ok {
		if s != nil {
			return devmark.Ret0(s, x.CloseRead)
		}
		return x.CloseRead()
	}
	return errors.ErrUnsupported
}

// The socket methods the net package has on its concrete types
// (*net.TCPConn, *net.UDPConn, *net.TCPListener), for code that has the
// interfaces a World's Net returns. Each calls the method of that name
// when the value or what it wraps has one (the net package's types do;
// a simulated World's do; a wrapper or a device of your own may: As
// walks the Unwrap chain, [as-unwraps]) and returns errors.ErrUnsupported
// when neither does, so nothing here depends on which network the World
// has. The direct check comes first: on the real World's connections it
// is all there is, allocation-free ([real-is-std]).

// ErrHostNotIP is what the typed UDP helpers return for an address whose
// host isn't an IP: a *net.UDPAddr and a netip.AddrPort hold an IP, and a
// simulated host named "db" has none. Use ReadFrom and WriteTo, or name
// the host by an IP literal.
var ErrHostNotIP = errors.New("dst: the address's host is not an IP")

func udpAddrOf(a net.Addr) (*net.UDPAddr, error) {
	if u, ok := a.(*net.UDPAddr); ok {
		return u, nil
	}
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return nil, fmt.Errorf("%w: %q (use ReadFrom and WriteTo, or name the host by an IP literal)", ErrHostNotIP, a.String())
	}
	return net.UDPAddrFromAddrPort(ap), nil
}

// ReadFromUDP is (*net.UDPConn).ReadFromUDP on pc: its own when it has
// one, else ReadFrom with the sender's address as a *net.UDPAddr
// (ErrHostNotIP, with the datagram read, if the sender's host isn't an
// IP).
func ReadFromUDP(pc net.PacketConn, b []byte) (int, *net.UDPAddr, error) {
	if x, ok := pc.(interface {
		ReadFromUDP([]byte) (int, *net.UDPAddr, error)
	}); ok {
		return x.ReadFromUDP(b)
	}
	if x, s, ok := asDev[interface {
		ReadFromUDP([]byte) (int, *net.UDPAddr, error)
	}](pc); ok {
		if s != nil {
			// A datagram: the buffer's write, no ioSync (trackrace.go).
			n, u, err := devmark.Ret1x3(s, x.ReadFromUDP, b)
			raceReadDone(s, b, n, err, false)
			return n, u, err
		}
		return x.ReadFromUDP(b)
	}
	n, from, err := pc.ReadFrom(b)
	if err != nil {
		return n, nil, err
	}
	u, err := udpAddrOf(from)
	return n, u, err
}

// WriteToUDP is (*net.UDPConn).WriteToUDP on pc: its own when it has one,
// else WriteTo.
func WriteToUDP(pc net.PacketConn, b []byte, addr *net.UDPAddr) (int, error) {
	if x, ok := pc.(interface {
		WriteToUDP([]byte, *net.UDPAddr) (int, error)
	}); ok {
		return x.WriteToUDP(b, addr)
	}
	if x, s, ok := asDev[interface {
		WriteToUDP([]byte, *net.UDPAddr) (int, error)
	}](pc); ok {
		if s != nil {
			n, err := devmark.Ret2x2(s, x.WriteToUDP, b, addr)
			raceWriteDone(b, n)
			return n, err
		}
		return x.WriteToUDP(b, addr)
	}
	return pc.WriteTo(b, addr)
}

// ReadFromUDPAddrPort is (*net.UDPConn).ReadFromUDPAddrPort on pc, as
// ReadFromUDP is ReadFromUDP.
func ReadFromUDPAddrPort(pc net.PacketConn, b []byte) (int, netip.AddrPort, error) {
	if x, ok := pc.(interface {
		ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error)
	}); ok {
		return x.ReadFromUDPAddrPort(b)
	}
	if x, s, ok := asDev[interface {
		ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error)
	}](pc); ok {
		if s != nil {
			n, a, err := devmark.Ret1x3(s, x.ReadFromUDPAddrPort, b)
			raceReadDone(s, b, n, err, false)
			return n, a, err
		}
		return x.ReadFromUDPAddrPort(b)
	}
	n, u, err := ReadFromUDP(pc, b)
	if err != nil {
		return n, netip.AddrPort{}, err
	}
	return n, u.AddrPort(), nil
}

// WriteToUDPAddrPort is (*net.UDPConn).WriteToUDPAddrPort on pc: its own
// when it has one, else WriteTo.
func WriteToUDPAddrPort(pc net.PacketConn, b []byte, addr netip.AddrPort) (int, error) {
	if x, ok := pc.(interface {
		WriteToUDPAddrPort([]byte, netip.AddrPort) (int, error)
	}); ok {
		return x.WriteToUDPAddrPort(b, addr)
	}
	if x, s, ok := asDev[interface {
		WriteToUDPAddrPort([]byte, netip.AddrPort) (int, error)
	}](pc); ok {
		if s != nil {
			n, err := devmark.Ret2x2(s, x.WriteToUDPAddrPort, b, addr)
			raceWriteDone(b, n)
			return n, err
		}
		return x.WriteToUDPAddrPort(b, addr)
	}
	return pc.WriteTo(b, net.UDPAddrFromAddrPort(addr))
}

// SetAcceptDeadline is (*net.TCPListener).SetDeadline on ln: Accept
// fails with a timeout (os.ErrDeadlineExceeded) once t has passed; the
// zero time means no deadline.
func SetAcceptDeadline(ln net.Listener, t time.Time) error {
	if x, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
		return x.SetDeadline(t)
	}
	if x, s, ok := asDev[interface{ SetDeadline(time.Time) error }](ln); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetDeadline, t)
		}
		return x.SetDeadline(t)
	}
	return errors.ErrUnsupported
}

// SetLinger is (*net.TCPConn).SetLinger on c. With sec 0, Close discards
// what wasn't sent and resets the connection: the peer's Read fails with
// ECONNRESET where it would have read to EOF.
func SetLinger(c net.Conn, sec int) error {
	if x, ok := c.(interface{ SetLinger(int) error }); ok {
		return x.SetLinger(sec)
	}
	if x, s, ok := asDev[interface{ SetLinger(int) error }](c); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetLinger, sec)
		}
		return x.SetLinger(sec)
	}
	return errors.ErrUnsupported
}

// SetNoDelay is (*net.TCPConn).SetNoDelay on c.
func SetNoDelay(c net.Conn, noDelay bool) error {
	if x, ok := c.(interface{ SetNoDelay(bool) error }); ok {
		return x.SetNoDelay(noDelay)
	}
	if x, s, ok := asDev[interface{ SetNoDelay(bool) error }](c); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetNoDelay, noDelay)
		}
		return x.SetNoDelay(noDelay)
	}
	return errors.ErrUnsupported
}

// SetKeepAlive is (*net.TCPConn).SetKeepAlive on c.
func SetKeepAlive(c net.Conn, keepalive bool) error {
	if x, ok := c.(interface{ SetKeepAlive(bool) error }); ok {
		return x.SetKeepAlive(keepalive)
	}
	if x, s, ok := asDev[interface{ SetKeepAlive(bool) error }](c); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetKeepAlive, keepalive)
		}
		return x.SetKeepAlive(keepalive)
	}
	return errors.ErrUnsupported
}

// SetKeepAlivePeriod is (*net.TCPConn).SetKeepAlivePeriod on c.
func SetKeepAlivePeriod(c net.Conn, d time.Duration) error {
	if x, ok := c.(interface{ SetKeepAlivePeriod(time.Duration) error }); ok {
		return x.SetKeepAlivePeriod(d)
	}
	if x, s, ok := asDev[interface{ SetKeepAlivePeriod(time.Duration) error }](c); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetKeepAlivePeriod, d)
		}
		return x.SetKeepAlivePeriod(d)
	}
	return errors.ErrUnsupported
}

// SetKeepAliveConfig is (*net.TCPConn).SetKeepAliveConfig on c.
func SetKeepAliveConfig(c net.Conn, config net.KeepAliveConfig) error {
	if x, ok := c.(interface {
		SetKeepAliveConfig(net.KeepAliveConfig) error
	}); ok {
		return x.SetKeepAliveConfig(config)
	}
	if x, s, ok := asDev[interface {
		SetKeepAliveConfig(net.KeepAliveConfig) error
	}](c); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetKeepAliveConfig, config)
		}
		return x.SetKeepAliveConfig(config)
	}
	return errors.ErrUnsupported
}

// SetReadBuffer is SetReadBuffer on a connection or a UDP socket
// (*net.TCPConn's, *net.UDPConn's): the size of the operating system's
// receive buffer.
func SetReadBuffer(sock any, bytes int) error {
	if x, ok := sock.(interface{ SetReadBuffer(int) error }); ok {
		return x.SetReadBuffer(bytes)
	}
	if x, s, ok := asDev[interface{ SetReadBuffer(int) error }](sock); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetReadBuffer, bytes)
		}
		return x.SetReadBuffer(bytes)
	}
	return errors.ErrUnsupported
}

// SetWriteBuffer is SetWriteBuffer on a connection or a UDP socket.
func SetWriteBuffer(sock any, bytes int) error {
	if x, ok := sock.(interface{ SetWriteBuffer(int) error }); ok {
		return x.SetWriteBuffer(bytes)
	}
	if x, s, ok := asDev[interface{ SetWriteBuffer(int) error }](sock); ok {
		if s != nil {
			return devmark.Ret1(s, x.SetWriteBuffer, bytes)
		}
		return x.SetWriteBuffer(bytes)
	}
	return errors.ErrUnsupported
}
