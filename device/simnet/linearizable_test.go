package simnet_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/check"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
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
// client closing once all is read, and the server reading the end), and a UDP socket at
// each host with two goroutines sending to the other and two receiving.
// It returns every operation and what it returned, and the datagrams
// sent and received.
func netHistory(t *testing.T, seed uint64, wrap func(net.Conn) net.Conn) (ops []check.Op[netIn, netOut], sent, received int) {
	t.Helper()
	sim := simworld.New(simworld.Options{Seed: seed, Net: simnet.Options{Window: 32}})
	srv, cli := sim.Machine("srv"), sim.Machine("cli")
	var hist *check.History[netIn, netOut]
	done := 0
	client := 0
	ended := map[string]int{} // the writers' last bytes each side has read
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
				for i := range 5 {
					data := fmt.Sprintf("<%s%d.%d%s>", me, g, i, strings.Repeat("x", r.IntN(55)))
					if i == 4 {
						data = "$" // the writer's last
					}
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
					// Both writers' last bytes read: wake the other reader.
					if ended[me] += strings.Count(out.Data, "$"); ended[me] == 2 {
						c.SetReadDeadline(w.Now())
					}
					if out.Err != "" || ended[me] == 2 {
						return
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
		writers.Wait()
		all.Wait()
		// Then the client closes, and the server reads the end.
		client++
		if me == "cli" {
			do(client, netIn{Kind: "close", Chan: "cli>srv"}, func() netOut { return netOut{Err: netErr(c.Close())} })
		} else {
			c.SetReadDeadline(time.Time{})
			do(client, netIn{Kind: "read", Chan: "cli>srv", N: 8}, func() netOut {
				p := make([]byte, 8)
				got, err := c.Read(p)
				return netOut{Data: string(p[:got]), Err: netErr(err)}
			})
		}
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
		ops, sent, received := netHistory(t, seed, nil)
		if res := check.Linearizable(netModel(), ops, check.Options{}); res.Verdict != check.Pass {
			t.Fatalf("seed %d: %v (%s): the network's results are not those of any order of these operations on a byte stream and a datagram socket\n%s", seed, res.Verdict, res.Partition, res.Explanation)
		}
		if sent != received {
			t.Fatalf("seed %d: %d datagrams sent, %d received, with no fault on", seed, sent, received)
		}
	}
	found := false
	for seed := uint64(1); seed <= 50 && !found; seed++ {
		ops, _, _ := netHistory(t, seed, func(c net.Conn) net.Conn { return halves{c} })
		found = check.Linearizable(netModel(), ops, check.Options{}).Verdict == check.Violation
	}
	if !found {
		t.Fatal("a connection whose Write is two Writes of half passed 50 schedules: the test can't tell a Write that isn't whole")
	}
}

// halves is a connection whose Write is two.
type halves struct{ net.Conn }

func (c halves) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p[:len(p)/2])
	if err != nil {
		return n, err
	}
	m, err := c.Conn.Write(p[len(p)/2:])
	return n + m, err
}
