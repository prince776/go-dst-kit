// Package links names what woke a goroutine whose call into the World's
// network or disk returned after it had waited: the other side's Write,
// Close or Dial, a datagram's send, the end of its own disk call. The
// World layer's wrappers (dst's tracking layer, in a run that records its
// steps) call it; the log it keeps goes into the failure bundle as
// links.tsv.gz.
//
// The scheduler can only say "a callback of the network woke it": the
// delivery is the device's own code. The World layer sees the bytes. Each
// end of a stream keeps what its peer wrote and nobody has read yet (the
// mirror); a Read that returned after a wake is compared with the head of
// it, and the Writes the bytes came from are the cause. A device that
// changes a stream's bytes, or whose addresses don't pair, gets
// "unknown" or "probably", never a wrong "certain".
//
// Verified:
//   - [links-name-the-write] A read woken during its call is linked to
//     the Write that wrote its first byte, on any network whose
//     connections pair by their addresses: the oracle's records, written
//     by every writer and read back, agree with every "certain" link.
//   - [links-never-guess] A link is "certain" only when the connection
//     paired by its addresses and every byte the read returned equals
//     what was written there; otherwise it is "probably" or "unknown",
//     with the reason.
//   - [links-port-reuse] A connection that reuses an earlier one's
//     addresses links to its own writes, and a late drain of the dead
//     one still links to the dead one's. An accept links to a dial that
//     began before it returned, never a later one. When identity is
//     ambiguous (a device that reuses a local address for a second
//     connection before the first was accepted) its accepts, reads, EOFs
//     and resets are "probably" with the reason, never "certain"; and a
//     link naming a write of an end that the accepts paired with another
//     connection (a third dial from the address, accepted between) is
//     "unknown": equal bytes never prove a pairing.
//   - [links-eof-reset] A read that ended in EOF is linked to the first
//     Close or CloseWrite of the peer's end, a read that ended in a reset
//     to the peer's call that failed first (with the call fault that fired
//     in it, when one did), a deadline to the call that set it.
//   - [links-own-io] A disk call whose task was woken during it is linked
//     to its own end ("the end of its own Sync of data/wal, began at step
//     S, took X"), on any disk, a user's included: nobody else wakes a
//     file call.
//   - [links-datagrams] A datagram receive is linked by its sender's
//     address, its size and its payload's hash: certain when exactly one
//     send matches (a second delivery of it is recognised), "probably"
//     when the sender sent identical ones.
//   - [links-opaque-wake] A read woken inside a WriteTo fast path (io.Copy
//     from a connection whose device implements WriteTo) gets a row: the
//     peer's Close, "probably", when the call ended at the EOF; else
//     "unknown", saying it was a fast path; never "certain", never none.
//   - [links-bounded] The datagram index stays bounded: a million unique
//     datagrams, each sent and received, leave at most SendCap sends
//     indexed (and as many hashes), and the log's heap doesn't grow with
//     their count.
//
// Depends on: internal/bundle
package links

import (
	"bytes"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// Made counts the logs made in this process: a run that records no steps
// makes none ([links-zero-cost]).
var Made atomic.Int64

// Caps: bytes held in mirrors, datagram sends indexed, and how long a
// send is kept (simulated ns). Variables so a test can lower them.
var (
	MirrorCap  int64 = 64 << 20
	SendCap          = 200_000
	SendMaxAge int64 = 600e9
)

// Tok is the state a call took at its entry.
type Tok struct {
	Entry uint64 // the step the call began in
	Now   int64  // simulated ns
}

// Wake is what the scheduler recorded of the task when the call returned:
// Woken is true when it was woken during the call (not before its entry).
type Wake struct {
	Woken bool
	Step  uint64
}

type call struct {
	step uint64
	task string
}

// Write is a Write call the log holds, from its entry.
type Write struct {
	off, n int64
	call
}

// dir is one direction of a stream, "L>R" by the writer's two addresses.
type dir struct {
	key            string
	mirror         []byte // written, not yet read
	writes         []*Write
	written, read  int64
	inflight       int
	wbound, rbound bool
	writer         *End
	diverged       bool // a read's bytes differed from the mirror's head
	uncertain      bool // two writes were under way at once
	opaque         bool // bytes not compared (ReadFrom/WriteTo, or the cap)
	// ambiguous: another end took this direction's key while it was bound
	// on one side only (two connections with one 4-tuple, made before
	// either was accepted): which end its peer is can't be told by
	// address ([links-port-reuse]).
	ambiguous bool
	closed    *call
}

// whyAmbiguous is the reason of a link on an ambiguous direction.
const whyAmbiguous = "two connections with these addresses were made before either was accepted (a device that reuses local addresses): which one is the peer can't be told by address"

// End is one end of a connection.
type End struct {
	l             *Log
	local, remote string
	out, in       *dir
	datagram      bool
	rdl, wdl      *call
	failed        *call
	// ambiguous: its connection's dial overlapped another from the same
	// address, unaccepted (found when the log is read): its peer was
	// paired by address alone.
	ambiguous bool
	// peer: the end its accept or dial was resolved to when the log was
	// read (nil until then, and for an end whose accept found no dial).
	peer *End
}

type send struct {
	from, to string
	call
	n    int
	got  int
	t    int64
	h    uint64 // its payload's hash: its key in Log.sends
	dead bool
}

type open struct {
	call
	what string
	// A dial's: used, an accept took it; shared, another dial from its
	// address was under way, unaccepted, beside it; end, its connection's
	// end.
	used, shared bool
	end          *End
}

// pendingAccept is an accept, resolved to its dial when the log is read:
// its row (-1 for an accept that didn't wait: it has no link, but it took
// a dial), the dialer's address, and the step it returned in.
type pendingAccept struct {
	row    int
	remote string
	ret    uint64
	end    *End
}

// Log is a run's link log.
type Log struct {
	mu      sync.Mutex
	steps   func() uint64
	now     func() int64
	rows    []bundle.Link
	dirs    map[string]*dir
	held    int64
	sends   map[uint64][]*send
	order   []*send
	dials   map[string][]*open // by the dialer's local address, every dial from it
	listens map[string]*open
	pending []pendingAccept
	endRows []endRow // the certain rows that name an end's peer
	// Calls counts the hooks that ran, for the zero-cost law.
	Calls int
}

// New is a log for a run whose step counter is steps and whose simulated
// clock is now.
func New(steps func() uint64, now func() int64) *Log {
	Made.Add(1)
	return &Log{steps: steps, now: now, dirs: map[string]*dir{}, sends: map[uint64][]*send{},
		dials: map[string][]*open{}, listens: map[string]*open{}}
}

// Begin is the token of a call entering now.
func (l *Log) Begin() Tok { return Tok{Entry: l.steps(), Now: l.now()} }

func (l *Log) dir(key string, writer bool) *dir {
	d := l.dirs[key]
	// A new end finding its side already bound is a reused 4-tuple: a new
	// direction replaces the old one, which the old end still holds. (A
	// direction bound on both sides has left the map: a reuse after it is
	// a new connection, plainly.) The old one is bound on one side only,
	// so its peer hasn't come: whether that peer is the old end's or the
	// new one's can't be told, and both are ambiguous.
	if d == nil || (writer && d.wbound) || (!writer && d.rbound) {
		old := d
		d = &dir{key: key}
		if old != nil {
			old.ambiguous, d.ambiguous = true, true
		}
		l.dirs[key] = d
	}
	if writer {
		d.wbound = true
	} else {
		d.rbound = true
	}
	if d.wbound && d.rbound {
		delete(l.dirs, key) // both ends hold it now
	}
	return d
}

// NewEnd is the end of a connection with these addresses, made when its
// Dial or Accept returned. datagram is a connected UDP socket.
func (l *Log) NewEnd(local, remote string, datagram bool) *End {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := &End{l: l, local: local, remote: remote, datagram: datagram}
	if !datagram {
		e.out = l.dir(local+">"+remote, true)
		e.out.writer = e
		e.in = l.dir(remote+">"+local, false)
	}
	return e
}

func (e *End) name() string { return e.remote + " -> " + e.local }

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// WriteStart records a Write at its entry: its offset, its task and step,
// and (copied) its bytes, so a reader that gets part of them while the
// Write still waits finds them.
func (e *End) WriteStart(task string, tok Tok, p []byte) *Write {
	if e.datagram {
		return nil
	}
	l := e.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	d := e.out
	if d.inflight > 0 {
		d.uncertain = true
	}
	d.inflight++
	w := &Write{off: d.written, n: int64(len(p)), call: call{tok.Entry, task}}
	d.writes = append(d.writes, w)
	d.hold(l, p)
	return w
}

// hold appends p to the mirror, unless the cap is reached: then the
// direction's bytes are no longer compared.
func (d *dir) hold(l *Log, p []byte) {
	if d.opaque {
		return
	}
	if l.held+int64(len(p)) > MirrorCap {
		d.dropMirror(l)
		return
	}
	d.mirror = append(d.mirror, p...)
	l.held += int64(len(p))
}

func (d *dir) dropMirror(l *Log) {
	d.opaque = true
	l.held -= int64(len(d.mirror))
	d.mirror = nil
}

// WriteDone records the Write's result: n bytes were written. A
// deadline error that woke the writer is linked to its SetWriteDeadline.
func (e *End) WriteDone(task string, tok Tok, w *Write, p []byte, n int, err error, wk Wake) {
	l := e.l
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.datagram {
		if err == nil && n == len(p) {
			l.addSend(e.local, e.remote, tok, task, p, n)
		}
		e.fail(task, err)
		return
	}
	d := e.out
	d.inflight--
	if w != nil && n < len(p) {
		w.n = int64(n)
		if d.opaque {
			// nothing held
		} else if len(d.writes) > 0 && d.writes[len(d.writes)-1] == w && len(d.mirror) >= len(p)-n {
			d.mirror = d.mirror[:len(d.mirror)-(len(p)-n)]
			l.held -= int64(len(p) - n)
		} else {
			d.uncertain = true
		}
	}
	d.written = w.off + int64(n)
	if err != nil {
		e.fail(task, err)
	}
	if wk.Woken && err != nil && isTimeout(err) {
		l.row(task, wk, e.deadlineCause(e.wdl, "write deadline", err))
	}
}

// WriteOpaque records a write whose bytes the World never saw (a
// ReadFrom fast path): offsets advance, the direction's bytes are no
// longer compared.
func (e *End) WriteOpaque(task string, tok Tok, n int, err error) {
	if e.datagram {
		return
	}
	l := e.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	d := e.out
	d.dropMirror(l)
	if n > 0 {
		d.writes = append(d.writes, &Write{off: d.written, n: int64(n), call: call{tok.Entry, task}})
	}
	d.written += int64(n)
	if err != nil {
		e.fail(task, err)
	}
}

// ReadOpaque records a WriteTo fast path (io.Copy from this connection)
// that returned: n bytes read whose bytes the World never saw, and err.
// Its reads inside aren't seen one by one, so a wake during it gets a row
// that says so ([links-opaque-wake]): the peer's Close, "probably", when
// the call ended at the EOF and the peer's end was closed (the last wake
// may still have been a write's, the call reading the EOF without
// waiting); else "unknown", with the bytes it moved and why.
func (e *End) ReadOpaque(task string, tok Tok, n int, err error, wk Wake) {
	if e.datagram {
		return
	}
	l := e.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	d := e.in
	a := d.read
	d.dropMirror(l)
	d.read += int64(n)
	d.trim()
	if err != nil {
		e.fail(task, err)
	}
	if !wk.Woken {
		return
	}
	const inside = "woken inside a WriteTo fast path (io.Copy from this connection), whose reads aren't seen one by one"
	switch {
	case err == nil && d.wbound && d.closed != nil:
		c := bundle.Cause{Kind: "eof", What: e.name(), Step: d.closed.step, By: d.closed.task, Sure: "probably",
			Why: fmt.Sprintf("the call ended at the peer's EOF, %s (it moved %d bytes; a write's bytes may have been the last wake)", inside, n)}
		l.row(task, wk, c)
	case err != nil:
		l.row(task, wk, unknown(bundle.Cause{Kind: "error"}, fmt.Sprintf("the error %v after %d bytes from %s", err, n, e.name()), inside))
	default:
		l.row(task, wk, unknown(bundle.Cause{Kind: "bytes"}, fmt.Sprintf("%d bytes from %s (offsets %d-%d)", n, e.name(), a, a+int64(n)), inside))
	}
}

func (d *dir) trim() {
	for len(d.writes) > 0 && d.writes[0].off+d.writes[0].n <= d.read {
		d.writes = d.writes[1:]
	}
}

func (e *End) fail(task string, err error) {
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !isTimeout(err) {
		e.failed = &call{e.l.steps(), task}
	}
}

// Close records a Close (half: a CloseWrite) of this end.
func (e *End) Close(task string, half bool) {
	l := e.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	if e.out != nil && e.out.closed == nil {
		e.out.closed = &call{l.steps(), task}
	}
}

// SetDeadline records a deadline call.
func (e *End) SetDeadline(task string, read, write bool) {
	l := e.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	c := &call{l.steps(), task}
	if read {
		e.rdl = c
	}
	if write {
		e.wdl = c
	}
}

func (e *End) deadlineCause(c *call, what string, err error) bundle.Cause {
	if c == nil {
		return bundle.Cause{Kind: "deadline", What: what, Sure: "unknown", Why: "no call to set the deadline was seen: " + err.Error()}
	}
	return bundle.Cause{Kind: "deadline", Step: c.step, By: c.task, What: what, Sure: "certain"}
}

// row records a link for the call that just returned.
func (l *Log) row(task string, wk Wake, c bundle.Cause) {
	l.rows = append(l.rows, bundle.Link{Task: task, Ret: l.steps(), Wake: wk.Step, Cause: c})
}

// row records a link that names e's peer (bytes, EOF, reset): if e turns
// out to be one of connections whose dials overlapped, its peer was paired
// by address alone, and Rows makes the link "probably".
func (e *End) row(task string, wk Wake, c bundle.Cause) {
	l := e.l
	l.row(task, wk, c)
	if c.Sure == "certain" || (c.Sure == "probably" && e.in != nil && (c.Kind == "bytes" || c.Kind == "eof" || c.Kind == "reset")) {
		l.endRows = append(l.endRows, endRow{len(l.rows) - 1, e, e.in.writer})
	}
}

// endRow is a row that names an end's peer.
type endRow struct {
	row int
	e   *End
	w   *End // the end that wrote the direction e read (nil when unbound)
}

// ReadDone records a Read's result and, if the task was woken during the
// call, links it.
func (e *End) ReadDone(task string, tok Tok, p []byte, n int, err error, wk Wake) {
	l := e.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	if e.datagram {
		if n > 0 && wk.Woken {
			l.recv(task, wk, e.remote, e.local, p[:n])
		}
		return
	}
	d := e.in
	a := d.read
	var from []*Write
	for _, w := range d.writes {
		if w.off < a+int64(n) && w.off+w.n > a {
			from = append(from, w)
		}
	}
	verified := n == 0
	if n > 0 {
		verified = d.wbound && !d.diverged && !d.opaque && len(d.mirror) >= n && bytes.Equal(d.mirror[:n], p[:n])
		if d.wbound && !d.diverged && !d.opaque && !verified {
			d.diverged = true
		}
		if len(d.mirror) >= n {
			d.mirror = d.mirror[n:]
			l.held -= int64(n)
		} else {
			l.held -= int64(len(d.mirror))
			d.mirror = nil
		}
		if len(d.mirror) == 0 {
			d.mirror = nil
		}
		d.read += int64(n)
		d.trim()
	}
	if err != nil {
		e.fail(task, err)
	}
	if !wk.Woken {
		return
	}
	switch {
	case n > 0:
		c := bundle.Cause{Kind: "bytes", What: e.name(), Bytes: []int64{a, a + int64(n)}}
		if len(from) > 0 {
			c.Step, c.By, c.More = from[0].step, from[0].task, len(from)-1
		}
		switch {
		case !d.wbound:
			c = unknown(c, fmt.Sprintf("%d bytes from %s", n, e.name()), fmt.Sprintf("its network's addresses don't pair up: no connection writes %s", d.key))
		case d.diverged:
			c = unknown(c, fmt.Sprintf("%d bytes from %s", n, e.name()), "the bytes differ from what was written (a device that changes a stream?)")
		case len(from) == 0:
			c = unknown(c, fmt.Sprintf("%d bytes from %s", n, e.name()), "no write is recorded for these bytes")
		case d.ambiguous:
			c.Sure, c.Why = "probably", whyAmbiguous
		case d.opaque:
			c.Sure, c.Why = "probably", "the bytes weren't compared: a ReadFrom or WriteTo fast path, or the mirror's cap"
		case d.uncertain:
			c.Sure, c.Why = "probably", "two writes were under way at once, so their order is the order they began"
		default:
			c.Sure = "certain"
		}
		e.row(task, wk, c)
	case err != nil && errors.Is(err, io.EOF):
		c := bundle.Cause{Kind: "eof", What: e.name()}
		switch {
		case !d.wbound:
			c = unknown(c, "EOF on "+e.name(), "its network's addresses don't pair up")
		case d.closed != nil:
			c.Step, c.By, c.Sure = d.closed.step, d.closed.task, "certain"
			if d.ambiguous {
				c.Sure, c.Why = "probably", whyAmbiguous
			}
		default:
			c = unknown(c, "EOF on "+e.name(), "no Close of the peer's end was seen (its process may have ended, or the addresses don't pair)")
		}
		e.row(task, wk, c)
	case err != nil && isTimeout(err):
		l.row(task, wk, e.deadlineCause(e.rdl, "read deadline", err))
	case err != nil && !errors.Is(err, net.ErrClosed):
		c := bundle.Cause{Kind: "reset", What: e.name()}
		peer := d.writer
		switch {
		case !strings.Contains(strings.ToLower(err.Error()), "reset"):
			c.Kind = "error"
			c = unknown(c, "the error "+err.Error()+" on "+e.name(), "not an EOF, a reset or a deadline")
		case peer != nil && peer.failed != nil:
			c.Step, c.Sure = peer.failed.step, "certain"
			c.By = peer.failed.task
			if d.ambiguous {
				c.Sure, c.Why = "probably", whyAmbiguous
			}
		default:
			c = unknown(c, "a reset of "+e.name(), "the peer has no failing call (a heal, a restart of its host)")
		}
		e.row(task, wk, c)
	}
}

func unknown(c bundle.Cause, what, why string) bundle.Cause {
	c.Step, c.By, c.More, c.Bytes = 0, "", 0, nil
	c.What, c.Sure, c.Why = what, "unknown", why
	return c
}

// Packet is a listening packet connection's side of the log.
type Packet struct {
	l     *Log
	local string
}

// NewPacket is a packet connection listening at local.
func (l *Log) NewPacket(local string) *Packet { return &Packet{l: l, local: local} }

func hash(p []byte) uint64 {
	h := fnv.New64a()
	h.Write(p)
	return h.Sum64()
}

// WriteTo records a datagram sent to addr (n bytes, no error).
func (pc *Packet) WriteTo(task string, tok Tok, p []byte, to string, n int, err error) {
	if err != nil || n != len(p) {
		return
	}
	l := pc.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	l.addSend(pc.local, to, tok, task, p, n)
}

// addSend indexes a datagram's send. The index holds at most SendCap
// sends, none older than SendMaxAge: an aged send leaves both the order
// and its hash's list, and a hash with none left leaves the map, so a run
// of unique datagrams (sequence-numbered ones) holds a bounded index
// ([links-bounded]).
func (l *Log) addSend(from, to string, tok Tok, task string, p []byte, n int) {
	for len(l.order) > 0 && (len(l.order) > SendCap || tok.Now-l.order[0].t > SendMaxAge) {
		old := l.order[0]
		old.dead = true
		l.order[0] = nil
		l.order = l.order[1:]
		l.forget(old)
	}
	h := hash(p[:n])
	s := &send{from: from, to: to, call: call{tok.Entry, task}, n: n, t: tok.Now, h: h}
	l.sends[h] = append(l.sends[h], s)
	l.order = append(l.order, s)
}

// forget takes an aged send out of its hash's list.
func (l *Log) forget(s *send) {
	list := l.sends[s.h]
	for i, x := range list {
		if x == s {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(l.sends, s.h)
		return
	}
	l.sends[s.h] = list
}

// ReadFrom records a datagram read: n bytes from addr, linked when the
// task was woken during the call.
func (pc *Packet) ReadFrom(task string, tok Tok, p []byte, n int, from string, err error, wk Wake) {
	l := pc.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	if err != nil || !wk.Woken {
		return
	}
	l.recv(task, wk, from, pc.local, p[:n])
}

func (l *Log) recv(task string, wk Wake, from, at string, p []byte) {
	h := hash(p)
	live := l.sends[h][:0:0]
	for _, s := range l.sends[h] {
		if !s.dead {
			live = append(live, s)
		}
	}
	if len(live) == 0 {
		delete(l.sends, h) // no entry for a payload nobody sent
	} else {
		l.sends[h] = append(l.sends[h][:0], live...)
	}
	var cands, fresh []*send
	for _, s := range live {
		if s.from == from && s.n == len(p) {
			cands = append(cands, s)
			if s.got == 0 {
				fresh = append(fresh, s)
			}
		}
	}
	c := bundle.Cause{Kind: "datagram", What: fmt.Sprintf("from %s (%d bytes)", from, len(p))}
	var pick *send
	switch {
	case len(cands) == 0:
		c = unknown(c, fmt.Sprintf("a datagram from %s (%d bytes)", from, len(p)), "no send from that address with that payload was seen")
	case len(cands) == 1 && len(fresh) == 1:
		pick, c.Sure = fresh[0], "certain"
	case len(cands) == 1: // its one send was received already: a second delivery
		pick, c.Sure, c.Why = cands[0], "certain", "a second delivery of it"
	default:
		// Identical datagrams from one sender: which of them this is can't
		// be told from the bytes (a dropped one stays unreceived, a
		// duplicate of an old one may arrive after a newer is sent).
		var at []string
		for _, s := range cands {
			at = append(at, fmt.Sprint(s.step))
		}
		pick = cands[len(cands)-1]
		if len(fresh) > 0 {
			pick = fresh[0]
		}
		c.Sure = "probably"
		c.Why = fmt.Sprintf("one of %d identical datagrams from %s, sent at steps %s", len(cands), from, strings.Join(at, ", "))
	}
	if pick != nil {
		pick.got++
		c.Step, c.By = pick.step, pick.task
	}
	l.row(task, wk, c)
}

// Listen records a listener opened at address by host's process.
func (l *Log) Listen(host, address, task string) *Listener {
	l.mu.Lock()
	defer l.mu.Unlock()
	o := &open{call: call{l.steps(), task}, what: "the listener on " + norm(host, address)}
	l.listens[norm(host, address)] = o
	return &Listener{l: l, o: o}
}

// Listener is a listener's side of the log.
type Listener struct {
	l *Log
	o *open
}

func norm(host, address string) string {
	for _, pre := range []string{"0.0.0.0", "[::]", "::", ""} {
		if address == pre+":"+portOf(address) && (pre != "" || strings.HasPrefix(address, ":")) {
			return host + ":" + portOf(address)
		}
	}
	return address
}

func portOf(a string) string {
	if i := strings.LastIndex(a, ":"); i >= 0 {
		return a[i+1:]
	}
	return a
}

// DialDone records a Dial that returned the connection e to address; if
// the task was woken during it, the listener that answered is its cause.
func (l *Log) DialDone(task string, tok Tok, address string, e *End, wk Wake) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	l.dials[e.local] = append(l.dials[e.local], &open{call: call{tok.Entry, task}, end: e})
	if !wk.Woken {
		return
	}
	c := bundle.Cause{Kind: "dial"}
	if o := l.listens[address]; o != nil {
		c.Step, c.By, c.What, c.Sure = o.step, o.task, o.what, "certain"
	} else {
		c = unknown(c, "a dial to "+address, "no listener on that address was opened through the World's Listen")
	}
	l.row(task, wk, c)
}

// AcceptDone records an Accept that returned the connection e; if the
// task was woken during it, the dial is its cause (found when the log is
// read, for the dialer's Dial may return later). Every accept takes a
// dial, so each is kept, woken or not.
func (ln *Listener) AcceptDone(task string, tok Tok, e *End, wk Wake) {
	l := ln.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	row := -1
	if wk.Woken {
		l.row(task, wk, bundle.Cause{Kind: "accept", What: e.remote})
		row = len(l.rows) - 1
	}
	l.pending = append(l.pending, pendingAccept{row, e.remote, l.steps(), e})
}

// acceptedDial is the dial accept p took: of the dials from its address
// not taken yet, those that began by the step it returned in; the
// earliest of them (a listener's queue is first in, first out). sure is
// "certain" when it was the only one and never shared its address with
// another unaccepted dial, else "probably" with why
// ([links-port-reuse]).
func (l *Log) acceptedDial(p pendingAccept) (d *open, sure, why string) {
	var cands []*open
	for _, o := range l.dials[p.remote] {
		if !o.used && o.step <= p.ret {
			cands = append(cands, o)
		}
	}
	if len(cands) == 0 {
		return nil, "", ""
	}
	d = cands[0]
	for _, o := range cands {
		if o.step < d.step {
			d = o
		}
		if len(cands) > 1 {
			o.shared = true
			o.end.ambiguous = true
		}
	}
	d.used = true
	if d.shared {
		p.end.ambiguous = true
		return d, "probably", fmt.Sprintf("dials from %s overlapped (a device that reuses local addresses): the earliest unaccepted one is taken", p.remote)
	}
	return d, "certain", ""
}

// IODone records a disk call that returned after the task was woken
// during it: the cause is the end of the call itself.
func (l *Log) IODone(task, op, path string, tok Tok, wk Wake) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Calls++
	if !wk.Woken {
		return
	}
	l.row(task, wk, bundle.Cause{Kind: "io", Step: tok.Entry, By: task, What: op + " of " + path, Took: l.now() - tok.Now, Sure: "certain"})
}

// Rows is the log: its links in the order their calls returned, with the
// accepts resolved to their dials.
func (l *Log) Rows() []bundle.Link {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.pending {
		d, sure, why := l.acceptedDial(p)
		if d != nil {
			p.end.peer, d.end.peer = d.end, p.end
		}
		if p.row < 0 {
			continue // took its dial, links nothing
		}
		r := &l.rows[p.row]
		if d != nil {
			r.Step, r.By, r.Sure, r.Why = d.step, d.task, sure, why
			r.What = p.remote
		} else {
			r.Cause = unknown(r.Cause, "an accept from "+p.remote, "no dial from that address was seen (its network's addresses don't pair up)")
		}
	}
	l.pending = nil
	// An end whose connection's dial overlapped another from its address
	// was paired with its peer by address alone ([links-port-reuse]).
	for _, er := range l.endRows {
		r := &l.rows[er.row]
		// A row that names a write of an end the accepts resolved to
		// another connection than the reader's names a write that can't
		// be the cause.
		if w := er.w; w != nil && (er.e.peer != nil && er.e.peer != w || w.peer != nil && w.peer != er.e) && r.Sure != "unknown" {
			r.Cause = unknown(r.Cause, r.What, "the end that wrote these bytes was paired with another connection's end: two connections shared these addresses (a device that reuses local addresses)")
			continue
		}
		if er.e.ambiguous && r.Sure == "certain" {
			r.Sure, r.Why = "probably", whyAmbiguous
		}
	}
	l.endRows = nil
	if l.rows == nil {
		return []bundle.Link{}
	}
	return l.rows
}
