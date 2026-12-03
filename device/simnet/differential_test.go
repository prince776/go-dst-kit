package simnet_test

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

// sockScript is a random sequence of socket operations whose results
// don't depend on timing, with the result a network must give for each:
// one TCP connection between ends 0 and 1, and a UDP socket at each.
// It is the reference: both the operating system's loopback and the
// simulated network are held to it (TestNetIsTheModel).
//
// What it leaves out, because real TCP's answer depends on timing or
// platform: a Write to a peer that has closed or shut its reading; a
// Close with unread input; a Read after CloseRead once the peer has
// written; a second CloseWrite; CloseWrite or CloseRead once the peer has
// closed (macOS says the socket is not connected), or CloseRead once it
// has shut its writing; more than one datagram in flight to a socket.
type sockScript struct {
	intN func(int) int
	// per end
	closed, wshut, rshut [2]bool
	unread               [2]string // bytes written to this end and not read
	gram                 [2]string // the datagram in flight to this end's socket ("" for none)
	wrote                int
}

type sockOp struct {
	kind string // write, read, closewrite, closeread, close, send, recv
	end  int
	data string
	n    int
	want string // the result: "ok", "ok DATA", "EOF", "timeout", "closed", "EPIPE"
}

func (op sockOp) String() string {
	return fmt.Sprintf("%s at end %d (%q, n=%d)", op.kind, op.end, op.data, op.n)
}

// next is the script's next operation and the result a network gives.
func (s *sockScript) next() sockOp {
	for {
		x := s.intN(2)
		y := 1 - x
		switch k := s.intN(100); {
		case k < 30: // write
			if s.closed[x] {
				return sockOp{kind: "write", end: x, data: "z", want: "closed"}
			}
			if s.wshut[x] {
				return sockOp{kind: "write", end: x, data: "z", want: "EPIPE"}
			}
			if s.closed[y] || s.rshut[y] {
				continue
			}
			s.wrote++
			data := fmt.Sprintf("[%d%s]", s.wrote, strings.Repeat("w", s.intN(12)))
			s.unread[y] += data
			return sockOp{kind: "write", end: x, data: data, want: "ok"}
		case k < 62: // read
			switch {
			case s.closed[x]:
				return sockOp{kind: "read", end: x, n: 4, want: "closed"}
			case s.rshut[x]:
				return sockOp{kind: "read", end: x, n: 4, want: "EOF"}
			case s.unread[x] != "":
				n := 1 + s.intN(len(s.unread[x]))
				data := s.unread[x][:n]
				s.unread[x] = s.unread[x][n:]
				return sockOp{kind: "read", end: x, n: n, want: "ok " + data}
			case s.closed[y] || s.wshut[y]:
				return sockOp{kind: "read", end: x, n: 4, want: "EOF"}
			}
			return sockOp{kind: "read", end: x, n: 4, want: "timeout"}
		case k < 68:
			if s.closed[x] {
				return sockOp{kind: "closewrite", end: x, want: "closed"}
			}
			if s.wshut[x] || s.closed[y] {
				continue
			}
			s.wshut[x] = true
			return sockOp{kind: "closewrite", end: x, want: "ok"}
		case k < 72:
			if s.closed[x] {
				return sockOp{kind: "closeread", end: x, want: "closed"}
			}
			if s.rshut[x] || s.unread[x] != "" || s.closed[y] || s.wshut[y] {
				continue
			}
			s.rshut[x] = true
			return sockOp{kind: "closeread", end: x, want: "ok"}
		case k < 76:
			if s.closed[x] {
				return sockOp{kind: "close", end: x, want: "closed"}
			}
			if s.unread[x] != "" {
				continue
			}
			s.closed[x] = true
			return sockOp{kind: "close", end: x, want: "ok"}
		case k < 88: // send a datagram to the other socket
			if s.gram[y] != "" {
				continue
			}
			s.wrote++
			s.gram[y] = fmt.Sprintf("{%d%s}", s.wrote, strings.Repeat("g", s.intN(10)))
			return sockOp{kind: "send", end: x, data: s.gram[y], want: "ok"}
		default: // receive, into a buffer that may be too small
			if s.gram[x] == "" {
				return sockOp{kind: "recv", end: x, n: 8, want: "timeout"}
			}
			n := 2 + s.intN(14)
			data := s.gram[x][:min(n, len(s.gram[x]))]
			s.gram[x] = ""
			return sockOp{kind: "recv", end: x, n: n, want: "ok " + data}
		}
	}
}

func sockErr(err error) string {
	switch {
	case err == nil:
		return "ok"
	case err == io.EOF:
		return "EOF"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "timeout"
	case errors.Is(err, net.ErrClosed):
		return "closed"
	case errors.Is(err, syscall.EPIPE):
		return "EPIPE"
	}
	return err.Error()
}

// runSockScript runs steps operations of a script in w and returns where
// the network's result isn't the script's.
func runSockScript(w *dst.World, intN func(int) int, steps int, seen map[string]int) error {
	ln, err := w.Net().Listen("tcp", "localhost:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	var conns [2]net.Conn
	accepted := dst.MakeChan[net.Conn](w, 1)
	w.Go(func() {
		c, _ := ln.Accept()
		accepted.Send(c)
	})
	if conns[0], err = w.Net().Dial("tcp", ln.Addr().String()); err != nil {
		return err
	}
	conns[1], _ = accepted.Recv()
	var socks [2]net.PacketConn
	for i := range socks {
		if socks[i], err = w.Net().ListenPacket("udp", "localhost:0"); err != nil {
			return err
		}
		defer socks[i].Close()
	}
	defer conns[0].Close()
	defer conns[1].Close()
	s := &sockScript{intN: intN}
	var trace []string
	for range steps {
		op := s.next()
		c, pc := conns[op.end], socks[op.end]
		got := ""
		switch op.kind {
		case "write":
			c.SetWriteDeadline(w.Now().Add(10 * time.Second))
			n, err := c.Write([]byte(op.data))
			if got = sockErr(err); err == nil && n != len(op.data) {
				got = fmt.Sprintf("wrote %d of %d", n, len(op.data))
			}
		case "read":
			p := make([]byte, op.n)
			// Bytes or the end are on their way: 10s is "never came",
			// reported with the script so far, where a Read with no
			// deadline would hang the test.
			wait := 10 * time.Second
			if op.want == "timeout" {
				wait = 20 * time.Millisecond
			}
			c.SetReadDeadline(w.Now().Add(wait))
			n, err := io.ReadFull(c, p)
			c.SetReadDeadline(time.Time{})
			if got = sockErr(err); err == nil {
				got = "ok " + string(p[:n])
			}
		case "closewrite":
			got = sockErr(dst.CloseWrite(c))
		case "closeread":
			got = sockErr(dst.CloseRead(c))
		case "close":
			got = sockErr(c.Close())
		case "send":
			n, err := pc.WriteTo([]byte(op.data), socks[1-op.end].LocalAddr())
			if got = sockErr(err); err == nil && n != len(op.data) {
				got = fmt.Sprintf("sent %d of %d", n, len(op.data))
			}
		case "recv":
			p := make([]byte, op.n)
			wait := 10 * time.Second // it is on its way
			if op.want == "timeout" {
				wait = 20 * time.Millisecond
			}
			pc.SetReadDeadline(w.Now().Add(wait))
			n, _, err := pc.ReadFrom(p)
			if got = sockErr(err); err == nil {
				got = "ok " + string(p[:n])
			}
		}
		trace = append(trace, fmt.Sprintf("%s -> %s", op, got))
		if got != op.want {
			return fmt.Errorf("%s returned %q, want %q, after:\n  %s", op, got, op.want, strings.Join(trace[max(0, len(trace)-20):], "\n  "))
		}
		if seen != nil {
			seen[op.kind+" "+strings.Fields(op.want)[0]]++
		}
	}
	return nil
}

// Verifies: [net-behaves-like-os]
// Fails if: for any of 15 random scripts of 60 socket operations on the
// operating system's loopback (Write, Read, CloseWrite, CloseRead and
// Close on a TCP connection's two ends, a datagram sent and received
// between two UDP sockets, into buffers that may be too small), or any of
// 300 on the simulated network, a result isn't the script's: the bytes
// read, EOF, a timeout, "closed", EPIPE. The script (sockScript) keeps to
// what doesn't depend on timing. Against vacuity: each kind of result
// must come up 10 times in the simulated runs.
func TestNetIsTheModel(t *testing.T) {
	for seed := uint64(1); seed <= 15; seed++ {
		r := rand.New(rand.NewPCG(seed, 3))
		if err := runSockScript(realworld.Default(), r.IntN, 60, nil); err != nil {
			t.Fatalf("seed %d, the operating system's loopback: %v", seed, err)
		}
	}
	seen := map[string]int{}
	for seed := uint64(1); seed <= 300; seed++ {
		var err error
		res := simworld.Run(simworld.Options{Seed: seed, MaxTime: time.Hour}, func(w *dst.World) {
			err = runSockScript(w, w.Rand().IntN, 60, seen)
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		if err != nil {
			t.Fatalf("seed %d, the simulated network: %v", seed, err)
		}
	}
	for _, want := range []string{"write ok", "write closed", "write EPIPE", "read ok", "read EOF", "read timeout", "read closed",
		"closewrite ok", "closewrite closed", "closeread ok", "closeread closed", "close ok", "close closed", "send ok", "recv ok", "recv timeout"} {
		if seen[want] < 10 {
			t.Errorf("%q came up %d times in the simulated runs; want 10 or more", want, seen[want])
		}
	}
}
