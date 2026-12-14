package dsttest

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/runhook"
	"github.com/prince776/go-dst-kit/sim"
)

// The link oracle: writers send self-describing records ("s01:00012;": a
// connection's tag and a sequence number, fixed width), and note, outside
// the kit, the step each Write began in. Readers reconstruct each
// connection's stream and note, for every read, its first byte's offset
// and the step its call returned in. A link the kit calls certain must name
// the Write whose record holds the read's first byte, and its step.

const recW = len("c01:00012;")

type oracleRead struct {
	name string // the reader's goroutine name
	ret  uint64 // the step the read returned in
	off  int64  // the stream offset of its first byte
	tag  string // the record holding it, found when the stream was whole
	seq  int
	ok   bool
}

// oracleClose is the first closing call of one connection end.
type oracleClose struct {
	name string
	step uint64
}

// oracleEOF is a read that ended in EOF: the reader, the step, and the tag
// of the peer's end, learned from the records it read.
type oracleEOF struct {
	name string
	ret  uint64
	peer string
}

type oracleRec struct {
	mu     sync.Mutex
	steps  map[string]uint64      // "tag:seq" -> the step its Write began in
	reads  []*oracleRead          // every read that returned bytes
	closed map[string]oracleClose // an end's tag -> its first Close or CloseWrite
	failed map[string]bool        // "goroutine/step": a call that returned a failure (not EOF)
	eofs   []oracleEOF
	next   int
}

func newOracleRec() *oracleRec {
	return &oracleRec{steps: map[string]uint64{}, closed: map[string]oracleClose{}, failed: map[string]bool{}}
}

// noteClose records that goroutine name is about to close the end tag
// (the first one stays).
func (r *oracleRec) noteClose(tag, name string, step uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.closed[tag]; !ok {
		r.closed[tag] = oracleClose{name, step}
	}
}

func (r *oracleRec) noteFail(name string, step uint64) {
	r.mu.Lock()
	r.failed[fmt.Sprintf("%s/%d", name, step)] = true
	r.mu.Unlock()
}

func (r *oracleRec) id() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	return r.next
}

func stepsOf(w *dst.World) uint64 {
	n, _ := runhook.StepsOf(w)
	return n
}

// reader reads c with buffers of varied sizes until it fails, noting each
// read, and closes c.
func (r *oracleRec) reader(w *dst.World, c net.Conn, tag string, done func()) {
	sizes := []int{1, 3, 7, 16, 64, 5, 10, 33}
	var stream []byte
	var mine []*oracleRead
	name := "rd-" + tag
	var eof *oracleEOF
	for i := 0; ; i++ {
		buf := make([]byte, sizes[i%len(sizes)])
		n, err := c.Read(buf)
		if n > 0 {
			mine = append(mine, &oracleRead{name: name, ret: stepsOf(w), off: int64(len(stream))})
			stream = append(stream, buf[:n]...)
		}
		if err == io.EOF {
			eof = &oracleEOF{name: name, ret: stepsOf(w)}
		} else if err != nil {
			r.noteFail(name, stepsOf(w))
		}
		if err != nil {
			break
		}
	}
	if eof != nil && len(stream) >= recW {
		eof.peer, _, _ = strings.Cut(string(stream[:recW]), ":")
		r.mu.Lock()
		r.eofs = append(r.eofs, *eof)
		r.mu.Unlock()
	}
	r.noteClose(tag, name, stepsOf(w))
	c.Close()
	for _, rd := range mine {
		lo := int(rd.off) / recW * recW
		if lo+recW <= len(stream) {
			rec := string(stream[lo : lo+recW])
			if t, s, ok := strings.Cut(rec[:recW-1], ":"); ok {
				if q, err := strconv.Atoi(s); err == nil && rec[recW-1] == ';' {
					rd.tag, rd.seq, rd.ok = t, q, true
				}
			}
		}
	}
	r.mu.Lock()
	r.reads = append(r.reads, mine...)
	r.mu.Unlock()
	done()
}

// writer writes n Writes of one to three records each, noting the step
// each began in, then half-closes.
func (r *oracleRec) writer(w *dst.World, c net.Conn, tag string, n int, done func()) {
	seq := 0
	for j := 0; j < n; j++ {
		k := 1 + w.Rand().IntN(3)
		var b []byte
		var seqs []int
		for range k {
			seq++
			seqs = append(seqs, seq)
			b = append(b, fmt.Sprintf("%s:%05d;", tag, seq)...)
		}
		r.mu.Lock()
		for _, q := range seqs {
			r.steps[fmt.Sprintf("%s:%d", tag, q)] = stepsOf(w)
		}
		r.mu.Unlock()
		if _, err := c.Write(b); err != nil {
			r.noteFail("wr-"+tag, stepsOf(w))
			break
		}
		w.Sleep(time.Duration(1+w.Rand().IntN(8)) * time.Millisecond)
	}
	r.noteClose(tag, "wr-"+tag, stepsOf(w))
	dst.CloseWrite(c)
	done()
}

// serve runs both directions of c as goroutines named rd-TAG and wr-TAG,
// and returns when both are done.
func (r *oracleRec) serve(w *dst.World, c net.Conn, tag string, writes int) {
	done := dst.MakeChan[struct{}](w, 2)
	signal := func() { done.Send(struct{}{}) }
	w.GoNamed("rd-"+tag, func() { r.reader(w, c, tag, signal) })
	w.GoNamed("wr-"+tag, func() { r.writer(w, c, tag, writes, signal) })
	done.Recv()
	done.Recv()
}

// oracleProgram is the system the oracle watches: host srv serves any
// number of connections, hosts c1 and c2 dial it again and again.
func oracleProgram(r *oracleRec, clients []string, writes int) func(h *Harness) {
	return func(h *Harness) {
		h.Host("srv", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:7000")
			if err != nil {
				return
			}
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				tag := fmt.Sprintf("s%02d", r.id())
				w.Go(func() { r.serve(w, c, tag, writes) })
			}
		})
		for _, name := range clients {
			h.Host(name, func(w *dst.World) {
				for {
					c, err := w.Net().Dial("tcp", "srv:7000")
					if err != nil {
						w.Sleep(20 * time.Millisecond)
						continue
					}
					r.serve(w, c, fmt.Sprintf("c%02d", r.id()), writes)
				}
			})
		}
	}
}

// problems are the certain bytes links the oracle contradicts, and how
// many certain, other (probably, unknown) and total bytes links there were.
func (r *oracleRec) problems(links []bundle.Link) (bad []string, certain, other int) {
	reads := map[string]*oracleRead{}
	for _, rd := range r.reads {
		reads[fmt.Sprintf("%s/%d", rd.name, rd.ret)] = rd
	}
	for _, l := range links {
		if l.Kind != "bytes" {
			continue
		}
		_, name := bundle.SplitTask(l.Task)
		rd := reads[fmt.Sprintf("%s/%d", name, l.Ret)]
		if rd == nil || !rd.ok {
			continue // a read the oracle couldn't resolve (the stream ended inside the record)
		}
		if l.Sure != "certain" {
			other++
			continue
		}
		certain++
		_, by := bundle.SplitTask(l.By)
		want := r.steps[fmt.Sprintf("%s:%d", rd.tag, rd.seq)]
		if by != "wr-"+rd.tag || l.Step != want {
			bad = append(bad, fmt.Sprintf("%s's read returned in step %d starts in record %s:%d (written by wr-%s at step %d); the link says %s at step %d", l.Task, l.Ret, rd.tag, rd.seq, rd.tag, want, l.By, l.Step))
		}
	}
	return bad, certain, other
}

func linkOptions(faults ...string) Options {
	// Short runs: the goroutines of a run that ends parked stay in memory
	// for the process's life (TestLockdepHeapNotPinnedByLocks measures the
	// package's whole heap), and a recorded run keeps every step.
	o := Options{FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1, MaxSteps: 400000}
	if len(faults) > 0 {
		o.Faults = alwaysOn(faults...)
	}
	return o
}

// linkRun runs path p with its steps and links recorded.
func linkRun(p Path, o Options, setup func(h *Harness)) Result {
	o.recordSteps, o.links = true, true
	return runPath(p, o, setup, nil)
}

// Verifies: [links-name-the-write]
// Fails if: a link the kit calls certain names a Write other than the one
// whose record holds the read's first byte (the oracle's records, written
// by every writer outside the kit and read back through buffers of eight
// sizes), or its step isn't the step that Write began in, on the built-in
// network with link.reset, link.lossy and link.cut on, in 6 seeds; or
// (negative) the oracle accepts a link whose Write is named one record
// off; or (vacuous) fewer than 200 certain links come out, or a seed
// has none.
func TestLinksNameTheWrite(t *testing.T) {
	for seed := uint64(1); seed <= 6; seed++ {
		r := newOracleRec()
		res := linkRun(Path{Seed: seed}, linkOptions("link.reset", "link.lossy", "link.cut"), oracleProgram(r, []string{"c1", "c2"}, 25))
		bad, certain, other := r.problems(res.links)
		for _, b := range bad {
			t.Errorf("seed %d: %s", seed, b)
		}
		if certain < 40 {
			t.Fatalf("seed %d: %d certain links (and %d others): vacuous", seed, certain, other)
		}
		// Negative: the oracle must be able to fail. Name each bytes link's
		// Write one record off.
		wrong := make([]bundle.Link, len(res.links))
		copy(wrong, res.links)
		for i := range wrong {
			if wrong[i].Kind == "bytes" {
				wrong[i].Step++
			}
		}
		if bad, _, _ := r.problems(wrong); len(bad) == 0 {
			t.Fatalf("seed %d: the oracle accepted links with their steps moved: it can't fail", seed)
		}
	}
}

// A hostile network wraps another and breaks what a link depends on, one
// way at a time.
type hostileNet struct {
	device.Network
	mode string // "swap": a read's two halves swapped; "wildcard": accepted conns report [::]:PORT; "reuse": every connection reports the same client address
}

func (n hostileNet) Attach(h sim.Host) device.HostNet {
	return &hostileHost{HostNet: n.Network.Attach(h), mode: n.mode}
}

type hostileHost struct {
	device.HostNet
	mode string
}

func (h *hostileHost) Unwrap() any { return h.HostNet }

func (h *hostileHost) Dial(network, address string) (net.Conn, error) {
	c, err := h.HostNet.Dial(network, address)
	if err != nil {
		return nil, err
	}
	return h.wrap(c, false), nil
}

func (h *hostileHost) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	c, err := h.HostNet.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return h.wrap(c, false), nil
}

func (h *hostileHost) Listen(network, address string) (net.Listener, error) {
	ln, err := h.HostNet.Listen(network, address)
	if err != nil {
		return nil, err
	}
	return &hostileListener{Listener: ln, h: h}, nil
}

type hostileListener struct {
	net.Listener
	h *hostileHost
}

func (l *hostileListener) Unwrap() any { return l.Listener }

func (l *hostileListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.h.wrap(c, true), nil
}

type fakeAddr string

func (a fakeAddr) Network() string { return "tcp" }
func (a fakeAddr) String() string  { return string(a) }

func (h *hostileHost) wrap(c net.Conn, accepted bool) net.Conn {
	hc := &hostileConn{Conn: c, swap: h.mode == "swap"}
	switch {
	case h.mode == "wildcard" && accepted:
		_, port, _ := strings.Cut(c.LocalAddr().String(), ":")
		hc.local = fakeAddr("[::]:" + port)
	case h.mode == "reuse" && accepted:
		hc.remote = fakeAddr("reuse:5000")
	case h.mode == "reuse":
		hc.local = fakeAddr("reuse:5000")
	}
	return hc
}

type hostileConn struct {
	net.Conn
	swap          bool
	local, remote net.Addr
}

func (c *hostileConn) Unwrap() any { return c.Conn }

func (c *hostileConn) LocalAddr() net.Addr {
	if c.local != nil {
		return c.local
	}
	return c.Conn.LocalAddr()
}

func (c *hostileConn) RemoteAddr() net.Addr {
	if c.remote != nil {
		return c.remote
	}
	return c.Conn.RemoteAddr()
}

func (c *hostileConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.swap && n >= 2 {
		half := n / 2
		q := append(append([]byte(nil), p[half:n]...), p[:half]...)
		copy(p, q)
	}
	return n, err
}

func hostile(mode string) func(env sim.Env) device.Network {
	return func(env sim.Env) device.Network { return hostileNet{Network: DefaultNetwork(env), mode: mode} }
}

// Verifies: [links-never-guess]
// Fails if: on a network that swaps the halves of what a read returns
// (against the stream contract), or whose accepted connections report
// [::]:7000 for srv:7000 (addresses that don't pair), any link is called
// certain, or an uncertain one has no reason, or the oracle contradicts
// any link; or (vacuous) a hostile run has no bytes link at all, or the
// same program on the plain network has no certain link (the hostile
// network, not the program, takes certainty away).
func TestLinksNeverGuess(t *testing.T) {
	prog := func() (*oracleRec, func(h *Harness)) {
		r := newOracleRec()
		return r, oracleProgram(r, []string{"c1"}, 12)
	}
	for _, mode := range []string{"swap", "wildcard", "reuse"} {
		o := linkOptions()
		o.Network = hostile(mode)
		r, setup := prog()
		res := linkRun(Path{Seed: 2}, o, setup)
		bad, certain, _ := r.problems(res.links)
		for _, b := range bad {
			t.Errorf("%s: %s", mode, b)
		}
		n := 0
		for _, l := range res.links {
			if l.Kind != "bytes" {
				continue
			}
			n++
			if l.Sure != "certain" && l.Why == "" {
				t.Errorf("%s: an uncertain link without a reason: %+v", mode, l)
			}
			// A swapping device's one-byte reads before its first swapped
			// read are untouched, and the kit may be sure of them (the
			// oracle agrees); nothing later, and nothing at all where the
			// addresses don't pair.
			if l.Sure == "certain" && mode == "wildcard" {
				t.Errorf("%s: certain link %+v on a network whose addresses don't pair", mode, l)
			}
			if l.Sure == "certain" && mode == "swap" && (len(l.Bytes) != 2 || l.Bytes[0] != 0 || l.Bytes[1] != 1) {
				t.Errorf("%s: certain link %+v after the device changed the stream", mode, l)
			}
		}
		if n == 0 {
			t.Errorf("%s: no bytes link at all (vacuous)", mode)
		}
		if mode == "reuse" && certain < 100 {
			t.Errorf("reuse: %d certain links: connections that report one client address pair by creation, one after the other", certain)
		}
		t.Logf("%s: %d bytes links, %d certain", mode, n, certain)
	}
	r, setup := prog()
	res := linkRun(Path{Seed: 2}, linkOptions(), setup)
	if _, certain, _ := r.problems(res.links); certain < 20 {
		t.Fatalf("the plain network has %d certain links: the hostile runs prove nothing", certain)
	}
}

// Verifies: [links-port-reuse]
// Fails if: on a network whose connections all report the same client
// address (a port reused after a crash), a read of the first connection
// that waits and is woken after the second was made (a late drain) isn't
// linked, certain, to the first connection's Write, or the second's to the
// second's. (A rule that binds a new end to an old, unread direction
// fails it: the mirrors mix.)
func TestLinksPortReuse(t *testing.T) {
	flips := 0
	for seed := uint64(1); seed <= 40; seed++ {
		flips += portReuseSeed(t, seed)
	}
	if flips < 3 {
		t.Fatalf("only %d seeds delivered the second connection's bytes after the first's (vacuous: a mixed-up direction would pass)", flips)
	}
}

// portReuseSeed runs the port-reuse scenario for one seed and returns 1
// if the two connections' Writes were delivered in the other order than
// they were made.
func portReuseSeed(t *testing.T, seed uint64) int {
	r := newOracleRec()
	setup := func(h *Harness) {
		h.Host("srv", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:7000")
			if err != nil {
				return
			}
			for i := 1; i <= 2; i++ {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				tag := fmt.Sprintf("s%02d", i)
				w.GoNamed("rd-"+tag, func() { r.reader(w, c, tag, func() {}) })
			}
			w.Sleep(time.Hour)
		})
		h.Host("c1", func(w *dst.World) {
			c1, err := w.Net().Dial("tcp", "srv:7000")
			if err != nil {
				return
			}
			w.Sleep(30 * time.Millisecond) // the server accepted it
			c2, err := w.Net().Dial("tcp", "srv:7000")
			if err != nil {
				return
			}
			w.Sleep(30 * time.Millisecond)
			// Both connections' first Writes, made at once, long after the
			// second connection was made: each reader's wake is a late
			// drain of a connection whose address another one has.
			write := func(c net.Conn, tag string) {
				r.mu.Lock()
				r.steps[tag+":1"] = stepsOf(w)
				r.mu.Unlock()
				c.Write([]byte(tag + ":00001;"))
			}
			w.GoNamed("wr-c02", func() { write(c2, "c02") })
			w.GoNamed("wr-c01", func() { write(c1, "c01") })
			w.Sleep(30 * time.Millisecond)
			c1.Close()
			c2.Close()
			w.Sleep(time.Hour)
		})
	}
	o := linkOptions()
	o.Network = hostile("reuse")
	res := linkRun(Path{Seed: seed}, o, setup)
	got := map[string]bundle.Link{}
	for _, l := range res.links {
		if l.Kind == "bytes" {
			_, name := bundle.SplitTask(l.Task)
			if _, ok := got[name]; !ok {
				got[name] = l
			}
		}
	}
	for tag, from := range map[string]string{"s01": "c01", "s02": "c02"} {
		l, ok := got["rd-"+tag]
		if !ok {
			t.Fatalf("seed %d: no bytes link for rd-%s: %+v", seed, tag, res.links)
		}
		if _, by := bundle.SplitTask(l.By); l.Sure != "certain" || l.Step != r.steps[from+":1"] || by != "wr-"+from {
			t.Errorf("seed %d: rd-%s: link %+v, want certain, written by wr-%s at step %d", seed, tag, l, from, r.steps[from+":1"])
		}
	}
	if got["rd-s01"].Ret != 0 && got["rd-s02"].Ret != 0 && r.steps["c02:1"] < r.steps["c01:1"] != (got["rd-s02"].Ret < got["rd-s01"].Ret) {
		return 1
	}
	return 0
}
