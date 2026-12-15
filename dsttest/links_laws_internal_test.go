package dsttest

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/links"
	"github.com/prince776/go-dst-kit/internal/moment"
	"github.com/prince776/go-dst-kit/sim"
)

// recordedRun runs path p with its steps and links recorded and returns
// the result and the bundle the runner would write for it.
func recordedRun(t *testing.T, p Path, o Options, setup func(h *Harness)) (Result, *bundle.Bundle) {
	t.Helper()
	o.recordSteps, o.links = true, true
	rec := newRecorder()
	res := runPathRec(p, o, setup, nil, rec)
	return res, buildBundle("TestLinks", 1, res, rec)
}

// datagramProgram: workers w1 and w2 send numbered datagrams ("w1 00012")
// to mon:9, or identical ones with same set; mon reads them all. It
// returns what the oracle needs: the step each send began in (by sender and
// number), and each receive.
type dgram struct {
	steps map[string]uint64 // "w1/12" -> the step the send began in
	recvs map[string]string // "rcv/RET" -> "w1/12" (what the datagram says)
}

func datagramProgram(d *dgram, same bool) func(h *Harness) {
	return func(h *Harness) {
		h.Host("mon", func(w *dst.World) {
			pc, err := w.Net().ListenPacket("udp", "mon:9")
			if err != nil {
				return
			}
			w.GoNamed("rcv", func() {
				buf := make([]byte, 64)
				for {
					n, _, err := pc.ReadFrom(buf)
					if err != nil {
						return
					}
					who, seq, _ := strings.Cut(string(buf[:n]), " ")
					d.recvs[fmt.Sprintf("rcv/%d", stepsOf(w))] = who + "/" + seq
				}
			})
			w.Sleep(time.Hour)
		})
		for _, name := range []string{"w1", "w2"} {
			h.Host(name, func(w *dst.World) {
				pc, err := w.Net().ListenPacket("udp", ":0")
				if err != nil {
					return
				}
				w.GoNamed("snd-"+name, func() {
					for i := 1; ; i++ {
						payload := fmt.Sprintf("%s %05d", name, i)
						if same {
							payload = name + " hb"
						}
						d.steps[fmt.Sprintf("%s/%05d", name, i)] = stepsOf(w)
						pc.WriteTo([]byte(payload), fakeUDP("mon:9"))
						w.Sleep(time.Duration(2+w.Rand().IntN(6)) * time.Millisecond)
					}
				})
				w.Sleep(time.Hour)
			})
		}
	}
}

type fakeUDP string

func (a fakeUDP) Network() string { return "udp" }
func (a fakeUDP) String() string  { return string(a) }

// Verifies: [links-datagrams]
// Fails if: with udp-dup, udp-loss and reordering on, a datagram receive
// of numbered payloads isn't linked, certain, to the send of the number it
// says (the oracle: the payload's own words, and the step the sender noted
// before each send), by the sender's goroutine; a second delivery of one
// send isn't recognised (none of the certain links says so, or the second
// delivery is called a first); or sends of identical payloads, in the same
// runs, are ever called certain. Against vacuity: fewer than 100 certain
// links, no second delivery, or no identical-payload receive.
func TestLinksDatagrams(t *testing.T) {
	seconds, certain := 0, 0
	for seed := uint64(1); seed <= 3; seed++ {
		d := &dgram{steps: map[string]uint64{}, recvs: map[string]string{}}
		res, _ := recordedRun(t, Path{Seed: seed}, linkOptions("link.udp-dup", "link.udp-loss"), datagramProgram(d, false))
		for _, l := range res.links {
			if l.Kind != "datagram" {
				continue
			}
			if l.Sure != "certain" {
				t.Errorf("seed %d: numbered payloads, link not certain: %+v", seed, l)
				continue
			}
			certain++
			said := d.recvs[fmt.Sprintf("rcv/%d", l.Ret)]
			who, seq, _ := strings.Cut(said, "/")
			if _, by := bundle.SplitTask(l.By); said == "" || by != "snd-"+who || l.Step != d.steps[who+"/"+seq] {
				t.Errorf("seed %d: the datagram that read %q returned in step %d is linked to %s at step %d, want snd-%s at step %d", seed, said, l.Ret, l.By, l.Step, who, d.steps[who+"/"+seq])
			}
			if strings.Contains(l.Why, "second delivery") {
				seconds++
			}
		}
		same := &dgram{steps: map[string]uint64{}, recvs: map[string]string{}}
		res, _ = recordedRun(t, Path{Seed: seed}, linkOptions("link.udp-dup", "link.udp-loss"), datagramProgram(same, true))
		n, firstSeen := 0, map[string]bool{}
		for _, l := range res.links {
			if l.Kind != "datagram" {
				continue
			}
			n++
			// Only the first heartbeat of a worker is the one send of its
			// payload so far: every later receive has an identical earlier
			// send, and may be a second delivery of it.
			if l.Sure == "certain" && firstSeen[l.What] {
				t.Errorf("seed %d: identical heartbeats: the receive in step %d is called certain though the payload was sent before: %+v", seed, l.Ret, l)
			}
			firstSeen[l.What] = true
		}
		if n < 20 {
			t.Fatalf("seed %d: %d heartbeat receives (vacuous)", seed, n)
		}
	}
	if certain < 100 || seconds == 0 {
		t.Fatalf("%d certain datagram links, %d second deliveries: vacuous", certain, seconds)
	}
}

// Verifies: [links-eof-reset]
// Fails if: with link.reset and link.cut on, a read that ended in EOF isn't
// linked to the first Close or CloseWrite of the peer's end (the oracle's
// record of each end's first closing call: goroutine and step), a read that
// ended in a reset isn't linked to the peer's call that failed first
// (the oracle's record of every failing call: goroutine and step), or a
// reset's failing call hides the call fault that fired in it; or
// (vacuous) fewer than 50 EOF links, 3 resets, or no call fault is named.
func TestLinksEOFReset(t *testing.T) {
	eofs, resets, faulted := 0, 0, 0
	for seed := uint64(1); seed <= 6; seed++ {
		r := newOracleRec()
		res, b := recordedRun(t, Path{Seed: seed}, linkOptions("link.reset", "link.cut"), oracleProgram(r, []string{"c1", "c2"}, 25))
		for _, l := range b.Links {
			_, name := bundle.SplitTask(l.Task)
			switch {
			case l.Kind == "eof" && l.Sure == "certain":
				var peer string
				for _, e := range r.eofs {
					if e.name == name && e.ret == l.Ret {
						peer = e.peer
					}
				}
				if peer == "" {
					continue // the peer wrote nothing: its tag isn't known to the oracle
				}
				eofs++
				c := r.closed[peer]
				if _, by := bundle.SplitTask(l.By); by != c.name || l.Step != c.step {
					t.Errorf("seed %d: %s read EOF in step %d: linked to %s at step %d; the peer's end %s was first closed by %s at step %d", seed, l.Task, l.Ret, l.By, l.Step, peer, c.name, c.step)
				}
			case l.Kind == "reset" && l.Sure == "certain":
				resets++
				_, by := bundle.SplitTask(l.By)
				if !r.failed[fmt.Sprintf("%s/%d", by, l.Step)] {
					t.Errorf("seed %d: %s's reset (step %d) is linked to %s at step %d, but no call of that goroutine failed then", seed, l.Task, l.Ret, l.By, l.Step)
				}
				if strings.Contains(l.Why, "call fault c") {
					faulted++
				}
			}
		}
		_ = res
	}
	if eofs < 50 || resets < 3 || faulted == 0 {
		t.Fatalf("%d EOF links, %d resets, %d with a call fault: vacuous", eofs, resets, faulted)
	}
}

// Verifies: [links-own-io]
// Fails if: on the built-in disk and a user-written one whose files wait
// out their own latency in Sync, a Sync that returned after the task was
// woken during it isn't linked as "io" to its own operation and path,
// beginning in the step the call began in (the oracle: the step the
// program noted before the call) and taking the time the program measured
// (the World's clock around the call), or its text doesn't say "its own
// Sync of data/wal".
func TestLinksOwnIO(t *testing.T) {
	for _, userDisk := range []bool{false, true} {
		began := map[uint64]uint64{} // return step -> the step the Sync began in
		took := map[uint64]time.Duration{}
		setup := func(h *Harness) {
			opts := []HostOption{}
			if userDisk {
				opts = append(opts, RootDisk(func(env sim.Env) device.Disk { return slowDisk{Disk: DefaultDisk(env), env: env} }))
			}
			h.Host("a", func(w *dst.World) {
				w.FS().MkdirAll("data", 0o755)
				f, err := w.FS().OpenFile("data/wal", os.O_RDWR|os.O_CREATE, 0o644)
				if err != nil {
					return
				}
				for {
					f.Write([]byte("x"))
					s0, t0 := stepsOf(w), w.Now()
					f.Sync()
					began[stepsOf(w)], took[stepsOf(w)] = s0, w.Since(t0)
					w.Sleep(time.Millisecond)
				}
			}, opts...)
		}
		_, b := recordedRun(t, Path{Seed: 1}, linkOptions(), setup)
		n := 0
		for _, l := range b.Links {
			if l.Kind != "io" || !strings.HasPrefix(l.What, "Sync of ") {
				continue
			}
			n++
			if l.What != "Sync of data/wal" || l.Sure != "certain" || l.Step != began[l.Ret] || (time.Duration(l.Took)-took[l.Ret]).Abs() > 100*time.Nanosecond+took[l.Ret]/100 { // the host's clock may drift a little from the scheduler's
				t.Fatalf("user disk %v: the Sync that returned in step %d: link %+v, want its own Sync of data/wal, began at step %d, took %v", userDisk, l.Ret, l.Cause, began[l.Ret], took[l.Ret])
			}
			if got := (bundle.AtWake{How: "timer", Cause: &l.Cause}).Text(); !strings.Contains(got, "the end of its own Sync of data/wal (began at step") || strings.Contains(got, "timer of its own Sleep") {
				t.Fatalf("wording: %q", got)
			}
		}
		if n < 10 {
			t.Fatalf("user disk %v: %d Sync links: vacuous", userDisk, n)
		}
	}
}

// slowDisk is a user-written disk: whatever the disk below it is, its
// files wait out a latency of their own in Sync.
type slowDisk struct {
	device.Disk
	env sim.Env
}

func (d slowDisk) Unwrap() any { return d.Disk }

func (d slowDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return slowFile{File: f, env: d.env}, nil
}

type slowFile struct {
	dst.File
	env sim.Env
}

func (f slowFile) Unwrap() any { return f.File }

func (f slowFile) Sync() error {
	f.env.World().Sleep(300 * time.Microsecond)
	return f.File.Sync()
}

// conveyor is a user-written network whose connections have every
// optional method a stream may have (ReadFrom, WriteTo, CloseWrite,
// WriteString): io.Copy takes its fast paths through them.
type conveyor struct{ device.Network }

func (n conveyor) Attach(h sim.Host) device.HostNet {
	return &conveyorHost{HostNet: n.Network.Attach(h)}
}

type conveyorHost struct{ device.HostNet }

func (h *conveyorHost) Unwrap() any { return h.HostNet }

func (h *conveyorHost) Dial(network, address string) (net.Conn, error) {
	c, err := h.HostNet.Dial(network, address)
	if err != nil {
		return nil, err
	}
	return &conveyorConn{Conn: c}, nil
}

func (h *conveyorHost) Listen(network, address string) (net.Listener, error) {
	ln, err := h.HostNet.Listen(network, address)
	if err != nil {
		return nil, err
	}
	return &conveyorListener{Listener: ln}, nil
}

type conveyorListener struct{ net.Listener }

func (l *conveyorListener) Unwrap() any { return l.Listener }

func (l *conveyorListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &conveyorConn{Conn: c}, nil
}

type conveyorConn struct{ net.Conn }

func (c *conveyorConn) Unwrap() any { return c.Conn }
func (c *conveyorConn) CloseWrite() error {
	return dst.CloseWrite(c.Conn)
}

func (c *conveyorConn) ReadFrom(r io.Reader) (int64, error) {
	var n int64
	buf := make([]byte, 5)
	for {
		k, err := r.Read(buf)
		if k > 0 {
			m, werr := c.Conn.Write(buf[:k])
			n += int64(m)
			if werr != nil {
				return n, werr
			}
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

func (c *conveyorConn) WriteTo(w io.Writer) (int64, error) {
	var n int64
	buf := make([]byte, 7)
	for {
		k, err := c.Conn.Read(buf)
		if k > 0 {
			m, werr := w.Write(buf[:k])
			n += int64(m)
			if werr != nil {
				return n, werr
			}
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

func (c *conveyorConn) WriteString(s string) (int, error) { return c.Conn.Write([]byte(s)) }

// copyProgram: srv echoes everything through io.Copy (ReadFrom and WriteTo
// paths) until EOF, then half-closes; c1 sends text through io.Copy and
// reads the echo through io.Copy.
func copyProgram(got *string) func(h *Harness) {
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
				w.Go(func() {
					io.Copy(c, c)
					dst.CloseWrite(c)
					c.Close()
				})
			}
		})
		h.Host("c1", func(w *dst.World) {
			for round := 0; ; round++ {
				c, err := w.Net().Dial("tcp", "srv:7000")
				if err != nil {
					w.Sleep(10 * time.Millisecond)
					continue
				}
				w.Go(func() {
					io.Copy(c, strings.NewReader(strings.Repeat("0123456789", 30)))
					dst.CloseWrite(c)
				})
				var sb strings.Builder
				io.Copy(&sb, c)
				*got = sb.String()
				c.Close()
				w.Sleep(5 * time.Millisecond)
			}
		})
	}
}

// stepsEqual says two runs took the same steps: the same decisions, draws
// and goroutines at each.
func stepsEqual(a, b Result) string {
	if a.Fingerprint != b.Fingerprint {
		return fmt.Sprintf("fingerprints %016x and %016x", a.Fingerprint, b.Fingerprint)
	}
	if len(a.stepLog) != len(b.stepLog) {
		return fmt.Sprintf("%d steps and %d", len(a.stepLog), len(b.stepLog))
	}
	for i := range a.stepLog {
		x, y := a.stepLog[i], b.stepLog[i]
		if !reflect.DeepEqual(x, y) { // a step record holds a slice (Woke)
			return fmt.Sprintf("step %d: %v and %v", i+1, x, y)
		}
	}
	return ""
}

// Verifies: [links-no-schedule-change]
// Fails if: a run that keeps its links takes other steps than the same
// run without them (the fingerprint, and every step's decisions, draws,
// goroutine and time), or than the sweep's run that records nothing, on
// the built-in network with faults, a user-written network that changes
// streams, one whose connections have every optional method and are
// driven through io.Copy's ReadFrom and WriteTo paths, datagrams, and the
// built-in disk and a user's; or the method set of a connection the World
// hands out differs with links on and off; or (vacuous) a run has no link.
func TestLinksNoScheduleChange(t *testing.T) {
	var echoed string
	type fixture struct {
		name string
		o    Options
		mk   func() func(h *Harness) // a fresh program for each run: goroutine names carry counters
	}
	cases := []fixture{
		{"simnet with faults", linkOptions("link.reset", "link.lossy", "link.cut"), func() func(h *Harness) { return oracleProgram(newOracleRec(), []string{"c1", "c2"}, 15) }},
		{"udp", linkOptions("link.udp-dup", "link.udp-loss"), func() func(h *Harness) {
			return datagramProgram(&dgram{steps: map[string]uint64{}, recvs: map[string]string{}}, false)
		}},
		{"disk", linkOptions(), func() func(h *Harness) {
			return func(h *Harness) {
				h.Host("a", func(w *dst.World) {
					f, _ := w.FS().OpenFile("wal", os.O_RDWR|os.O_CREATE, 0o644)
					for {
						f.Write([]byte("x"))
						f.Sync()
						w.Sleep(time.Millisecond)
					}
				})
			}
		}},
	}
	swap := linkOptions()
	swap.Network = hostile("swap")
	cases = append(cases, fixture{"a device that swaps bytes", swap, func() func(h *Harness) { return oracleProgram(newOracleRec(), []string{"c1"}, 10) }})
	conv := linkOptions()
	conv.Network = func(env sim.Env) device.Network { return conveyor{DefaultNetwork(env)} }
	cases = append(cases, fixture{"io.Copy over a device with every optional method", conv, func() func(h *Harness) { return copyProgram(&echoed) }})
	for _, c := range cases {
		for seed := uint64(1); seed <= 2; seed++ {
			on, _ := recordedRun(t, Path{Seed: seed}, c.o, c.mk())
			offO := c.o
			offO.recordSteps = true
			off := runPath(Path{Seed: seed}, offO, c.mk(), nil)
			if len(on.links) == 0 {
				t.Errorf("%s seed %d: no link at all (vacuous)", c.name, seed)
			}
			if diff := stepsEqual(on, off); diff != "" {
				t.Errorf("%s seed %d: with links and without differ: %s", c.name, seed, diff)
			}
			sweep := runPath(Path{Seed: seed}, c.o, c.mk(), nil)
			if sweep.Fingerprint != on.Fingerprint {
				t.Errorf("%s seed %d: the sweep's fingerprint %016x, the run with links %016x", c.name, seed, sweep.Fingerprint, on.Fingerprint)
			}
		}
	}
	if len(echoed) != 300 {
		t.Errorf("io.Copy echoed %d bytes, want 300: the fast paths didn't run through", len(echoed))
	}
	// Method sets: the connection the World hands out with links on has
	// exactly the methods of the connection the device made (the
	// conveyor's has every optional one).
	var got, want []string
	o := conv
	o.recordSteps, o.links = true, true
	runPath(Path{Seed: 1}, o, func(h *Harness) {
		h.Host("srv", func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7000")
			w.Go(func() { ln.Accept() })
			c, err := w.Net().Dial("tcp", "srv:7000")
			if err != nil {
				return
			}
			methods := func(typ reflect.Type) (out []string) {
				for i := 0; i < typ.NumMethod(); i++ {
					out = append(out, typ.Method(i).Name)
				}
				return out
			}
			got, want = methods(reflect.TypeOf(c)), methods(reflect.TypeOf(&conveyorConn{}))
			if !strings.Contains(reflect.TypeOf(c).String(), "trackConn") {
				t.Errorf("the World's connection is a %T: links aren't wrapping it (vacuous)", c)
			}
		})
	}, nil)
	if len(want) < 10 || !reflect.DeepEqual(got, want) {
		t.Errorf("method set with links %v, the device's %v", got, want)
	}
}

// Verifies: [links-zero-cost]
// Fails if: a sweep's run (one that records no steps) makes a link log or
// wraps its World's network or filesystem (no detector is on), or a run
// that records its steps but keeps no links does; or (negative) the run
// that keeps links doesn't make a log and wrap them.
func TestLinksZeroCost(t *testing.T) {
	probe := func(o Options) (made int64, net, fs string) {
		before := links.Made.Load()
		runPath(Path{Seed: 1}, o, func(h *Harness) {
			h.Host("a", func(w *dst.World) {
				net, fs = fmt.Sprintf("%T", w.Net()), fmt.Sprintf("%T", w.FS())
			})
		}, nil)
		return links.Made.Load() - before, net, fs
	}
	o := linkOptions()
	if made, n, f := probe(o); made != 0 || strings.Contains(n, "track") || strings.Contains(f, "track") {
		t.Errorf("a sweep's run: %d link logs, net %s, fs %s", made, n, f)
	}
	o.recordSteps = true
	if made, n, f := probe(o); made != 0 || strings.Contains(n, "track") || strings.Contains(f, "track") {
		t.Errorf("a recording run without links: %d link logs, net %s, fs %s", made, n, f)
	}
	o.links = true
	if made, n, f := probe(o); made != 1 || !strings.Contains(n, "trackNet") || !strings.Contains(f, "trackFS") {
		t.Errorf("a run with links: %d link logs, net %s, fs %s: want one log and the tracking wrappers", made, n, f)
	}
}

// Verifies: [waker-crosses-hosts]
// Fails if: in the bundle of a run on the built-in network, a user-written
// network that changes streams (where the link is unknown) and datagrams,
// the moment "waker", at the step a linked read returned in, doesn't
// resolve to the step of the other side's call that the link names, a step
// the step list says the writer's goroutine, on another host, took; or
// "woken" resolves anywhere but where it did before; or a link the kit
// isn't sure of (unknown) is followed across hosts.
func TestWakerCrossesHosts(t *testing.T) {
	r := newOracleRec()
	_, b := recordedRun(t, Path{Seed: 3}, linkOptions("link.reset"), oracleProgram(r, []string{"c1", "c2"}, 15))
	crossed := 0
	for _, l := range b.Links {
		if l.Kind != "bytes" || l.Sure != "certain" || crossed >= 40 {
			continue
		}
		got, err := moment.Resolve(b, "waker", l.Ret)
		if err != nil {
			t.Fatalf("waker at step %d: %v", l.Ret, err)
		}
		if got.Step != l.Step || b.Steps[got.Step-1].Goroutine != l.By {
			t.Fatalf("waker at step %d: step %d (%s), want step %d of %s: %s", l.Ret, got.Step, b.Steps[got.Step-1].Goroutine, l.Step, l.By, got.How)
		}
		rh, _ := bundle.SplitTask(l.Task)
		wh, _ := bundle.SplitTask(l.By)
		if rh == wh || !strings.Contains(got.How, "on "+wh) {
			t.Fatalf("waker at step %d: read on %q, write on %q, resolved %q", l.Ret, rh, wh, got.How)
		}
		woken, err := moment.Resolve(b, "woken", l.Ret)
		if err != nil {
			t.Fatalf("woken at step %d: %v", l.Ret, err)
		}
		if want, _, ok := moment.Waker(b.Steps, b.Steps[l.Ret-1].Goroutine, l.Ret); !ok || woken.Step != want {
			t.Fatalf("woken at step %d is %d, want the scheduler's %d", l.Ret, woken.Step, want)
		}
		crossed++
	}
	if crossed < 20 {
		t.Fatalf("%d certain bytes links crossed: vacuous", crossed)
	}
	// An unknown link isn't followed.
	o := linkOptions()
	o.Network = hostile("wildcard")
	_, ub := recordedRun(t, Path{Seed: 3}, o, oracleProgram(newOracleRec(), []string{"c1"}, 8))
	n := 0
	for _, l := range ub.Links {
		if l.Kind == "bytes" && l.Sure == "unknown" {
			got, err := moment.Resolve(ub, "waker", l.Ret)
			if l.Step != 0 || (err == nil && b2steps(ub, got.Step) == l.By) {
				t.Fatalf("an unknown link %+v was followed: %v %v", l, got, err)
			}
			n++
		}
	}
	if n == 0 {
		t.Fatal("no unknown link (vacuous)")
	}
}

func b2steps(b *bundle.Bundle, step uint64) string {
	if step < 1 || step > uint64(len(b.Steps)) {
		return ""
	}
	return b.Steps[step-1].Goroutine
}

// Verifies: [call-reply-named]
// Fails if: a goroutine woken by the reply of a dst.Call to a service host
// isn't described as the reply to its call by name, or the moment "waker"
// at the step it takes doesn't resolve to a step of the service host's
// goroutine "serve NAME", which takes it on another host.
func TestCallReplyNamed(t *testing.T) {
	setup := func(h *Harness) {
		h.Service("bank", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Host("c", func(w *dst.World) {
			errs := dst.Errors{Before: func() error { return io.ErrClosedPipe }, After: func() error { return io.ErrUnexpectedEOF }}
			for {
				dst.Call(w, context.Background(), "bank.transfer", errs, func(context.Context) (int, error) { return 1, nil })
				w.Sleep(time.Millisecond)
			}
		})
	}
	_, b := recordedRun(t, Path{Seed: 1}, linkOptions(), setup)
	named := 0
	for k := 2; k <= len(b.Steps) && named < 5; k++ {
		task := b.Steps[k-1].Goroutine
		if !strings.HasPrefix(task, "c/") {
			continue
		}
		step, _, ok := moment.Waker(b.Steps, task, uint64(k))
		if !ok || !strings.Contains(b.Steps[step-1].Goroutine, "bank/serve bank.transfer#") {
			continue
		}
		w := bundle.AtWake{Step: step, By: b.Steps[step-1].Goroutine, How: "task"}
		if !strings.Contains(w.Text(), "the reply to its call bank.transfer") {
			t.Fatalf("wording: %q", w.Text())
		}
		named++
	}
	if named < 3 {
		t.Fatalf("only %d callers woken by a service goroutine's reply (vacuous)", named)
	}
}
