package simnet_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [socket-options], [accept-deadline], [ip-hosts]
// Fails if: between two simulated hosts named by IP literals, a datagram
// sent with dst.WriteToUDP or WriteToUDPAddrPort doesn't arrive, or
// dst.ReadFromUDP and ReadFromUDPAddrPort don't name the sender by its IP
// and port; between hosts with names, a typed read doesn't say
// dst.ErrHostNotIP (with the datagram); an Accept past the listener's
// deadline doesn't time out at that simulated time, or one before it
// misses a connection; a Close after SetLinger(0) lets the peer read to
// EOF (not ECONNRESET), or delivers what was written and unread before
// it; or SetNoDelay, SetReadBuffer or SetWriteBuffer fail on an open
// socket or succeed on a closed one.
func TestSocketMethods(t *testing.T) {
	for seed := uint64(1); seed <= 10; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed, MaxTime: time.Minute})
		var failure string
		check := func(ok bool, what string, args ...any) {
			if !ok && failure == "" {
				failure = what
				for _, a := range args {
					failure += " " + toString(a)
				}
			}
		}
		a, b, named := sim.Machine("10.0.0.1"), sim.Machine("10.0.0.2"), sim.Machine("named")
		res := sim.Run(func(w *dst.World) {
			pa, err := a.World.Net().ListenPacket("udp", "10.0.0.1:7")
			check(err == nil, "listen", err)
			pb, _ := b.World.Net().ListenPacket("udp", "10.0.0.2:7")
			pn, _ := named.World.Net().ListenPacket("udp", "named:7")
			to := netip.MustParseAddrPort("10.0.0.2:7")
			n, err := dst.WriteToUDP(pa, []byte("one"), net.UDPAddrFromAddrPort(to))
			check(n == 3 && err == nil, "WriteToUDP", n, err)
			buf := make([]byte, 8)
			pb.SetReadDeadline(w.Now().Add(time.Second))
			n, from, err := dst.ReadFromUDP(pb, buf)
			check(err == nil && string(buf[:n]) == "one" && from != nil && from.String() == "10.0.0.1:7", "ReadFromUDP", string(buf[:n]), from, err)
			n, err = dst.WriteToUDPAddrPort(pb, []byte("two"), netip.MustParseAddrPort("10.0.0.1:7"))
			check(n == 3 && err == nil, "WriteToUDPAddrPort", n, err)
			pa.SetReadDeadline(w.Now().Add(time.Second))
			n, ap, err := dst.ReadFromUDPAddrPort(pa, buf)
			check(err == nil && string(buf[:n]) == "two" && ap == to, "ReadFromUDPAddrPort", string(buf[:n]), ap, err)
			// A host with a name has no IP to give.
			pn.WriteTo([]byte("hey"), pa.LocalAddr())
			pa.SetReadDeadline(w.Now().Add(time.Second))
			n, from, err = dst.ReadFromUDP(pa, buf)
			check(errors.Is(err, dst.ErrHostNotIP) && from == nil && string(buf[:n]) == "hey", "ReadFromUDP from a named host", string(buf[:n]), from, err)

			// The listener's deadline, in simulated time.
			ln, _ := b.World.Net().Listen("tcp", "10.0.0.2:8")
			start := w.Now()
			check(dst.SetAcceptDeadline(ln, start.Add(30*time.Millisecond)) == nil, "SetAcceptDeadline")
			_, err = ln.Accept()
			check(errors.Is(err, os.ErrDeadlineExceeded) && w.Since(start) == 30*time.Millisecond, "Accept past the deadline", err, w.Since(start))
			check(dst.SetAcceptDeadline(ln, w.Now().Add(time.Second)) == nil, "SetAcceptDeadline again")
			a.World.Go(func() {
				c, err := a.World.Net().Dial("tcp", "10.0.0.2:8")
				check(err == nil, "dial", err)
				if err != nil {
					return
				}
				check(dst.SetNoDelay(c, true) == nil && dst.SetReadBuffer(c, 4096) == nil && dst.SetWriteBuffer(c, 4096) == nil, "options on an open connection")
				c.Write([]byte("never read"))
				check(dst.SetLinger(c, 0) == nil, "SetLinger(0)")
				a.World.Sleep(50 * time.Millisecond) // the bytes arrive
				c.Close()
				check(dst.SetNoDelay(c, true) != nil && dst.SetLinger(c, 0) != nil && dst.SetReadBuffer(c, 1) != nil, "options on a closed connection succeeded")
			})
			c, err := ln.Accept()
			check(err == nil, "Accept before the deadline", err)
			if err != nil {
				return
			}
			w.Sleep(200 * time.Millisecond) // the client has written and closed
			all, err := io.ReadAll(c)
			check(string(all) == "never read" && errors.Is(err, syscall.ECONNRESET), "reading after the peer's Close with SetLinger(0): want what it wrote, then a reset", string(all), err)
			check(dst.SetReadBuffer(pa, 4096) == nil && dst.SetWriteBuffer(pa, 4096) == nil, "buffer sizes on an open socket")
			pa.Close()
			check(dst.SetReadBuffer(pa, 4096) != nil, "SetReadBuffer on a closed socket succeeded")
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		if failure != "" {
			t.Fatalf("seed %d: %s", seed, failure)
		}
	}
}

func toString(v any) string { return fmt.Sprint(v) }
