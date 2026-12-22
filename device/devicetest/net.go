package devicetest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/runhook"
)

// netChecks run against w.Net() of a fresh World.
var netChecks = []Check{
	{"net/echo", netEcho},
	{"net/half-close", netHalfClose},
	{"net/accept-deadline", netAcceptDeadline},
	{"net/linger-zero", netLingerZero},
	{"net/options", netOptions},
	{"net/stream-in-order", netStream},
	{"net/concurrent-writes", netConcurrentWrites},
	{"net/refused", netRefused},
	{"net/dial-timeout", netDialTimeout},
	{"net/read-deadline", netDeadline},
	{"net/past-deadline-wins", netPastDeadline},
	{"net/write-deadline-wakes", netWriteDeadlineWakes},
	{"net/close", netClose},
	{"net/addrs-pair", netAddrsPair},
	{"net/addr-getters-quiet", netAddrGettersQuiet},
	{"udp/echo", udpEcho},
	{"udp/typed", udpTyped},
	{"udp/boundaries", udpBoundaries},
	{"udp/connected", udpConnected},
	{"udp/read-deadline", udpDeadline},
	{"udp/past-deadline-wins", udpPastDeadline},
	{"udp/close-unblocks", udpClose},
}

// netConcurrentWrites: goroutines writing to one connection at once, each
// one Write larger than any window (6MiB of one byte), deliver each
// Write's bytes whole, one after another: Go holds a net.Conn's write
// lock for the whole Write.
func netConcurrentWrites(w *dst.World) {
	const writers, size = 3, 6 << 20
	ln := listen(w)
	defer ln.Close()
	got := dst.MakeChan[[]byte](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			got.Send(nil)
			return
		}
		defer c.Close()
		b, _ := io.ReadAll(c)
		got.Send(b)
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	errs := make([]error, writers)
	var wg dst.WaitGroup
	for g := range writers {
		wg.Go(w, func() {
			_, errs[g] = c.Write(bytes.Repeat([]byte{byte('a' + g)}, size))
		})
	}
	wg.Wait()
	c.Close()
	for _, err := range errs {
		must(err)
	}
	b, _ := got.Recv()
	if len(b) != writers*size {
		failf("read %d bytes, want %d", len(b), writers*size)
	}
	seen := map[byte]bool{}
	for i := 0; i < len(b); i += size {
		run := b[i : i+size]
		if seen[run[0]] || bytes.Count(run, run[:1]) != size {
			failf("the Writes' bytes interleave: the run at %d starts %q and isn't one Write's", i, run[0])
		}
		seen[run[0]] = true
	}
}

func listen(w *dst.World) net.Listener {
	ln, err := w.Net().Listen("tcp", "localhost:0")
	must(err)
	return ln
}

func netEcho(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		io.Copy(c, c)
		c.Close()
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	for _, msg := range []string{"hello", "world", "!"} {
		_, err := c.Write([]byte(msg))
		must(err)
		buf := make([]byte, len(msg))
		_, err = io.ReadFull(c, buf)
		must(err)
		if string(buf) != msg {
			failf("echo %q, want %q", buf, msg)
		}
	}
	c.Close()
}

// netHalfClose: CloseWrite ends one direction only (the request/response
// shape "write, shut, read to the end"), and CloseRead the other.
func netHalfClose(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	served := dst.MakeChan[string](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			served.Send("accept: " + err.Error())
			return
		}
		defer c.Close()
		c.SetDeadline(w.Now().Add(30 * time.Second)) // a failure, not a hang
		req, err := io.ReadAll(c)                    // to the client's CloseWrite
		if err != nil {
			served.Send("read: " + err.Error())
			return
		}
		// The client's writing side is shut; ours isn't.
		if _, err := c.Write(append([]byte("re: "), req...)); err != nil {
			served.Send("write after the peer's CloseWrite: " + err.Error())
			return
		}
		served.Send("")
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	defer c.Close()
	c.SetDeadline(w.Now().Add(30 * time.Second))
	_, err = c.Write([]byte("request"))
	must(err)
	must(dst.CloseWrite(c))
	if _, err := c.Write([]byte("more")); err == nil {
		failf("a Write after CloseWrite succeeded")
	}
	resp, err := io.ReadAll(c)
	must(err)
	if string(resp) != "re: request" {
		failf("after CloseWrite the client read %q, want %q", resp, "re: request")
	}
	if why, _ := served.Recv(); why != "" {
		failf("the server: %s", why)
	}

	// CloseRead: Reads say EOF, Writes still go through.
	got := dst.MakeChan[string](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			got.Send("accept: " + err.Error())
			return
		}
		defer c.Close()
		c.SetDeadline(w.Now().Add(30 * time.Second))
		b, err := io.ReadAll(c)
		if err != nil {
			got.Send("read: " + err.Error())
			return
		}
		got.Send(string(b))
	})
	c2, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	must(dst.CloseRead(c2))
	if n, err := c2.Read(make([]byte, 8)); n != 0 || err != io.EOF {
		failf("a Read after CloseRead: %d, %v; want 0, EOF", n, err)
	}
	_, err = c2.Write([]byte("still writing"))
	must(err)
	must(c2.Close())
	if b, _ := got.Recv(); b != "still writing" {
		failf("the peer of a CloseRead read %q, want %q", b, "still writing")
	}
	if err := dst.CloseWrite(c2); err == nil {
		failf("CloseWrite on a closed connection succeeded")
	}
	if err := dst.CloseRead(c2); err == nil {
		failf("CloseRead on a closed connection succeeded")
	}
}

func netStream(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	got := dst.MakeChan[[]byte](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			got.Send(nil)
			return
		}
		b, _ := io.ReadAll(c)
		got.Send(b)
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	var want bytes.Buffer
	for i := range 100 {
		chunk := bytes.Repeat([]byte{byte(i)}, 1+i%7)
		want.Write(chunk)
		_, err := c.Write(chunk)
		must(err)
	}
	must(c.Close())
	if b, _ := got.Recv(); !bytes.Equal(b, want.Bytes()) {
		failf("received %d bytes, want %d in order", len(b), want.Len())
	}
}

func netRefused(w *dst.World) {
	ln := listen(w)
	addr := ln.Addr().String()
	ln.Close()
	if _, err := w.Net().Dial("tcp", addr); err == nil {
		failf("dialing a closed listener succeeded")
	}
	if _, err := ln.Accept(); !errors.Is(err, net.ErrClosed) {
		failf("Accept after Close: %v", err)
	}
}

func netDeadline(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	w.Go(func() {
		c, err := ln.Accept()
		if err == nil {
			w.Sleep(200 * time.Millisecond) // say nothing for a while
			c.Close()
		}
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	defer c.Close()
	c.SetReadDeadline(w.Now().Add(20 * time.Millisecond))
	_, err = c.Read(make([]byte, 1))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		failf("read past the deadline: %v", err)
	}
}

// netPastDeadline: a read deadline already past wins over data waiting
// to be read, as Go checks the deadline before it reads; lifting it, the
// data is still there.
func netPastDeadline(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	w.Go(func() {
		if c, err := ln.Accept(); err == nil {
			c.Write([]byte("hello"))
			w.Sleep(time.Second)
			c.Close()
		}
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	defer c.Close()
	c.SetReadDeadline(w.Now().Add(5 * time.Second))
	buf := make([]byte, 1)
	_, err = io.ReadFull(c, buf) // "h": the rest has arrived with it
	must(err)
	c.SetReadDeadline(w.Now().Add(-time.Second))
	if n, err := c.Read(make([]byte, 8)); !errors.Is(err, os.ErrDeadlineExceeded) {
		failf("read with data waiting and a deadline past: %d bytes, %v; want a deadline error", n, err)
	}
	c.SetReadDeadline(w.Now().Add(5 * time.Second))
	rest := make([]byte, 4)
	_, err = io.ReadFull(c, rest)
	must(err)
	if string(rest) != "ello" {
		failf("after lifting the deadline read %q, want \"ello\"", rest)
	}
}

// netWriteDeadlineWakes: a Write blocked because the peer doesn't read
// returns at once (what it wrote, and a timeout) when SetWriteDeadline
// moves its deadline into the past, as Go wakes it. (A network that
// buffers without bound never blocks a Write, and passes.)
func netWriteDeadlineWakes(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	accepted := dst.MakeChan[net.Conn](w, 1)
	w.Go(func() {
		c, _ := ln.Accept() // and never read
		accepted.Send(c)
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	type result struct {
		n   int
		err error
		at  time.Time
	}
	done := dst.MakeChan[result](w, 1)
	// 16MiB, more than Linux's largest default send and receive buffers
	// together (tcp_wmem 4MiB, tcp_rmem 6MiB), in Writes of one reused
	// 1MiB buffer: the run holds no more than the network does. A device
	// that buffers without limit holds all of it per seed, so keep it
	// small: at 64MiB, -race workers were killed for memory.
	const size = 16 << 20
	chunk := make([]byte, 1<<20)
	w.Go(func() {
		total := 0
		for total < size {
			n, err := c.Write(chunk)
			total += n
			if err != nil {
				done.Send(result{total, err, w.Now()})
				return
			}
		}
		done.Send(result{total, nil, w.Now()})
	})
	w.Sleep(20 * time.Millisecond) // the Write fills the buffers and blocks
	set := w.Now()
	c.SetWriteDeadline(set)
	r, _ := done.Recv()
	// A clean end: the peer reads what was sent, then EOF, leaving
	// nothing in flight.
	c.Close()
	if peer, _ := accepted.Recv(); peer != nil {
		io.Copy(io.Discard, peer)
		peer.Close()
	}
	if r.err == nil && r.n == size {
		return // the network holds it all: no Write blocks, nothing to wake
	}
	if !errors.Is(r.err, os.ErrDeadlineExceeded) || r.n >= size {
		failf("a Write blocked on a peer that doesn't read: %d bytes, %v after its deadline was set to now; want fewer than %d and a deadline error", r.n, r.err, size)
	}
	if late := r.at.Sub(set); late > 50*time.Millisecond {
		failf("the blocked Write returned %v after SetWriteDeadline moved its deadline to now; want at once", late)
	}
}

func netClose(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	w.Go(func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		failf("read after the peer closed: %v", err)
	}
	must(c.Close())
	if _, err := c.Write([]byte("x")); err == nil {
		failf("write after Close succeeded")
	}
}

// pairedConns dials a fresh listener and returns both ends.
func pairedConns(w *dst.World) (dialed, accepted net.Conn, closeAll func()) {
	ln := listen(w)
	got := dst.MakeChan[net.Conn](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			got.Send(nil)
			return
		}
		got.Send(c)
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	s, _ := got.Recv()
	if s == nil {
		failf("Accept failed after a Dial")
	}
	return c, s, func() { c.Close(); s.Close(); ln.Close() }
}

// netAddrsPair: an accepted connection's addresses are its dialer's,
// swapped, as on the real network: its RemoteAddr is the dialer's
// LocalAddr and its LocalAddr the dialer's RemoteAddr. The kit names the
// write that woke a read by pairing the two ends this way; a network whose
// accepted connections report other addresses (a wildcard "[::]:7000" for
// "kv:7000") is paired by nothing, and its reads are "unknown".
func netAddrsPair(w *dst.World) {
	c, s, done := pairedConns(w)
	defer done()
	if c.LocalAddr().String() != s.RemoteAddr().String() {
		failf("the dialer's LocalAddr is %s, the accepted connection's RemoteAddr %s: they should be equal", c.LocalAddr(), s.RemoteAddr())
	}
	if c.RemoteAddr().String() != s.LocalAddr().String() {
		failf("the dialer's RemoteAddr is %s, the accepted connection's LocalAddr %s: they should be equal", c.RemoteAddr(), s.LocalAddr())
	}
	if c.LocalAddr().String() == c.RemoteAddr().String() {
		failf("both ends of a connection have the address %s: they should differ", c.LocalAddr())
	}
}

// netAddrGettersQuiet: asking a connection, a listener or a packet
// connection for its addresses takes no scheduling step and no simulated
// time: the kit asks each connection once, in the runs that record their
// steps, a call the program never made, and a getter that waited would
// make the recording run differ from the sweep's.
func netAddrGettersQuiet(w *dst.World) {
	c, s, done := pairedConns(w)
	defer done()
	t0 := w.Now()
	n0, simulated := runhook.StepsOf(w)
	for range 3 {
		for _, x := range []net.Conn{c, s} {
			_ = x.LocalAddr().String()
			_ = x.RemoteAddr().String()
		}
	}
	if n1, _ := runhook.StepsOf(w); simulated && n1 != n0 {
		failf("a connection's address getters took %d scheduling steps: they must not wait or yield", n1-n0)
	}
	if d := w.Since(t0); d > 50*time.Millisecond {
		failf("a connection's address getters took %v: they must not wait", d)
	}
}

// listenUDP is a datagram socket of the network under test. A network
// without datagrams says so with errors.ErrUnsupported, and the check
// that asked is skipped ([no-datagrams-skips]); any other error fails it.
func listenUDP(w *dst.World) net.PacketConn {
	pc, err := w.Net().ListenPacket("udp", "localhost:0")
	if errors.Is(err, errors.ErrUnsupported) {
		panic(skip(fmt.Sprintf("the network has no datagrams (ListenPacket: %v)", err)))
	}
	must(err)
	return pc
}

// udpServe echoes every datagram back to its sender until pc is closed.
func udpServe(w *dst.World, pc net.PacketConn) {
	w.Go(func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo(buf[:n], from)
		}
	})
}

func udpEcho(w *dst.World) {
	srv := listenUDP(w)
	defer srv.Close()
	udpServe(w, srv)
	cl := listenUDP(w)
	defer cl.Close()
	_, err := cl.WriteTo([]byte("ping"), srv.LocalAddr())
	must(err)
	buf := make([]byte, 64)
	cl.SetReadDeadline(w.Now().Add(5 * time.Second))
	n, from, err := cl.ReadFrom(buf)
	must(err)
	if string(buf[:n]) != "ping" || from.String() != srv.LocalAddr().String() {
		failf("got %q from %v, want \"ping\" from %v", buf[:n], from, srv.LocalAddr())
	}
}

// Datagrams arrive whole: each read returns exactly one datagram.
func udpBoundaries(w *dst.World) {
	srv := listenUDP(w)
	defer srv.Close()
	cl := listenUDP(w)
	defer cl.Close()
	sizes := map[int]bool{1: true, 100: true, 1200: true}
	for _, n := range []int{1, 100, 1200} { // in a fixed order: a check is simulated code
		_, err := cl.WriteTo(bytes.Repeat([]byte{byte(n)}, n), srv.LocalAddr())
		must(err)
	}
	srv.SetReadDeadline(w.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	for range len(sizes) {
		n, _, err := srv.ReadFrom(buf)
		must(err)
		if !sizes[n] || !bytes.Equal(buf[:n], bytes.Repeat([]byte{byte(n)}, n)) {
			failf("read a %d-byte datagram, not one of those sent whole", n)
		}
		delete(sizes, n)
	}
}

func udpConnected(w *dst.World) {
	srv := listenUDP(w)
	defer srv.Close()
	udpServe(w, srv)
	c, err := w.Net().Dial("udp", srv.LocalAddr().String())
	must(err)
	defer c.Close()
	if c.RemoteAddr().String() != srv.LocalAddr().String() {
		failf("RemoteAddr %v, want %v", c.RemoteAddr(), srv.LocalAddr())
	}
	_, err = c.Write([]byte("hello"))
	must(err)
	c.SetReadDeadline(w.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	must(err)
	if string(buf[:n]) != "hello" {
		failf("read %q, want \"hello\"", buf[:n])
	}
}

func udpDeadline(w *dst.World) {
	pc := listenUDP(w)
	defer pc.Close()
	start := w.Now()
	pc.SetReadDeadline(start.Add(50 * time.Millisecond))
	_, _, err := pc.ReadFrom(make([]byte, 8))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		failf("read: %v, want a deadline error", err)
	}
	if w.Since(start) < 50*time.Millisecond {
		failf("deadline fired after %v, want 50ms", w.Since(start))
	}
}

// udpPastDeadline: a read deadline already past wins over a datagram
// waiting to be read, as Go checks the deadline before it reads; lifting
// it, the datagram is still there.
func udpPastDeadline(w *dst.World) {
	srv := listenUDP(w)
	defer srv.Close()
	cl := listenUDP(w)
	defer cl.Close()
	for _, msg := range []string{"a", "b"} {
		_, err := cl.WriteTo([]byte(msg), srv.LocalAddr())
		must(err)
	}
	buf := make([]byte, 8)
	srv.SetReadDeadline(w.Now().Add(5 * time.Second))
	n, _, err := srv.ReadFrom(buf)
	must(err)
	first := string(buf[:n])
	w.Sleep(20 * time.Millisecond) // the other has arrived
	srv.SetReadDeadline(w.Now().Add(-time.Second))
	if n, _, err := srv.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		failf("ReadFrom with a datagram waiting and a deadline past: %q, %v; want a deadline error", buf[:n], err)
	}
	srv.SetReadDeadline(w.Now().Add(5 * time.Second))
	n, _, err = srv.ReadFrom(buf)
	must(err)
	if got := first + string(buf[:n]); got != "ab" && got != "ba" {
		failf("after lifting the deadline read %q, %q; want the other datagram", first, buf[:n])
	}
}

func udpClose(w *dst.World) {
	pc := listenUDP(w)
	done := dst.MakeChan[error](w, 1)
	w.Go(func() {
		_, _, err := pc.ReadFrom(make([]byte, 8))
		done.Send(err)
	})
	w.Sleep(10 * time.Millisecond)
	must(pc.Close())
	if err, _ := done.Recv(); !errors.Is(err, net.ErrClosed) {
		failf("read after close: %v, want net.ErrClosed", err)
	}
}

// netDialTimeout: DialTimeout connects as Dial does, and fails as it does
// on a closed listener; a timeout of 0 is none, and a negative one fails
// with a timeout.
func netDialTimeout(w *dst.World) {
	ln := listen(w)
	// Serves every connection, not just the first: on a real network
	// another process's connection can reach this port (a loopback client
	// reusing it, a stale dial) and take an Accept, and the check's own
	// connection must still be served.
	w.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("hi"))
			c.Close()
		}
	})
	c, err := dst.DialTimeout(w, "tcp", ln.Addr().String(), time.Minute)
	must(err)
	c.SetReadDeadline(w.Now().Add(30 * time.Second)) // a hang is a failure, not a stuck suite
	b, err := io.ReadAll(c)
	c.Close()
	if string(b) != "hi" {
		failf("read %q (%v) over DialTimeout's connection", b, err)
	}
	// As in net: 0 is no timeout, and a negative one has already passed.
	c, err = dst.DialTimeout(w, "tcp", ln.Addr().String(), 0)
	if err != nil {
		failf("DialTimeout with timeout 0 (no timeout): %v", err)
	}
	c.Close()
	c, err = dst.DialTimeout(w, "tcp", ln.Addr().String(), -time.Second)
	if err == nil {
		c.Close()
		failf("DialTimeout with a negative timeout connected: it has already passed")
	}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		failf("DialTimeout with a negative timeout: %v, want a timeout", err)
	}
	addr := ln.Addr().String()
	ln.Close()
	// Nothing listens now. On a real network a stranger may bind the
	// freed port at once, so a connection is tried a few times: only a
	// refusal every time is the behaviour, and a success every time is not.
	for i := 0; ; i++ {
		c, err := dst.DialTimeout(w, "tcp", addr, time.Minute)
		if err != nil {
			return
		}
		c.Close()
		if i == 4 {
			failf("DialTimeout to a closed listener succeeded")
		}
		w.Sleep(10 * time.Millisecond)
	}
}

// The socket methods of the net package's concrete types, through the
// dst helpers. A device's sockets may lack an optional one (the helper
// then returns errors.ErrUnsupported, and the case asks nothing more);
// one that has it must do what the operating system's does.

// netAcceptDeadline: a listener's deadline ends an Accept with a timeout,
// and lifting it lets the next connection in.
func netAcceptDeadline(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	if err := dst.SetAcceptDeadline(ln, w.Now().Add(20*time.Millisecond)); errors.Is(err, errors.ErrUnsupported) {
		return
	} else {
		must(err)
	}
	if c, err := ln.Accept(); !errors.Is(err, os.ErrDeadlineExceeded) {
		failf("Accept past the listener's deadline: %v, %v; want a timeout", c, err)
	}
	if c, err := ln.Accept(); !errors.Is(err, os.ErrDeadlineExceeded) {
		failf("a second Accept past the deadline: %v, %v; want a timeout", c, err)
	}
	must(dst.SetAcceptDeadline(ln, time.Time{}))
	dialed := dst.MakeChan[error](w, 1)
	w.Go(func() {
		c, err := w.Net().Dial("tcp", ln.Addr().String())
		if err == nil {
			c.Close()
		}
		dialed.Send(err)
	})
	c, err := ln.Accept()
	must(err)
	c.Close()
	if err, _ := dialed.Recv(); err != nil {
		failf("the dial after the deadline was lifted: %v", err)
	}
	ln.Close()
	if err := dst.SetAcceptDeadline(ln, time.Time{}); err == nil {
		failf("SetDeadline on a closed listener succeeded")
	}
}

// netLingerZero: with SetLinger(0) a Close resets the connection: the
// peer's Read fails with ECONNRESET, where it would have read EOF.
func netLingerZero(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	got := dst.MakeChan[error](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			got.Send(err)
			return
		}
		defer c.Close()
		c.SetDeadline(w.Now().Add(30 * time.Second))
		_, err = io.ReadAll(c)
		got.Send(err)
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	if err := dst.SetLinger(c, 0); errors.Is(err, errors.ErrUnsupported) {
		c.Close()
		got.Recv()
		return
	} else {
		must(err)
	}
	must(c.Close())
	if err, _ := got.Recv(); !errors.Is(err, syscall.ECONNRESET) {
		failf("the peer of a Close with SetLinger(0) read to %v; want ECONNRESET", err)
	}
}

// netOptions: the options that change nothing a healthy connection shows
// (the keep-alive setters among them) are accepted on an open socket and
// refused on a closed one.
func netOptions(w *dst.World) {
	ln := listen(w)
	defer ln.Close()
	w.Go(func() {
		if c, err := ln.Accept(); err == nil {
			io.Copy(io.Discard, c)
			c.Close()
		}
	})
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	must(err)
	// A network without datagrams has no socket to set a buffer on: the
	// helpers then say ErrUnsupported for the nil socket, as for a socket
	// without the method.
	pc, err := w.Net().ListenPacket("udp", "localhost:0")
	if errors.Is(err, errors.ErrUnsupported) {
		pc = nil
	} else {
		must(err)
	}
	options := []struct {
		name string
		set  func() error
	}{
		{"SetNoDelay", func() error { return dst.SetNoDelay(c, true) }},
		{"SetLinger(-1)", func() error { return dst.SetLinger(c, -1) }},
		{"SetKeepAlive", func() error { return dst.SetKeepAlive(c, true) }},
		{"SetKeepAlivePeriod", func() error { return dst.SetKeepAlivePeriod(c, 30*time.Second) }},
		{"SetKeepAliveConfig", func() error {
			return dst.SetKeepAliveConfig(c, net.KeepAliveConfig{Enable: true, Idle: 30 * time.Second, Interval: 10 * time.Second, Count: 4})
		}},
		{"SetReadBuffer", func() error { return dst.SetReadBuffer(c, 1<<16) }},
		{"SetWriteBuffer", func() error { return dst.SetWriteBuffer(c, 1<<16) }},
		{"SetReadBuffer on a UDP socket", func() error { return dst.SetReadBuffer(pc, 1<<16) }},
		{"SetWriteBuffer on a UDP socket", func() error { return dst.SetWriteBuffer(pc, 1<<16) }},
	}
	has := map[string]bool{}
	for _, o := range options {
		switch err := o.set(); {
		case errors.Is(err, errors.ErrUnsupported):
		case err != nil:
			failf("%s on an open socket: %v", o.name, err)
		default:
			has[o.name] = true
		}
	}
	must(c.Close())
	if pc != nil {
		must(pc.Close())
	}
	for _, o := range options {
		if err := o.set(); has[o.name] && err == nil {
			failf("%s on a closed socket succeeded", o.name)
		}
	}
}

// udpTyped: the typed forms carry the same datagrams and name the sender
// by its IP. Where a host has no IP (a simulated host with a name), a
// typed read says so with dst.ErrHostNotIP and still returns the
// datagram.
func udpTyped(w *dst.World) {
	a, b := listenUDP(w), listenUDP(w)
	defer a.Close()
	defer b.Close()
	b.SetReadDeadline(w.Now().Add(5 * time.Second))
	a.SetReadDeadline(w.Now().Add(5 * time.Second))
	to, ok := b.LocalAddr().(*net.UDPAddr)
	if !ok {
		// No IP here: the untyped send, and the typed read's refusal.
		_, err := a.WriteTo([]byte("ping"), b.LocalAddr())
		must(err)
		buf := make([]byte, 16)
		n, from, err := dst.ReadFromUDP(b, buf)
		if !errors.Is(err, dst.ErrHostNotIP) || from != nil || string(buf[:n]) != "ping" {
			failf("ReadFromUDP from a host with no IP: %q, %v, %v; want the datagram and ErrHostNotIP", buf[:n], from, err)
		}
		return
	}
	n, err := dst.WriteToUDP(a, []byte("ping"), to)
	if err != nil || n != 4 {
		failf("WriteToUDP: %d, %v", n, err)
	}
	buf := make([]byte, 16)
	n, from, err := dst.ReadFromUDP(b, buf)
	must(err)
	if string(buf[:n]) != "ping" || from.String() != a.LocalAddr().String() {
		failf("ReadFromUDP: %q from %v; want \"ping\" from %v", buf[:n], from, a.LocalAddr())
	}
	n, err = dst.WriteToUDPAddrPort(b, []byte("pong"), from.AddrPort())
	if err != nil || n != 4 {
		failf("WriteToUDPAddrPort: %d, %v", n, err)
	}
	n, ap, err := dst.ReadFromUDPAddrPort(a, buf)
	must(err)
	if want := to.AddrPort(); string(buf[:n]) != "pong" || ap.Port() != want.Port() || ap.Addr().Unmap() != want.Addr().Unmap() {
		failf("ReadFromUDPAddrPort: %q from %v; want \"pong\" from %v", buf[:n], ap, want)
	}
}
