package simnet_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/check"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// netIn is one socket operation; Chan names the stream direction or the
// datagram socket it belongs to (the model's partition).
type netIn struct {
	Kind string // "write", "read", "close" (of the writing side); "send", "recv"
	Chan string
	Data string // write, send
	N    int    // read, recv: the buffer's size
}

type netOut struct {
	N    int
	Data string
	Err  string // "", "EOF", "timeout"
}

// netState is one direction of a stream (Q: the bytes written and not yet
// read) or one datagram socket (Q: the datagrams sent to it and not yet
// received, sorted, each ending in "\n").
type netState struct {
	Q      string
	Closed bool
}

// netModel is a byte stream and a datagram socket, run one operation at a
// time. A stream: a Write appends its bytes, whole; a Read takes 1 to N
// bytes off the front, or EOF once the writer closed and nothing is left.
// A socket: a send adds a datagram; a receive takes any one of them,
// whole (cut to the buffer), exactly once; a receive that timed out took
// nothing.
func netModel() check.Model[netState, netIn, netOut] {
	return check.Model[netState, netIn, netOut]{
		Init:      func() netState { return netState{} },
		Partition: func(in netIn) string { return in.Chan },
		Step: func(s netState, in netIn, out netOut, known bool) (bool, netState) {
			switch in.Kind {
			case "write":
				return !known || out.Err == "" && out.N == len(in.Data) && !s.Closed, netState{s.Q + in.Data, s.Closed}
			case "close":
				return !known || out.Err == "", netState{s.Q, true}
			case "read":
				if out.Err == "EOF" {
					return s.Q == "" && s.Closed, s
				}
				if out.Err == "timeout" {
					return out.Data == "", s
				}
				return out.Err == "" && len(out.Data) > 0 && len(out.Data) <= in.N && strings.HasPrefix(s.Q, out.Data), netState{s.Q[min(len(out.Data), len(s.Q)):], s.Closed}
			case "send":
				grams := append(strings.SplitAfter(s.Q, "\n"), in.Data+"\n")
				sort.Strings(grams)
				return !known || out.Err == "" && out.N == len(in.Data), netState{Q: strings.Join(grams, "")}
			case "recv":
				if out.Err == "timeout" {
					return true, s
				}
				grams := strings.SplitAfter(s.Q, "\n")
				for i, g := range grams {
					if g = strings.TrimSuffix(g, "\n"); g != "" && out.Err == "" && out.Data == g[:min(in.N, len(g))] {
						return true, netState{Q: strings.Join(append(grams[:i:i], grams[i+1:]...), "")}
					}
				}
				return false, s
			}
			return false, s
		},
		Describe: func(in netIn, out netOut, known bool) string {
			return fmt.Sprintf("%s %s %q n=%d -> n=%d %q %s", in.Kind, in.Chan, in.Data, in.N, out.N, out.Data, out.Err)
		},
	}
}

func netErr(err error) string {
	switch {
	case err == nil:
		return ""
	case err == io.EOF:
		return "EOF"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "timeout"
	}
	return err.Error()
}

// netHistory runs, under seed's schedule: a TCP connection between two
// hosts with two goroutines writing and two reading at each end at once
// (writes of 1 to 60 bytes into a 32-byte window, so they park; the
// writing side shut (CloseWrite) once its writers are done, each reader
// going on to the end), and a UDP socket at
// each host with two goroutines sending to the other and two receiving.
// It returns every operation and what it returned, and the datagrams
// sent and received.
func netHistory(t *testing.T, seed uint64, mix fault.Mix, wrap func(net.Conn) net.Conn) (ops []check.Op[netIn, netOut], sent, received int) {
	t.Helper()
	sim := simworld.New(simworld.Options{Seed: seed, MaxTime: 10 * time.Minute, Faults: mix, Net: simnet.Options{Window: 32}})
	srv, cli := sim.Machine("srv"), sim.Machine("cli")
	var hist *check.History[netIn, netOut]
	done := 0
	client := 0
	side := func(w *dst.World, me, peer string, c net.Conn, pc net.PacketConn) {
		if wrap != nil {
			c = wrap(c)
		}
		do := func(id int, in netIn, op func() netOut) netOut {
			call := hist.Invoke(id, in)
			out := op()
			call.Return(out)
			return out
		}
		var writers, all dst.WaitGroup
		for g := range 2 {
			client++
			id, r := client, w.Rand().Stream(fmt.Sprint("writer", g))
			writers.Go(w, func() {
				for i := range 4 {
					data := fmt.Sprintf("<%s%d.%d%s>", me, g, i, strings.Repeat("x", r.IntN(55)))
					do(id, netIn{Kind: "write", Chan: me + ">" + peer, Data: data}, func() netOut {
						n, err := c.Write([]byte(data))
						return netOut{N: n, Err: netErr(err)}
					})
				}
			})
			client++
			rid, rr := client, w.Rand().Stream(fmt.Sprint("reader", g))
			all.Go(w, func() {
				for {
					n := 1 + rr.IntN(40)
					out := do(rid, netIn{Kind: "read", Chan: peer + ">" + me, N: n}, func() netOut {
						p := make([]byte, n)
						got, err := c.Read(p)
						return netOut{Data: string(p[:got]), Err: netErr(err)}
					})
					if out.Err != "" {
						return // EOF: the peer's CloseWrite
					}
				}
			})
			client++
			sid, sr := client, w.Rand().Stream(fmt.Sprint("sender", g))
			all.Go(w, func() {
				for i := range 4 {
					data := fmt.Sprintf("%s%d.%d%s", me, g, i, strings.Repeat("y", sr.IntN(12)))
					sent++
					do(sid, netIn{Kind: "send", Chan: "udp " + peer, Data: data}, func() netOut {
						n, err := pc.WriteTo([]byte(data), udpAddr(peer+":9"))
						return netOut{N: n, Err: netErr(err)}
					})
					w.Sleep(time.Duration(sr.IntN(3)) * time.Millisecond)
				}
			})
			client++
			cid, cr := client, w.Rand().Stream(fmt.Sprint("receiver", g))
			all.Go(w, func() {
				for {
					n := 6 + cr.IntN(20)
					pc.SetReadDeadline(w.Now().Add(200 * time.Millisecond))
					out := do(cid, netIn{Kind: "recv", Chan: "udp " + me, N: n}, func() netOut {
						p := make([]byte, n)
						got, _, err := pc.ReadFrom(p)
						return netOut{Data: string(p[:got]), Err: netErr(err)}
					})
					if out.Err != "" {
						return
					}
					received++
				}
			})
		}
		// Half-close: this side's writing ends, its reading goes on to
		// the peer's.
		writers.Wait()
		client++
		do(client, netIn{Kind: "close", Chan: me + ">" + peer}, func() netOut { return netOut{Err: netErr(dst.CloseWrite(c))} })
		all.Wait()
		c.Close()
		done++
	}
	srv.Start = func(w *dst.World) {
		pc, err := w.Net().ListenPacket("udp", "srv:9")
		if err != nil {
			panic(err)
		}
		ln, err := w.Net().Listen("tcp", "srv:7")
		if err != nil {
			panic(err)
		}
		c, err := ln.Accept()
		if err != nil {
			panic(err)
		}
		side(w, "srv", "cli", c, pc)
	}
	cli.Start = func(w *dst.World) {
		pc, err := w.Net().ListenPacket("udp", "cli:9")
		if err != nil {
			panic(err)
		}
		c, err := w.Net().Dial("tcp", "srv:7")
		if err != nil {
			panic(err)
		}
		side(w, "cli", "srv", c, pc)
	}
	res := sim.Run(func(w *dst.World) {
		hist = check.NewHistory[netIn, netOut](w)
		srv.Boot()
		w.Sleep(time.Millisecond)
		cli.Boot()
		for done < 2 {
			w.Sleep(time.Millisecond)
		}
	})
	if res.Err != nil {
		t.Fatalf("seed %d: %v", seed, res.Err)
	}
	return hist.Ops(), sent, received
}

type udpAddr string

func (a udpAddr) Network() string { return "udp" }
func (a udpAddr) String() string  { return string(a) }

// Verifies: [net-linearizable]
// Fails if: for any of 200 schedules of a connection with two goroutines
// writing and two reading at each end at once (writes larger than the
// window, so they park), what the reads returned is not what a byte
// stream gives with the same Writes made one at a time in some order
// that respects which finished before which started: bytes of one Write
// inside another's, bytes lost, repeated or out of order, an EOF before
// the last byte or none after it. Or for two goroutines sending and two
// receiving on a UDP socket at each host: a datagram received that wasn't
// sent, received twice, or not whole (but for the buffer's cut); or, with
// no fault on, one never received. Or, the negative case, a connection
// whose Write is two Writes of half passes 50 schedules.
func TestNetLinearizable(t *testing.T) {
	seeds := uint64(200)
	if testing.Short() {
		seeds = 50
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		ops, sent, received := netHistory(t, seed, fault.Mix{}, nil)
		if res := check.Linearizable(netModel(), ops, check.Options{}); res.Verdict != check.Pass {
			t.Fatalf("seed %d: %v (%s): the network's results are not those of any order of these operations on a byte stream and a datagram socket\n%s", seed, res.Verdict, res.Partition, res.Explanation)
		}
		if sent != received {
			t.Fatalf("seed %d: %d datagrams sent, %d received, with no fault on", seed, sent, received)
		}
	}
	found := false
	for seed := uint64(1); seed <= 50 && !found; seed++ {
		ops, _, _ := netHistory(t, seed, fault.Mix{}, func(c net.Conn) net.Conn { return halves{c} })
		found = check.Linearizable(netModel(), ops, check.Options{}).Verdict == check.Violation
	}
	if !found {
		t.Fatal("a connection whose Write is two Writes of half passed 50 schedules: the test can't tell a Write that isn't whole")
	}
}

// halves is a connection whose Write is two.
type halves struct{ net.Conn }

func (c halves) CloseWrite() error { return dst.CloseWrite(c.Conn) }

func (c halves) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p[:len(p)/2])
	if err != nil {
		return n, err
	}
	m, err := c.Conn.Write(p[len(p)/2:])
	return n + m, err
}

// Verifies: [half-close]
// Fails if: after CloseWrite the peer doesn't read every byte written
// before it and then EOF, or can't write back, or this end can't read
// that, or its own Write succeeds; behind a partition, the peer sees the
// end before the heal, or not after it; after CloseRead a Read returns
// anything but EOF, or the peer's Writes (more than a window's worth)
// block or fail, or this end can't write; a kill of the process after
// its CloseWrite fails the run or leaves the peer without its EOF.
func TestHalfClose(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed, MaxTime: time.Minute, Net: simnet.Options{Window: 32}})
		srv, cli := sim.Machine("srv"), sim.Machine("cli")
		var failure string
		failf := func(format string, args ...any) {
			if failure == "" {
				failure = fmt.Sprintf(format, args...)
			}
		}
		stage := 0
		srv.Start = func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:7")
			if err != nil {
				panic(err)
			}
			// 1: read to the client's CloseWrite (sent behind a partition), answer.
			c, _ := ln.Accept()
			c.SetReadDeadline(w.Now().Add(20 * time.Millisecond))
			req, err := io.ReadAll(c)
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				failf("behind the partition the server's read ended with %q, %v; want a timeout", req, err)
			}
			stage = 1 // the main task heals now
			c.SetReadDeadline(time.Time{})
			rest, err := io.ReadAll(c)
			if req = append(req, rest...); err != nil || string(req) != "request" {
				failf("after the heal the server read %q, %v; want the request and EOF", req, err)
			}
			if _, err := c.Write([]byte("response")); err != nil {
				failf("the server's Write after the client's CloseWrite: %v", err)
			}
			c.Close()
			// 2: write more than a window to a peer that shut its reading.
			c, _ = ln.Accept()
			for stage < 2 {
				w.Sleep(time.Millisecond)
			}
			if n, err := c.Write(make([]byte, 200)); n != 200 || err != nil {
				failf("a Write of 200 bytes to a peer after its CloseRead: %d, %v", n, err)
			}
			got, err := io.ReadAll(c)
			if err != nil || string(got) != "still writing" {
				failf("the peer of a CloseRead read %q, %v", got, err)
			}
			c.Close()
			// 3: the client is killed after its CloseWrite.
			c, _ = ln.Accept()
			got, _ = io.ReadAll(c)
			if string(got) != "last words" {
				failf("from a client killed after CloseWrite the server read %q", got)
			}
			stage = 4
		}
		cli.Start = func(w *dst.World) {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				panic(err)
			}
			sim.SimNet().Block("cli", "srv")
			c.Write([]byte("request"))
			if err := dst.CloseWrite(c); err != nil {
				failf("CloseWrite: %v", err)
			}
			if _, err := c.Write([]byte("x")); !errors.Is(err, syscall.EPIPE) {
				failf("a Write after CloseWrite: %v; want EPIPE", err)
			}
			resp, err := io.ReadAll(c)
			if err != nil || string(resp) != "response" {
				failf("after its CloseWrite the client read %q, %v", resp, err)
			}
			c.Close()

			c, _ = w.Net().Dial("tcp", "srv:7")
			if err := dst.CloseRead(c); err != nil {
				failf("CloseRead: %v", err)
			}
			stage = 2
			if n, err := c.Read(make([]byte, 8)); n != 0 || err != io.EOF {
				failf("a Read after CloseRead: %d, %v", n, err)
			}
			w.Sleep(50 * time.Millisecond) // the server's 200 bytes arrive and are dropped
			if n, err := c.Read(make([]byte, 8)); n != 0 || err != io.EOF {
				failf("a Read after CloseRead, with bytes arrived: %d, %v", n, err)
			}
			c.Write([]byte("still writing"))
			c.Close()

			c, _ = w.Net().Dial("tcp", "srv:7")
			c.Write([]byte("last words"))
			dst.CloseWrite(c)
			stage = 3
			w.Sleep(time.Hour) // killed here
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			cli.Boot()
			for stage < 1 {
				w.Sleep(time.Millisecond)
			}
			sim.SimNet().Unblock("cli", "srv")
			for stage < 3 {
				w.Sleep(time.Millisecond)
			}
			cli.Kill()
			for stage < 4 {
				w.Sleep(time.Millisecond)
			}
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		if failure != "" {
			t.Fatalf("seed %d: %s", seed, failure)
		}
	}
}

// Verifies: [net-faults-within-bounds]
// Fails if: with every link slow and lossy and datagrams lost at 0.3, for
// any of 100 schedules of the connection and sockets of
// TestNetLinearizable: the connection is no longer a byte stream (a lost
// segment may only delay: no byte lost, repeated, out of order or made
// up), or a datagram is received that wasn't sent, or twice, or not
// whole (loss never duplicates and never damages). Against vacuity,
// datagrams must be lost in 50 or more of the schedules. Or, with
// duplication (link.udp-dup) on instead, no schedule of 50 receives a
// datagram twice: duplication comes from its own fault, and only from
// it.
func TestNetFaultsWithinBounds(t *testing.T) {
	lossy := injector.Exactly(fault.Mix{}, "link.udp-loss", 0.3)
	lossy = injector.Exactly(lossy, "link.lossy", 1, fault.Level(0.3, 0.3))
	lossy = injector.Exactly(lossy, "link.slow", 1, fault.Size(time.Millisecond, 5*time.Millisecond))
	lost := 0
	for seed := uint64(1); seed <= 100; seed++ {
		ops, sent, received := netHistory(t, seed, lossy, nil)
		if res := check.Linearizable(netModel(), ops, check.Options{}); res.Verdict != check.Pass {
			t.Fatalf("seed %d, slow and lossy links: %v (%s): beyond what loss and delay may do\n%s", seed, res.Verdict, res.Partition, res.Explanation)
		}
		if received > sent {
			t.Fatalf("seed %d: %d datagrams received, %d sent", seed, received, sent)
		}
		if received < sent {
			lost++
		}
	}
	if lost < 50 {
		t.Fatalf("vacuous: datagrams were lost in %d of 100 schedules", lost)
	}
	dup, twice := injector.Exactly(fault.Mix{}, "link.udp-dup", 0.5), false
	for seed := uint64(1); seed <= 50 && !twice; seed++ {
		ops, sent, received := netHistory(t, seed, dup, nil)
		twice = received > sent && check.Linearizable(netModel(), ops, check.Options{}).Verdict == check.Violation
	}
	if !twice {
		t.Fatal("with link.udp-dup at 0.5, no schedule of 50 received a datagram twice (and failed the model for it)")
	}
}
