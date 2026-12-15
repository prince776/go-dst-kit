package dst

import (
	"io"
	"net"
	"time"

	"github.com/prince776/go-dst-kit/internal/links"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// The link layer: in a run that records its steps and keeps its links
// (the bundle's rerun), the tracking layer's wrappers tell internal/links
// what crossed them -- each Write's bytes and task, each Close, Dial,
// Accept and datagram, each disk call's end -- and, for a call that
// returned after the task was woken during it, which operation woke it.
// The hooks are in the generated variants (internal/genvariants): the
// variant's own method set is the inner's, links on or off, so io.Copy
// and the standard library's assertions take the same path
// ([links-no-schedule-change]); only the wrapper's own bookkeeping runs
// around the one forwarded call, and it never waits or yields. A
// wrapper pays one nil check per call without links.
//
// Verified:
//   - [links-no-schedule-change] A run that keeps its links takes exactly
//     the steps, decisions and draws of the same run without them, on a
//     network and a disk of the built-in kind and a user-written one,
//     through io.Copy's fast paths too; the wrappers' method sets are the
//     inner's.
//   - [links-zero-cost] A run that records no steps makes no link log, and
//     its World's network and filesystem are the device's own when no
//     detector wraps them.

// linkTok is what a hooked call keeps from its entry to its return.
type linkTok struct {
	t   *sched.Task
	tok links.Tok
	w   *links.Write
	p   []byte
}

func wakeOf(k linkTok) links.Wake {
	w := k.t.Woken()
	return links.Wake{Woken: w.How != "" && w.Step >= k.tok.Entry, Step: w.Step}
}

// linkBegin is the call's token: the running task and the step it begins
// in. Without a task (a goroutine the scheduler doesn't run) the token is
// empty and every hook after it does nothing.
func (th *trackHandle) linkBegin() linkTok {
	if th.lg == nil {
		return linkTok{}
	}
	t := sched.CurrentTask()
	if t == nil {
		return linkTok{}
	}
	return linkTok{t: t, tok: th.lg.Begin()}
}

// connLink is a connection's side of the log: its end.
type connLink struct {
	lg  *links.Log
	end *links.End
}

// newConnLink makes the end for c, a wrapped connection. Its two
// addresses are asked once, here: a device call the program didn't make,
// in recording runs only, which a device's getter must not schedule
// (devicetest checks, and the bundle's rerun retries without links when
// the run moves).
func newConnLink(lg *links.Log, c net.Conn, datagram bool) *connLink {
	local, remote := "", ""
	if a := c.LocalAddr(); a != nil {
		local = a.String()
	}
	if a := c.RemoteAddr(); a != nil {
		remote = a.String()
	}
	return &connLink{lg: lg, end: lg.NewEnd(local, remote, datagram)}
}

func (c *connLink) begin() linkTok {
	t := sched.CurrentTask()
	if t == nil {
		return linkTok{}
	}
	return linkTok{t: t, tok: c.lg.Begin()}
}

func (c *connLink) writeBegin(p []byte) linkTok {
	k := c.begin()
	if k.t != nil {
		k.p = p
		k.w = c.end.WriteStart(k.t.String(), k.tok, p)
	}
	return k
}

func (c *connLink) writeStringBegin(s string) linkTok {
	k := c.begin()
	if k.t != nil {
		k.p = []byte(s)
		k.w = c.end.WriteStart(k.t.String(), k.tok, k.p)
	}
	return k
}

func (c *connLink) writeEnd(k linkTok, n int, err error) {
	if k.t != nil {
		c.end.WriteDone(k.t.String(), k.tok, k.w, k.p, n, err, wakeOf(k))
	}
}

func (c *connLink) readEnd(k linkTok, p []byte, n int, err error) {
	if k.t != nil {
		c.end.ReadDone(k.t.String(), k.tok, p, n, err, wakeOf(k))
	}
}

// readFromEnd is a ReadFrom fast path's end: bytes the World never saw
// were written.
func (c *connLink) readFromEnd(k linkTok, n int64, err error) {
	if k.t != nil {
		c.end.WriteOpaque(k.t.String(), k.tok, int(n), err)
	}
}

// writeToEnd is a WriteTo fast path's end: bytes the World never saw
// were read; a wake during it gets its row ([links-opaque-wake]).
func (c *connLink) writeToEnd(k linkTok, n int64, err error) {
	if k.t != nil {
		c.end.ReadOpaque(k.t.String(), k.tok, int(n), err, wakeOf(k))
	}
}

func (c *connLink) closeCall(half bool) {
	if t := sched.CurrentTask(); t != nil {
		c.end.Close(t.String(), half)
	}
}

func (c *connLink) deadline(read, write bool) {
	if t := sched.CurrentTask(); t != nil {
		c.end.SetDeadline(t.String(), read, write)
	}
}

// pcLink is a packet connection's side of the log.
type pcLink struct {
	lg *links.Log
	pc *links.Packet
}

func newPCLink(lg *links.Log, c net.PacketConn) *pcLink {
	local := ""
	if a := c.LocalAddr(); a != nil {
		local = a.String()
	}
	return &pcLink{lg: lg, pc: lg.NewPacket(local)}
}

func (c *pcLink) begin() linkTok {
	t := sched.CurrentTask()
	if t == nil {
		return linkTok{}
	}
	return linkTok{t: t, tok: c.lg.Begin()}
}

func (c *pcLink) readFromEnd(k linkTok, p []byte, n int, from net.Addr, err error) {
	if k.t != nil {
		f := ""
		if from != nil {
			f = from.String()
		}
		c.pc.ReadFrom(k.t.String(), k.tok, p, n, f, err, wakeOf(k))
	}
}

func (c *pcLink) writeToEnd(k linkTok, p []byte, to net.Addr, n int, err error) {
	if k.t != nil && to != nil {
		c.pc.WriteTo(k.t.String(), k.tok, p, to.String(), n, err)
	}
}

// fileLink is an opened file's side of the log: the path its calls name.
type fileLink struct {
	lg   *links.Log
	path string
}

func newFileLink(th trackHandle, path string) *fileLink {
	return &fileLink{lg: th.lg, path: path}
}

func (f *fileLink) begin() linkTok {
	t := sched.CurrentTask()
	if t == nil {
		return linkTok{}
	}
	return linkTok{t: t, tok: f.lg.Begin()}
}

// end records the file call op, which just returned.
func (f *fileLink) end(k linkTok, op string) {
	if k.t != nil {
		f.lg.IODone(k.t.String(), op, f.path, k.tok, wakeOf(k))
	}
}

// listenLink is a listener's side of the log.
type listenLink struct {
	lg *links.Log
	ln *links.Listener
}

// linkListen registers a listener opened at address by th's process.
func (th *trackHandle) linkListen(address string) *listenLink {
	if th.lg == nil {
		return nil
	}
	task := ""
	if t := sched.CurrentTask(); t != nil {
		task = t.String()
	}
	return &listenLink{lg: th.lg, ln: th.lg.Listen(hostName(th.m), address, task)}
}

// linkAccepted gives an accepted connection its end, and records the
// accept.
func (th *trackHandle) linkAccepted(c net.Conn, ll *listenLink, k linkTok) net.Conn {
	if ll == nil || k.t == nil {
		return c
	}
	cl := newConnLink(th.lg, c, false)
	setConnLink(c, cl)
	ll.ln.AcceptDone(k.t.String(), k.tok, cl.end, wakeOf(k))
	return c
}

// linkDialed gives a dialed connection its end, and records the dial.
func (th *trackHandle) linkDialed(c net.Conn, network, address string, k linkTok) net.Conn {
	if th.lg == nil || k.t == nil {
		return c
	}
	cl := newConnLink(th.lg, c, isDatagramNet(network))
	setConnLink(c, cl)
	th.lg.DialDone(k.t.String(), k.tok, address, cl.end, wakeOf(k))
	return c
}

// isDatagramNet says a Dial's network is a datagram's (a connected UDP
// socket), not a stream's.
func isDatagramNet(network string) bool {
	switch network {
	case "udp", "udp4", "udp6", "unixgram", "ip", "ip4", "ip6":
		return true
	}
	return false
}

// closeStater is every variant's way to its trackClose (generated).
type closeStater interface{ closeState() *trackClose }

func setConnLink(c net.Conn, cl *connLink) {
	if cs, ok := c.(closeStater); ok {
		cs.closeState().cl = cl
	}
}

var (
	_ io.Reader
	_ time.Time
)
