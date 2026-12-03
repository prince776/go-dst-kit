package dst

import (
	"context"
	"errors"
	"net"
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
	return errors.ErrUnsupported
}
