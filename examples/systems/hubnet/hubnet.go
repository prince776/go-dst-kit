// Package hubnet is a simulated network of a test's own: every host
// plugged into one switch, connections that are byte streams and nothing
// else. It is built on packages device, sim, fault and dst alone, to show
// that a third-party network gets everything the built-in one
// (device/simnet) gets: the seed's randomness, a fault of its own
// declared as the built-in ones are, partitions, power losses and kills
// from the runner, markers, a line in the failure report, and the dst
// socket helpers (dst.CloseWrite, dst.SetNoDelay) on its connections.
//
// Its rules are simpler than simnet's, and its own:
//
//   - A connection is two streams of bytes: in order, exactly once, each
//     Write whole, after the hub's latency (one value per run).
//   - Nothing bounds what is in flight: a Write never blocks.
//   - There are no datagrams: ListenPacket and Dial("udp") say
//     errors.ErrUnsupported.
//   - A partition holds what crosses it, and Heal delivers it in order.
//     A dial across one, or to a host without power, waits for the heal,
//     the power, its context, or 30s (ETIMEDOUT).
//   - A host that loses power says nothing: its peers' reads wait. Back
//     on, it answers what an old connection sends with a reset. What a
//     partition held of its writes dies with it.
//   - A host frozen whole answers nothing: dials to it wait, and what is
//     sent to it arrives when it runs again.
//   - A killed process's sockets close: its peers read what it wrote,
//     then EOF; dials to its ports are refused. A connection nobody had
//     accepted is reset when its listener closes.
//   - A listener on a loopback address is its own host's: a dial from
//     another is refused.
//   - Data sent to a closed connection is answered with a reset.
//   - A port can flap (PortFlap): the switch renegotiates the link under
//     a Write and the connection is reset at both ends.
//
// With PortFlap not enabled it injects nothing and draws nothing but its
// latency.
//
// Bugs plants mistakes of such a network; the tests catch each (see
// hubnet_test.go).
//
// Verified:
//   - [hubnet-behaves-like-net] Connections match the net package's
//     semantics (devicetest's Net suite passes, its datagram checks
//     skipped: there are none).
//   - [hubnet-lifecycle] It does what the runner tells a network
//     (devicetest's NetLifecycle suite passes).
//   - [hubnet-honours-faults] With PortFlap not enabled no port flaps;
//     enabled, ports flap and the flap is marked and described.
//   - [hubnet-public-only] It imports nothing of go-dst-kit but dst,
//     device, sim and fault: what a network outside this repository can.
//   - [hubnet-reached-per-run] A test reaches a run's hub from any World
//     of the run (dst.Device[*hubnet.Network](w, "net")), whatever other
//     runs the process is in the middle of.
//   - [hubnet-released] After a run, Release leaves no connection, host
//     or buffered byte reachable from the network or from a connection a
//     parked goroutine still holds.
//
// Depends on: device, dst, fault, sim
package hubnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// #region faults
// PortFlap resets a connection under a Write, at both ends: 0.1% to 1%
// of the Writes of a run that has it on. Declared as package faults
// declares the built-in ones; a test enables it with
// Options.Faults.With(hubnet.Faults...).
var PortFlap = fault.PerCall("hubnet.port-flap", fault.Chance(0.001, 0.01))

// Faults are hubnet's faults, for a test's Mix.
var Faults = []fault.Fault{PortFlap}

// #endregion faults

// MarkFlap is the marker a flap reports.
const MarkFlap = "hubnet: a port flapped"

// Bugs are planted mistakes, off by default.
type Bugs struct {
	// DeliverAcrossPartition lets a partition hold nothing.
	DeliverAcrossPartition bool
	// IgnoreFaults flaps ports whether or not the test enabled PortFlap.
	IgnoreFaults bool
}

// Network is the hub. It is a device.Network, a device.Releaser, a
// device.LatencyReporter and a sim.Describer.
type Network struct {
	env     sim.Env
	bugs    Bugs
	latency time.Duration
	hosts   map[string]*host
	conns   []*conn // one per end
	blocked map[[2]string]bool
	deaths  map[string]int // per process: how many times it died
	healed  *dst.Cond      // dials waiting for a heal or a power-on
	// ignoring is IgnoreFaults' own draws.
	ignoring *rand.Rand

	// Flaps counts the ports hubnet flapped (for tests).
	Flaps int
}

// #region lifecycle

// New returns a hub with no host attached. The latency of the run is
// drawn here, from a configuration stream of the hub's own.
func New(env sim.Env, bugs Bugs) *Network {
	return &Network{env: env, bugs: bugs, hosts: map[string]*host{}, blocked: map[[2]string]bool{}, deaths: map[string]int{},
		healed: newCond(), ignoring: env.Rand("ignore-faults"),
		latency: 100*time.Microsecond + time.Duration(env.ConfigRand("latency").Int64N(int64(2*time.Millisecond)))}
}

// Attach is device.Network's: the host's attachment, a device.HostNet.
// It is a component of the host like its disk, and hears what a disk
// hears: the host's power losses and its processes' deaths.
func (n *Network) Attach(h sim.Host) device.HostNet {
	x := &host{n: n, h: h, name: h.Name(), listeners: map[int]*listener{}, nextPort: 30000}
	n.hosts[x.name] = x
	return x
}

// Crash is sim.Crasher's: the host lost power. Its sockets say nothing
// more (each end remembers the boot it was made in, so nothing here
// needs to find them), its listeners are gone, and what a partition held
// of its writes is dropped.
func (h *host) Crash() {
	n := h.n
	for _, c := range n.conns {
		if c.h == h && n.cut(h.name, c.peer.h.name) {
			c.peer.flight = nil
		}
	}
	h.listeners = map[int]*listener{}
	n.forget()
}

// Pause and Resume are sim.Pauser's, which is optional: the whole host
// froze (a stopped virtual machine), and runs again. While it is frozen
// the hub reads sim.Host's Paused where something reaches the host (a
// dial, a segment); only the resume needs an event, to deliver what
// waited.
func (h *host) Pause() {}

func (h *host) Resume() {
	for _, c := range h.n.conns {
		if c.h == h {
			c.pump()
		}
	}
}

// ProcessGone is sim.ProcessWatcher's: a process of the host died and
// the host didn't. Its sockets close as a kernel closes them.
func (h *host) ProcessGone(p string) {
	n := h.n
	// Listeners first: what they hadn't accepted is reset, not ended.
	for _, port := range slices.Sorted(maps.Keys(h.listeners)) {
		if l := h.listeners[port]; l.owner == p {
			l.close()
		}
	}
	for _, c := range n.conns {
		if c.owner == p && c.live() && !c.closed {
			c.close()
		}
	}
	n.deaths[p]++ // from here its sockets are a dead process's
	n.forget()
}

// Block and Heal are device.Network's: a partition, one way at a time.
func (n *Network) Block(from, to string) { n.blocked[[2]string{from, to}] = true }

func (n *Network) Heal() {
	n.blocked = map[[2]string]bool{}
	for _, c := range n.conns {
		c.pump()
	}
	n.healed.Broadcast()
}

// StopFaults is device.Network's: the fault phase is over. PortFlap is a
// per-call fault, which the runner stops itself (Happens says no).
func (n *Network) StopFaults() {}

// Release is device.Releaser's: the run is over. Everything a goroutine
// the run left parked could still reach through a connection or a
// listener is emptied, and the hub's tables dropped.
func (n *Network) Release() {
	for _, c := range n.conns {
		c.in, c.flight, c.peer, c.h = nil, nil, nil, nil
	}
	for _, h := range n.hosts {
		for _, l := range h.listeners {
			l.queue = nil
		}
		h.listeners = nil
	}
	n.hosts, n.conns, n.blocked, n.deaths = nil, nil, nil, nil
}

// #endregion lifecycle

// Held is how many hosts and connection ends the hub still holds (for
// tests: none after Release).
func (n *Network) Held() int { return len(n.hosts) + len(n.conns) }

// Attached reports whether a host of that name is plugged into this hub.
func (n *Network) Attached(host string) bool { return n.hosts[host] != nil }

// Latency is device.LatencyReporter's: the run's Settings and the checks
// that bound a delay read it.
func (n *Network) Latency() (min, mean time.Duration) { return n.latency, n.latency }

// Describe is sim.Describer's: the failure report's line for the hub.
func (n *Network) Describe() string {
	s := fmt.Sprintf("hub{latency %v", n.latency)
	if n.env.On(PortFlap) {
		s += ", ports flap"
	}
	return s + "}"
}

func (n *Network) cut(from, to string) bool {
	return !n.bugs.DeliverAcrossPartition && n.blocked[[2]string{from, to}]
}

// forget drops the connections that are over at both ends.
func (n *Network) forget() {
	n.conns = slices.DeleteFunc(n.conns, func(c *conn) bool {
		return (c.closed || !c.live()) && (c.peer.closed || !c.peer.live()) && len(c.flight) == 0 && len(c.peer.flight) == 0
	})
}

func newCond() *dst.Cond { return dst.NewCond(sim.NoLock{}) }

// host is one host's port on the hub: its dst.Net.
type host struct {
	n         *Network
	h         sim.Host
	name      string
	listeners map[int]*listener
	nextPort  int
}

// owner is the process a socket made now belongs to.
func (h *host) owner() string {
	if c := h.n.env.Caller(); c == h.name || strings.HasPrefix(c, h.name+"/") {
		return c
	}
	return h.name
}

type addr struct {
	host string
	port int
}

func (a addr) Network() string { return "tcp" }
func (a addr) String() string  { return net.JoinHostPort(a.host, strconv.Itoa(a.port)) }

func (h *host) resolve(network, address string) (addr, error) {
	if !strings.HasPrefix(network, "tcp") {
		// No datagrams, nor anything else: the caller (and the contract
		// suite) can tell with errors.Is(err, errors.ErrUnsupported).
		return addr{}, fmt.Errorf("hubnet has no %s: %w", network, errors.ErrUnsupported)
	}
	name, ps, err := net.SplitHostPort(address)
	if err != nil {
		return addr{}, err
	}
	port, err := strconv.Atoi(ps)
	if err != nil || port < 0 || port > 65535 {
		return addr{}, fmt.Errorf("invalid port %q", ps)
	}
	if name == "" || loopback(name) {
		name = h.name
	}
	return addr{name, port}, nil
}

func loopback(name string) bool {
	return name == "localhost" || name == "127.0.0.1" || name == "::1"
}

func (h *host) ListenPacket(network, address string) (net.PacketConn, error) {
	return nil, &net.OpError{Op: "listen", Net: network, Err: fmt.Errorf("hubnet has no datagrams: %w", errors.ErrUnsupported)}
}

func (h *host) Listen(network, address string) (net.Listener, error) {
	h.n.env.World().Gosched()
	opErr := func(err error) error { return &net.OpError{Op: "listen", Net: network, Err: err} }
	a, err := h.resolve(network, address)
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
	}
	if h.listeners[a.port] != nil {
		return nil, opErr(syscall.EADDRINUSE)
	}
	name, _, _ := net.SplitHostPort(address) // resolve parsed it
	l := &listener{h: h, a: a, owner: h.owner(), local: loopback(name), cond: newCond()}
	h.listeners[a.port] = l
	return l, nil
}

func (h *host) Dial(network, address string) (net.Conn, error) {
	return h.DialContext(context.Background(), network, address)
}

// dialTimeout is how long a dial waits for a host that doesn't answer.
const dialTimeout = 30 * time.Second

func (h *host) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	n, w := h.n, h.h.World()
	n.env.World().Gosched()
	opErr := func(err error) error { return &net.OpError{Op: "dial", Net: network, Err: err} }
	to, err := h.resolve(network, address)
	if err != nil {
		return nil, opErr(err)
	}
	th := n.hosts[to.host]
	if th == nil {
		return nil, opErr(&net.DNSError{Err: "no such host", Name: to.host, IsNotFound: true})
	}
	// The SYN gets through when the link is open both ways and the host
	// has power and isn't frozen; until then the dial waits, looking again at each heal
	// and every 100ms (a power-on tells nobody).
	stop := dst.AfterDone(ctx, n.healed.Broadcast)
	defer stop()
	giveUp := w.Now().Add(dialTimeout)
	for n.cut(h.name, to.host) || n.cut(to.host, h.name) || !th.h.Up() || th.h.Paused() {
		if err := ctx.Err(); err != nil {
			return nil, opErr(err)
		}
		if w.Until(giveUp) <= 0 {
			return nil, opErr(syscall.ETIMEDOUT)
		}
		n.healed.WaitAsFor("dial "+to.String(), min(100*time.Millisecond, w.Until(giveUp)))
	}
	w.Sleep(n.latency) // the handshake
	if err := ctx.Err(); err != nil {
		return nil, opErr(err)
	}
	l := th.listeners[to.port]
	if l == nil || l.local && th != h || !th.h.Up() {
		return nil, opErr(syscall.ECONNREFUSED)
	}
	h.nextPort++
	a := &conn{n: n, h: h, boot: h.h.Boots(), owner: h.owner(), local: addr{h.name, h.nextPort}, remote: to, cond: newCond()}
	b := &conn{n: n, h: th, boot: th.h.Boots(), owner: l.owner, local: to, remote: a.local, cond: newCond()}
	a.born, b.born = n.deaths[a.owner], n.deaths[b.owner]
	a.peer, b.peer = b, a
	n.conns = append(n.conns, a, b)
	l.queue = append(l.queue, b)
	l.cond.Broadcast()
	return a, nil
}

type listener struct {
	h      *host
	a      addr
	owner  string
	queue  []*conn
	closed bool
	local  bool // bound to loopback
	cond   *dst.Cond
}

func (l *listener) Addr() net.Addr { return l.a }

func (l *listener) Accept() (net.Conn, error) {
	l.h.n.env.World().Gosched()
	for {
		if l.closed {
			return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: l.a, Err: net.ErrClosed}
		}
		if len(l.queue) > 0 {
			c := l.queue[0]
			l.queue = l.queue[1:]
			return c, nil
		}
		l.cond.WaitAs("accept on " + l.a.String())
	}
}

func (l *listener) Close() error {
	if l.closed {
		return &net.OpError{Op: "close", Net: "tcp", Addr: l.a, Err: net.ErrClosed}
	}
	l.close()
	return nil
}

// close frees the port; connections nobody accepted are reset.
func (l *listener) close() {
	l.closed = true
	if l.h.listeners[l.a.port] == l {
		delete(l.h.listeners, l.a.port)
	}
	for _, c := range l.queue {
		c.closed, c.in = true, nil
		c.send(segment{rst: true})
	}
	l.queue = nil
	l.cond.Broadcast()
}

// segment is what one Write, or a close, puts on the wire.
type segment struct {
	data []byte
	fin  bool
	rst  bool          // the peer's kernel gave the connection up
	due  time.Duration // true time it arrives, if nothing holds it
}

// conn is one end of a connection.
type conn struct {
	n             *Network
	h             *host
	boot          int    // the host's boot that made it
	owner         string // the process that owns it
	born          int    // that process's deaths when it was made
	local, remote addr
	peer          *conn
	flight        []segment // on their way to this end, in order
	in            []byte    // arrived, not yet read
	eof           bool      // the peer's FIN arrived
	err           error     // reset
	closed        bool
	wshut, rshut  bool // CloseWrite, CloseRead
	rdl, wdl      time.Time
	cond          *dst.Cond
}

// live reports whether the end's kernel still holds it: its host has
// power and hasn't lost it since, and its process hasn't died.
func (c *conn) live() bool {
	return c.h != nil && c.h.h.Up() && c.h.h.Boots() == c.boot && c.n.deaths[c.owner] == c.born
}

func (c *conn) opErr(op string, err error) error {
	return &net.OpError{Op: op, Net: "tcp", Source: c.local, Addr: c.remote, Err: err}
}

// send puts a segment on the wire to the peer.
func (c *conn) send(s segment) {
	p := c.peer
	s.due = c.n.env.Elapsed() + c.n.latency
	p.flight = append(p.flight, s)
	c.n.env.After(c.n.latency, p.pump)
}

// pump delivers what has arrived for this end. It runs inside the
// simulation's step (Env.After), so it only changes state and wakes
// waiters.
func (c *conn) pump() {
	n := c.n
	if n.hosts == nil {
		return // released
	}
	for len(c.flight) > 0 && c.flight[0].due <= n.env.Elapsed() {
		if n.cut(c.peer.h.name, c.h.name) {
			return // held; Heal pumps again
		}
		if !c.h.h.Up() {
			c.flight = nil // nobody there: silence
			return
		}
		if c.h.h.Paused() {
			return // a frozen host takes nothing in; its Resume pumps again
		}
		s := c.flight[0]
		c.flight = c.flight[1:]
		switch {
		case c.err != nil:
		case s.rst:
			c.err = syscall.ECONNRESET // what had arrived is still read
		case !c.live() || (c.closed && !s.fin):
			// A boot or a process that is gone, or a closed end: the
			// kernel answers with a reset.
			c.flight = nil
			c.err = syscall.ECONNRESET
			c.peer.reset()
		case s.fin:
			c.eof = true
		case !c.rshut:
			c.in = append(c.in, s.data...)
		}
		c.cond.Broadcast()
	}
}

// reset breaks this end: what it hasn't read is gone, and every
// operation fails with ECONNRESET.
func (c *conn) reset() {
	if c.err == nil {
		c.err = syscall.ECONNRESET
	}
	c.in, c.flight = nil, nil
	c.cond.Broadcast()
}

// wait parks until woken or the deadline; it reports a timeout.
func (c *conn) wait(deadline time.Time, why string) bool {
	if deadline.IsZero() {
		c.cond.WaitAs(why)
		return false
	}
	w := c.h.h.World()
	if w.Until(deadline) > 0 {
		c.cond.WaitAsFor(why, w.Until(deadline))
	}
	return w.Until(deadline) <= 0
}

func (c *conn) Read(p []byte) (int, error) {
	c.n.env.World().Gosched()
	if !c.closed && len(p) > 0 && !c.rdl.IsZero() && c.h.h.World().Until(c.rdl) <= 0 {
		// A deadline already past wins over what has arrived, as Go
		// checks it before reading.
		return 0, c.opErr("read", os.ErrDeadlineExceeded)
	}
	for {
		switch {
		case c.closed:
			return 0, c.opErr("read", net.ErrClosed)
		case c.rshut:
			return 0, io.EOF
		case len(c.in) > 0:
			k := copy(p, c.in)
			c.in = c.in[k:]
			return k, nil
		case c.err != nil:
			return 0, c.opErr("read", c.err)
		case c.eof:
			return 0, io.EOF
		case len(p) == 0:
			return 0, nil
		}
		if c.wait(c.rdl, "read from "+c.remote.String()) {
			return 0, c.opErr("read", os.ErrDeadlineExceeded)
		}
	}
}

// #region inject
func (c *conn) Write(p []byte) (int, error) {
	n := c.n
	n.env.World().Gosched()
	switch {
	case c.closed:
		return 0, c.opErr("write", net.ErrClosed)
	case c.err != nil:
		return 0, c.opErr("write", c.err)
	case c.wshut:
		return 0, c.opErr("write", syscall.EPIPE)
	case !c.wdl.IsZero() && c.h.h.World().Until(c.wdl) <= 0:
		return 0, c.opErr("write", os.ErrDeadlineExceeded)
	}
	// Happens is false unless the test enabled PortFlap, this seed has it
	// on and the fault phase is running: the device never decides that.
	if n.env.Happens(PortFlap) || n.bugs.IgnoreFaults && n.ignoring.IntN(200) == 0 {
		n.Flaps++
		n.env.Mark(MarkFlap)
		n.env.Logf("hubnet: port flap resets %s -> %s", c.local, c.remote)
		c.reset()
		c.peer.reset()
		return 0, c.opErr("write", c.err)
	}
	if len(p) > 0 {
		c.send(segment{data: slices.Clone(p)})
	}
	return len(p), nil
}

// #endregion inject

func (c *conn) Close() error {
	c.n.env.World().Gosched()
	if c.closed {
		return c.opErr("close", net.ErrClosed)
	}
	c.close()
	return nil
}

// close is the kernel's close: a FIN behind what was written.
func (c *conn) close() {
	c.closed = true
	c.in = nil
	if c.err == nil && !c.wshut {
		c.send(segment{fin: true})
	}
	c.cond.Broadcast()
}

// #region helpers
// The dst helpers find these by name, as they find *net.TCPConn's:
// dst.CloseWrite(c), dst.CloseRead(c), dst.SetNoDelay(c, true). A method
// the connection doesn't have (SetLinger, the keep-alive setters) makes
// its helper return errors.ErrUnsupported.

// CloseWrite ends this end's writing: the peer reads what was written,
// then EOF, and can still write.
func (c *conn) CloseWrite() error {
	if c.closed {
		return c.opErr("close", net.ErrClosed)
	}
	if !c.wshut && c.err == nil {
		c.send(segment{fin: true})
	}
	c.wshut = true
	return nil
}

// CloseRead ends this end's reading: Reads say EOF, and what arrives is
// dropped.
func (c *conn) CloseRead() error {
	if c.closed {
		return c.opErr("close", net.ErrClosed)
	}
	c.rshut, c.in = true, nil
	c.cond.Broadcast()
	return nil
}

// SetNoDelay is accepted and changes nothing: the hub has no Nagle delay.
func (c *conn) SetNoDelay(bool) error {
	if c.closed {
		return c.opErr("set", net.ErrClosed)
	}
	return nil
}

// #endregion helpers

func (c *conn) LocalAddr() net.Addr  { return c.local }
func (c *conn) RemoteAddr() net.Addr { return c.remote }

func (c *conn) SetDeadline(t time.Time) error {
	c.rdl, c.wdl = t, t
	c.cond.Broadcast()
	return nil
}

func (c *conn) SetReadDeadline(t time.Time) error {
	c.rdl = t
	c.cond.Broadcast()
	return nil
}

func (c *conn) SetWriteDeadline(t time.Time) error {
	c.wdl = t
	return nil
}

var (
	_ device.Network         = (*Network)(nil)
	_ device.Releaser        = (*Network)(nil)
	_ device.LatencyReporter = (*Network)(nil)
	_ sim.Describer          = (*Network)(nil)
	_ net.Conn               = (*conn)(nil)
)
