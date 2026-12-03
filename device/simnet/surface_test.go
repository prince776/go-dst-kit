package simnet_test

import (
	"net"
	"reflect"
	"slices"
	"sort"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// checkedBy says what holds each method of the network surface to the
// operating system's: a part of the timing-free script
// (TestNetIsTheModel), the linearizability test, or a case of the
// contract suite (device/devicetest, run on real loopback and here).
var checkedBy = map[string]string{
	"Net.Listen": "script", "Net.Dial": "script", "Net.ListenPacket": "script", "Net.DialContext": "contract: net/dial-timeout",
	"Conn.Read": "script", "Conn.Write": "script", "Conn.Close": "script", "Conn.CloseWrite": "script", "Conn.CloseRead": "script",
	"Conn.SetReadDeadline": "script", "Conn.SetDeadline": simOnly, "Conn.SetWriteDeadline": simOnly,
	"Conn.LocalAddr": simOnly, "Conn.RemoteAddr": simOnly,
	"Listener.Accept": "script", "Listener.Close": "script", "Listener.Addr": "script",
	"PacketConn.ReadFrom": "script", "PacketConn.WriteTo": "script", "PacketConn.Close": "script", "PacketConn.LocalAddr": "script",
	"PacketConn.SetReadDeadline": "script", "PacketConn.SetDeadline": simOnly, "PacketConn.SetWriteDeadline": simOnly,
}

// simOnly marks a method nothing compares with the operating system's:
// simnet's own tests are all that check it.
const simOnly = "not compared with the operating system"

// missing are the methods the standard library's types have and the
// simulated ones don't: a program that calls one (through a type
// assertion: a World's Net returns the interfaces) can't in a simulation.
// Each is a gap in what the simulation can stand in for.
var missing = map[string]string{
	"Conn.File": "no file descriptor", "Conn.SyscallConn": "no file descriptor",
	"Conn.SetNoDelay": "no Nagle delay is modelled: nothing to switch", "Conn.SetLinger": "Close's unsent data is always sent",
	"Conn.SetKeepAlive": "no keep-alive probes are modelled", "Conn.SetKeepAlivePeriod": "as SetKeepAlive", "Conn.SetKeepAliveConfig": "as SetKeepAlive",
	"Conn.SetReadBuffer": "the window is Options.Window", "Conn.SetWriteBuffer": "the window is Options.Window",
	"Conn.ReadFrom": "io.Copy's fast path; Write does the same", "Conn.WriteTo": "io.Copy's fast path; Read does the same",
	"Conn.MultipathTCP": "not modelled",
	"Listener.File":     "no file descriptor", "Listener.SyscallConn": "no file descriptor",
	"Listener.AcceptTCP": "returns *net.TCPConn, which a simulated connection isn't", "Listener.SetDeadline": "Accept has no deadline here",
	"PacketConn.File": "no file descriptor", "PacketConn.SyscallConn": "no file descriptor",
	"PacketConn.Read": "a connected socket's (Dial \"udp\"), which has it", "PacketConn.Write": "a connected socket's (Dial \"udp\"), which has it", "PacketConn.RemoteAddr": "a connected socket's, which has it",
	"PacketConn.ReadFromUDP": "typed forms of ReadFrom", "PacketConn.ReadFromUDPAddrPort": "typed forms of ReadFrom", "PacketConn.ReadMsgUDP": "out-of-band data isn't modelled", "PacketConn.ReadMsgUDPAddrPort": "as ReadMsgUDP",
	"PacketConn.WriteToUDP": "typed forms of WriteTo", "PacketConn.WriteToUDPAddrPort": "typed forms of WriteTo", "PacketConn.WriteMsgUDP": "as ReadMsgUDP", "PacketConn.WriteMsgUDPAddrPort": "as ReadMsgUDP",
	"PacketConn.SetReadBuffer": "no socket buffer size is modelled", "PacketConn.SetWriteBuffer": "no socket buffer size is modelled",
}

func methods(t reflect.Type) []string {
	var out []string
	for i := range t.NumMethod() {
		out = append(out, t.Method(i).Name)
	}
	return out
}

// Verifies: [net-surface-accounted]
// Fails if: a method of *net.TCPConn, *net.TCPListener or *net.UDPConn
// that the simulated connection, listener or socket has isn't named with
// what checks it against the operating system, or one it lacks isn't
// listed as missing with why (a method added to either side, unaccounted
// for); a method of dst.Net isn't named; or either list names a method
// that isn't there, or is on the wrong side.
func TestNetSurfaceAccountedFor(t *testing.T) {
	var conn net.Conn
	var ln net.Listener
	var pc net.PacketConn
	res := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		ln, _ = w.Net().Listen("tcp", "localhost:0")
		w.Go(func() { ln.Accept() })
		conn, _ = w.Net().Dial("tcp", ln.Addr().String())
		pc, _ = w.Net().ListenPacket("udp", "localhost:0")
	})
	if res.Err != nil || conn == nil || ln == nil || pc == nil {
		t.Fatalf("no simulated sockets: %v", res.Err)
	}
	accounted := map[string]bool{}
	for _, side := range []struct {
		name     string
		std, sim reflect.Type
	}{
		{"Conn", reflect.TypeFor[*net.TCPConn](), reflect.TypeOf(conn)},
		{"Listener", reflect.TypeFor[*net.TCPListener](), reflect.TypeOf(ln)},
		{"PacketConn", reflect.TypeFor[*net.UDPConn](), reflect.TypeOf(pc)},
		{"Net", reflect.TypeFor[dst.Net](), reflect.TypeFor[dst.Net]()},
	} {
		has := methods(side.sim)
		for _, m := range methods(side.std) {
			name := side.name + "." + m
			accounted[name] = true
			switch inSim := slices.Contains(has, m); {
			case inSim && checkedBy[name] == "":
				t.Errorf("%s: the simulated type has it; say in checkedBy what holds it to the operating system's (and take it out of missing)", name)
			case inSim && missing[name] != "":
				t.Errorf("%s is listed as missing, and the simulated type has it", name)
			case !inSim && missing[name] == "":
				t.Errorf("%s: %v has it and the simulated type doesn't; list it in missing with why, or add it", name, side.std)
			case !inSim && checkedBy[name] != "":
				t.Errorf("%s is in checkedBy, and the simulated type doesn't have it", name)
			}
		}
	}
	var stale []string
	for name := range checkedBy {
		if !accounted[name] {
			stale = append(stale, name)
		}
	}
	for name := range missing {
		if !accounted[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("listed, and no method of the standard library's types: %v", stale)
	}
}
