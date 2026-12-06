package simnet

// options.go: the socket options. The package's model and laws
// are simnet.go's doc.

import (
	"net"
)

// The socket options of *net.TCPConn. SetLinger(0) changes what Close
// does; the others change nothing a program can see here (no Nagle
// delay, no socket buffer other than Options.Window, is modelled) and
// are accepted. All fail on a closed connection, as the net package's
// do ([socket-options]).

func (e *endpoint) option() error {
	e.live("set")
	if e.closed {
		return e.opErr("set", net.ErrClosed)
	}
	return nil
}

func (e *endpoint) SetLinger(sec int) error {
	if err := e.option(); err != nil {
		return err
	}
	e.linger0 = sec == 0
	return nil
}

func (e *endpoint) SetNoDelay(bool) error    { return e.option() }
func (e *endpoint) SetReadBuffer(int) error  { return e.option() }
func (e *endpoint) SetWriteBuffer(int) error { return e.option() }
