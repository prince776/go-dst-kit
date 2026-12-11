package simnet

// conn.go: the connection (segment, pipe, endpoint), delivery,
// Read, Write, Close, half-close and deadlines. The package's model and
// laws are simnet.go's doc.

import (
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"
	"weak"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// ---- connections ----

type segment struct {
	data []byte
	fin  bool
	rst  bool
	due  time.Duration
	sent time.Duration // when it was first transmitted (the retransmission timeout counts from it)
}

// pipe is one direction of a connection.
type pipe struct {
	n        *Network
	from, to *endpoint
	segs     []segment
	lastDue  time.Duration
	armed    bool
	rto      time.Duration // the retransmission timeout while losses repeat (lossy links)
	unread   int           // bytes written and not yet read (Options.Window bounds it)
	void     bool          // a segment went to a powered-off host: sent, never to be acknowledged
	unacked  bool          // a segment arrived whose ACK couldn't come back (the way back is cut): retransmitted until one does
	lost     time.Duration // when the oldest segment of void or unacked was first transmitted
	stalled  bool          // the head segment reached a cut or a frozen host: only a retransmission delivers it now
	waiting  int           // Writes blocked on a full window
}

type endpoint struct {
	n           *Network
	h           *host
	w           *dst.Cond // Read's and Write's
	writing     bool      // a Write holds the connection ([writes-whole])
	writers     *dst.Cond // Writes waiting for it
	inc         int       // the host's boot that owns this end
	owner       string    // the process that owns it
	born        int       // its owner's deaths when it was made
	local, rem  addr
	peer        *endpoint
	out         *pipe
	buf         []byte
	eof         bool
	err         error // the connection is over: reset, or timed out
	told        bool  // err was reported: later Reads say EOF, later Writes EPIPE ([error-once])
	closed      bool
	linger0     bool // SetLinger(0): Close resets ([socket-options])
	ka          keepAlive
	heard       time.Duration // when this end last received anything: data, a FIN, the ACK of what it sent
	kaArmed     bool          // a probe is due (a timer is pending)
	kaSent      int           // probes sent and unanswered
	rtArmed     bool          // a retransmission is due (a timer is pending)
	wshut       bool          // CloseWrite: the FIN is sent, Writes fail ([half-close])
	rshut       bool          // CloseRead: Reads say EOF, what arrives is dropped
	rdl, wdl    time.Time
	deadlineGen int
}

//go:norace
func newConn(n *Network, ha *host, aa addr, oa string, hb *host, ab addr, ob string) (*endpoint, *endpoint) {
	a := &endpoint{n: n, h: ha, w: newCond(), inc: ha.m.Boots(), owner: oa, local: aa, rem: ab}
	b := &endpoint{n: n, h: hb, w: newCond(), inc: hb.m.Boots(), owner: ob, local: ab, rem: aa}
	a.born, b.born = n.deaths[oa], n.deaths[ob]
	a.ka, b.ka = defaultKeepAlive, defaultKeepAlive
	a.heard, b.heard = n.env.Elapsed(), n.env.Elapsed()
	a.peer, b.peer = b, a
	a.out = &pipe{n: n, from: a, to: b}
	b.out = &pipe{n: n, from: b, to: a}
	if len(n.pipes) >= n.pruneAt {
		n.prune()
		n.pruneAt = max(64, 2*len(n.pipes))
	}
	n.pipes = append(n.pipes, a.out, b.out)
	return a, b
}

// prune forgets the connections that are over: reset at an end, or
// closed at both, with nothing in flight either way. Heal and Unblock
// skip exactly those before drawing, so forgetting them changes no draw;
// nothing else of them is reachable ([conns-forgotten]).
//
//go:norace
func (n *Network) prune() {
	k := 0
	for _, w := range n.pruned {
		if w.Value() != nil {
			n.pruned[k] = w
			k++
		}
	}
	clear(n.pruned[k:])
	n.pruned = n.pruned[:k]
	k = 0
	for _, p := range n.pipes {
		a, b := p.from, p.to
		over := (a.err != nil || b.err != nil || a.closed && b.closed) && len(a.out.segs) == 0 && len(b.out.segs) == 0
		if over {
			n.pruned = append(n.pruned, weak.Make(p))
			continue
		}
		n.pipes[k] = p
		k++
	}
	clear(n.pipes[k:])
	n.pipes = n.pipes[:k]
}

// Release empties the network once the run's Result is complete
// (device.Releaser): every
// connection it can reach (live, pruned but still held, queued at a
// listener, being dialed) loses its unread and in-flight data, every UDP
// socket its datagrams, and the network its tables. A goroutine the run
// left parked may hold a connection in its frame; it keeps a shell.
// Nothing uses the network again ([released-runs-hollow]).
func (n *Network) Release() {
	hollow := func(e *endpoint) {
		if e == nil || e.peer == nil {
			return // nil, or hollowed already
		}
		for _, x := range []*endpoint{e, e.peer} {
			x.out.segs, x.out.n, x.out.from, x.out.to = nil, nil, nil, nil
			x.buf, x.err, x.n, x.h, x.out = nil, nil, nil, nil, nil
		}
		e.peer.peer, e.peer = nil, nil
	}
	for _, p := range n.pipes {
		hollow(p.from)
	}
	for _, w := range n.pruned {
		if p := w.Value(); p != nil {
			hollow(p.from)
		}
	}
	for _, d := range n.dials {
		hollow(d.conn)
		hollow(d.a)
	}
	for _, h := range n.hosts {
		for _, l := range h.listeners {
			for _, e := range l.queue {
				hollow(e)
			}
			l.queue = nil
		}
		for _, pc := range h.packets {
			pc.buf = nil
		}
		h.listeners, h.packets = nil, nil
	}
	n.hosts, n.pipes, n.pruned, n.dials, n.links, n.deaths, n.blocked = nil, nil, nil, nil, nil, nil, nil
}

//go:norace
func (p *pipe) push(seg segment) {
	n := p.n
	d := n.latency()
	{
		l := n.link(p.from.h.name, p.to.h.name)
		if l.extra > 0 {
			d += l.extra
		}
		if l.loss > 0 && !n.calm && n.rng.Float64() < l.loss {
			// Lost, and retransmitted after a timeout that doubles while
			// losses repeat: the stream waits, in order.
			p.rto = min(max(200*time.Millisecond, 2*p.rto), 3200*time.Millisecond)
			d += p.rto
			n.note("link lost a segment")
		} else {
			p.rto = 0
		}
	}
	seg.sent = n.env.Elapsed()
	seg.due = max(seg.sent+d, p.lastDue)
	p.lastDue = seg.due
	p.segs = append(p.segs, seg)
	p.pump()
	p.from.armRetransmit()
}

// go:norace (here and on the pipe's and an endpoint's other hot paths):
// the device's state is touched by the simulation's loop (its timers)
// and by the tasks (Read, Write), which the race detector sees as
// unordered under the race spike's switch; every such race would be
// dropped as the device's (a report whose first frame is a device's),
// but each still costs a detection. Not instrumenting them loses nothing
// the filter keeps.
//
//go:norace
func (p *pipe) pump() {
	if p.armed || len(p.segs) == 0 {
		return
	}
	at := p.segs[0].due
	if p.stalled {
		// Nothing tells the sender the path is open again: what a cut or
		// a freeze stopped arrives at its next retransmission. What it
		// writes meanwhile waits behind that (after a timeout the kernel
		// sends one segment at a time).
		next, any := p.nextRetransmission()
		if !any {
			return // none is left: the sender's timer ends the connection
		}
		at = max(at, next)
	}
	p.armed = true
	p.n.at(at, p.fire)
}

// fire is the pipe's timer: the next segments are due.
//
//go:norace
func (p *pipe) fire() {
	p.armed = false
	p.deliver()
}

// nextRetransmission is when the sender next retransmits its oldest
// undelivered segment (retransmitAt, counted from its first
// transmission), if it retransmits again before giving up.
func (p *pipe) nextRetransmission() (time.Duration, bool) {
	since := p.segs[0].sent
	waited := p.n.env.Elapsed() - since
	if at := nextAfter(retransmitAt, waited, 0, true); at >= waited {
		return since + at, true
	}
	return 0, false
}

//go:norace
func (p *pipe) deliver() {
	n := p.n
	for len(p.segs) > 0 && p.segs[0].due <= n.env.Elapsed() {
		if n.cut(p.from.h.name, p.to.h.name) {
			p.stalled = true
			return // stalled; Heal pumps again
		}
		to := p.to
		if !to.h.m.Up() {
			p.owe(p.segs[0].sent)
			p.segs = nil // power loss is silence
			p.void = true
			return
		}
		if to.h.m.Paused() {
			p.stalled = true
			return // a frozen host takes nothing in and answers nothing; its Resume pumps again
		}
		p.stalled = false
		seg := p.segs[0]
		p.segs = p.segs[1:]
		// Both ends hear the other: the segment, and its ACK (if the way
		// back is open). Keep-alive counts idleness from here.
		to.heard = n.env.Elapsed()
		if !n.cut(to.h.name, p.from.h.name) {
			p.from.heard = to.heard
			p.unacked = false
		} else if !seg.rst {
			// It arrived, and the sender can't know: it goes on
			// retransmitting until an ACK comes back or it gives up.
			p.owe(seg.sent)
			p.unacked = true
		}
		to.take(seg)
	}
	p.pump()
}

// take is what the arrival of one segment does to this end, once the pipe
// has let it through: a reset aborts it; an end already over, or of a boot
// or close that forgot the connection, answers with a reset; a FIN is EOF;
// bytes land in its buffer, or, with its read side shut, are dropped and
// hold no window ([half-close]).
//
//go:norace
func (e *endpoint) take(seg segment) {
	if seg.rst {
		e.abort()
		return
	}
	if e.err != nil {
		// This end is over (reset, or timed out): its kernel has no
		// socket for the segment and answers with a reset.
		e.peer.out.segs = nil
		e.out.push(segment{rst: true})
		return
	}
	if e.h.m.Boots() != e.inc || (e.closed && !seg.fin) {
		// The host restarted, or this end was closed: it answers
		// with a reset, behind whatever it already sent.
		e.peer.out.segs = nil
		e.out.push(segment{rst: true})
		e.err = syscall.ECONNRESET
		return
	}
	switch {
	case seg.fin:
		e.eof = true
	case e.rshut:
		// Read's side is shut: the bytes are taken and dropped, so
		// they hold no window ([half-close]).
		o := e.peer.out
		if o.unread = max(o.unread-len(seg.data), 0); o.waiting > 0 {
			e.peer.w.Broadcast()
		}
	default:
		e.buf = quietAppend(e.buf, seg.data)
	}
	e.w.Broadcast()
}

// owe records that a segment first transmitted at sent stays
// unacknowledged with nothing left to deliver (it went to a powered-off
// host, or its ACK was cut off): lost keeps the oldest such.
func (p *pipe) owe(sent time.Duration) {
	if !p.void && !p.unacked {
		p.lost = sent
	}
}

// abort breaks the connection at this end, as a reset arriving does:
// what it hasn't sent is discarded; what it received stays readable,
// and then the next operation fails with ECONNRESET ([reset-keeps-received]).
func (e *endpoint) abort() {
	if e.err == nil {
		e.err = syscall.ECONNRESET
		// A reset that arrives after the peer's FIN (the kernel's
		// CLOSE_WAIT) reports nothing to a Read, which is at EOF
		// already, and EPIPE to a Write ([error-once]).
		e.told = e.eof
	}
	e.out.segs = nil
	e.w.Broadcast()
}

// reset aborts this end and tells the peer.
func (e *endpoint) reset() {
	if e.err == nil {
		e.abort()
		e.out.push(segment{rst: true})
	}
}

// report is the error an operation on a connection that is over gets,
// as the kernel reports it: the error itself once (sk_err is cleared by
// the call that returns it), and EPIPE to every Write after ([error-once];
// Read says EOF then).
func (e *endpoint) report() error {
	if e.told {
		return syscall.EPIPE
	}
	e.told = true
	return e.err
}

func (e *endpoint) opErr(op string, err error) error {
	return &net.OpError{Op: op, Net: "tcp", Source: e.local, Addr: e.rem, Err: err}
}

// wait parks until woken or the deadline passes; it reports a timeout.
func (e *endpoint) wait(deadline time.Time, why string) bool {
	if !deadline.IsZero() {
		if e.h.passed(deadline) {
			return true
		}
		e.w.WaitAsFor(why, e.h.left(deadline))
		return e.h.passed(deadline)
	}
	e.w.WaitAs(why)
	return false
}

// misused fails the run if the socket's process is dead
// ([after-kill-fails]): only a goroutine outliving it, through Go memory
// the real process couldn't share (a package variable kept across a
// restart, a socket passed to another process), could use it.
func (n *Network) misused(what string, h *host, owner string, inc, born int) {
	if h.m.Boots() != inc || n.deaths[owner] != born {
		n.env.Misuse(fmt.Sprintf("%s, a socket of %s, used after that process died (kept in memory across it?)", what, owner))
	}
}

func (e *endpoint) live(op string) {
	e.n.misused(op+" on "+e.local.String()+"->"+e.rem.String(), e.h, e.owner, e.inc, e.born)
}

//go:norace
func (e *endpoint) Read(p []byte) (int, error) {
	e.live("read")
	e.n.w.Gosched()
	if !e.closed && len(p) > 0 && !e.rdl.IsZero() && e.h.passed(e.rdl) {
		// A deadline already past wins over buffered data, as Go checks
		// it before reading ([deadline-wins]).
		return 0, e.opErr("read", os.ErrDeadlineExceeded)
	}
	for {
		switch {
		case e.closed:
			return 0, e.opErr("read", net.ErrClosed)
		case e.rshut:
			return 0, io.EOF
		case len(e.buf) > 0:
			k := quietCopy(p, e.buf)
			dst.DeviceWrote(p[:k]) // the race POC: the program's buffer, filled
			e.buf = e.buf[k:]
			if o := e.peer.out; o.unread > 0 {
				o.unread = max(o.unread-k, 0)
				if o.waiting > 0 {
					e.peer.w.Broadcast() // room in the window
				}
			}
			return k, nil
		case e.err != nil:
			if e.told {
				return 0, io.EOF
			}
			return 0, e.opErr("read", e.report())
		case e.eof:
			return 0, io.EOF
		case len(p) == 0:
			return 0, nil
		}
		if e.wait(e.rdl, "read from "+e.rem.String()) {
			return 0, e.opErr("read", os.ErrDeadlineExceeded)
		}
	}
}

//go:norace
func (e *endpoint) Write(p []byte) (int, error) {
	e.live("write")
	n := e.n
	n.w.Gosched()
	// One Write at a time, whole: a Write parked on a full window keeps
	// the connection, so another goroutine's bytes never land inside its
	// own, as Go's write lock on a net.Conn ([writes-whole]).
	for e.writing {
		if e.writers == nil {
			e.writers = newCond()
		}
		e.writers.WaitAs("write to " + e.rem.String() + " (another Write)")
	}
	e.writing = true
	defer func() {
		e.writing = false
		if e.writers != nil {
			e.writers.Signal()
		}
	}()
	written := 0
	var rto, probe time.Duration // a full window's probe timer
	for {
		switch {
		case e.closed:
			return written, e.opErr("write", net.ErrClosed)
		case e.err != nil:
			return written, e.opErr("write", e.report())
		case e.wshut:
			return written, e.opErr("write", syscall.EPIPE)
		case !e.wdl.IsZero() && e.h.passed(e.wdl):
			return written, e.opErr("write", os.ErrDeadlineExceeded)
		}
		if len(p) == 0 {
			return written, nil
		}
		o := e.out
		if room := n.opts.Window - o.unread; room <= 0 {
			if !e.windowWait(&rto, &probe) {
				return written, e.opErr("write", e.report())
			}
			continue
		}
		if n.env.Happens(faults.LinkReset()) {
			n.env.Logf("network: reset %s -> %s", e.local, e.rem)
			e.reset()
			return written, e.opErr("write", e.report())
		}
		k := min(n.opts.Window-o.unread, len(p))
		dst.DeviceReads(p[:k])                         // the race POC: the program's buffer, taken
		o.push(segment{data: quietAppend(nil, p[:k])}) // slices.Clone
		o.unread += k
		p, written = p[k:], written+k
		if len(p) == 0 {
			return written, nil
		}
	}
}

// windowWait parks a Write on a full window until the peer reads, the
// write deadline, or the next probe: a window probe, as TCP's persist
// timer sends (after 200ms, doubling up to 3.2s), which a peer that has
// rebooted since answers with a reset. It reports false if the
// connection was reset.
func (e *endpoint) windowWait(rto, probe *time.Duration) bool {
	n := e.n
	now := n.env.Elapsed()
	switch {
	case *probe == 0:
		*rto = 200 * time.Millisecond
		*probe = now + *rto
	case now >= *probe:
		if pe := e.peer; pe.h.m.Up() && !pe.h.m.Paused() && pe.h.m.Boots() != pe.inc {
			e.abort() // the probe draws the rebooted peer's reset
			return false
		}
		*rto = min(2**rto, 3200*time.Millisecond)
		*probe = now + *rto
	}
	d := *probe - now
	if !e.wdl.IsZero() {
		d = min(d, e.h.left(e.wdl))
	}
	e.out.waiting++
	e.w.WaitAsFor("write to "+e.rem.String()+" (window full)", d)
	e.out.waiting--
	return true
}

func (e *endpoint) Close() error {
	e.live("close")
	e.n.w.Gosched()
	if e.closed {
		return e.opErr("close", net.ErrClosed)
	}
	e.closed = true
	if e.linger0 && e.err == nil {
		// SO_LINGER 0: what wasn't sent is discarded and the peer gets a
		// reset, not a FIN ([socket-options]).
		e.out.segs = nil
		e.buf = nil
		e.err = syscall.ECONNRESET
		e.out.push(segment{rst: true})
	} else {
		e.shut()
	}
	e.w.Broadcast()
	return nil
}

// shut is the kernel's close of a socket (a Close, or the process's
// death): a FIN behind what was written; but with input the process
// never read, a reset instead, as Linux sends ([close-unread-resets]):
// what was written still goes first, and the reset discards what the
// peer hasn't read yet.
func (e *endpoint) shut() {
	if e.err != nil {
		return
	}
	if len(e.buf) > 0 {
		e.buf = nil
		e.err = syscall.ECONNRESET
		e.out.push(segment{rst: true})
		return
	}
	if !e.wshut { // else CloseWrite sent it
		e.out.push(segment{fin: true})
	}
}

// CloseWrite is (*net.TCPConn).CloseWrite, shutdown(SHUT_WR): the peer
// reads what was written and then EOF, and can still write; this end can
// still read, and its Writes fail with EPIPE ([half-close]).
func (e *endpoint) CloseWrite() error {
	e.live("close")
	e.n.w.Gosched()
	switch {
	case e.closed:
		return e.opErr("close", net.ErrClosed)
	case e.err != nil:
		return e.opErr("close", syscall.ENOTCONN)
	case !e.wshut:
		e.wshut = true
		e.out.push(segment{fin: true})
		e.w.Broadcast() // a Write parked on the window fails now
	}
	return nil
}

// CloseRead is (*net.TCPConn).CloseRead, shutdown(SHUT_RD): this end's
// Reads return EOF from now on, what it hadn't read is dropped, and so
// is what arrives later (the peer's Writes still succeed); it can still
// write ([half-close]).
func (e *endpoint) CloseRead() error {
	e.live("close")
	e.n.w.Gosched()
	switch {
	case e.closed:
		return e.opErr("close", net.ErrClosed)
	case e.err != nil:
		return e.opErr("close", syscall.ENOTCONN)
	}
	e.rshut = true
	e.buf = nil
	if o := e.peer.out; o.unread > 0 {
		// Queued segments still count; what was delivered is dropped.
		queued := 0
		for _, seg := range o.segs {
			queued += len(seg.data)
		}
		if o.unread = min(o.unread, queued); o.waiting > 0 {
			e.peer.w.Broadcast()
		}
	}
	e.w.Broadcast()
	return nil
}

func (e *endpoint) LocalAddr() net.Addr  { return e.local.tcp() }
func (e *endpoint) RemoteAddr() net.Addr { return e.rem.tcp() }

func (e *endpoint) SetDeadline(t time.Time) error {
	e.SetReadDeadline(t)
	return e.SetWriteDeadline(t)
}

func (e *endpoint) SetReadDeadline(t time.Time) error {
	e.rdl = t
	e.deadlineGen++
	e.w.Broadcast() // a blocked Read rechecks against the new deadline
	return nil
}

func (e *endpoint) SetWriteDeadline(t time.Time) error {
	e.wdl = t
	e.w.Broadcast() // a Write parked on a full window rechecks against it
	return nil
}

var _ net.Conn = (*endpoint)(nil)
