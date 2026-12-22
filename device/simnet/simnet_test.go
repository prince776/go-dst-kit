package simnet_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// pair runs a server on machine "srv" that reads everything into got, and
// returns a client connection from machine "main".
func pair(sim *simworld.Sim, w *dst.World, got *[]byte, gotErr *error) net.Conn {
	srv := sim.Machine("srv")
	ln, err := srv.World.Net().Listen("tcp", "srv:7")
	if err != nil {
		panic(err)
	}
	srv.World.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			*gotErr = err
			return
		}
		*got, *gotErr = io.ReadAll(c)
	})
	c, err := w.Net().Dial("tcp", "srv:7")
	if err != nil {
		panic(err)
	}
	return c
}

// Verifies: [stream-is-exact]
// Fails if: bytes are reordered, duplicated or lost on a connection that
// wasn't reset, or a reset connection delivers anything but a prefix.
func TestStreamIsExact(t *testing.T) {
	resets := 0
	for seed := uint64(1); seed <= 200; seed++ {
		reset := seed%2 == 0
		opts := simworld.Options{Seed: seed, Net: simnet.Options{MinLatency: time.Microsecond, MeanLatency: 5 * time.Millisecond}}
		if reset {
			opts.Faults = injector.Exactly(fault.Mix{}, "link.reset", 0.02)
		}
		sim := simworld.New(opts)
		var got, sent []byte
		var gotErr, sendErr error
		res := sim.Run(func(w *dst.World) {
			c := pair(sim, w, &got, &gotErr)
			for i := range 200 {
				chunk := bytes.Repeat([]byte{byte(i)}, 1+w.Rand().IntN(9))
				if _, err := c.Write(chunk); err != nil {
					sendErr = err
					break
				}
				sent = append(sent, chunk...)
			}
			c.Close()
			w.Sleep(time.Second)
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		if sendErr != nil || gotErr != nil {
			resets++
			if !bytes.HasPrefix(sent, got) {
				t.Fatalf("seed %d: after a reset, received bytes aren't a prefix of what was sent", seed)
			}
			continue
		}
		if !bytes.Equal(got, sent) {
			t.Fatalf("seed %d: received %d bytes, sent %d (or out of order)", seed, len(got), len(sent))
		}
	}
	if resets == 0 {
		t.Fatal("ResetProb never reset a connection")
	}
}

// Verifies: [partition-stalls]
// Fails if: data crosses a partition, or isn't all delivered in order
// after Heal.
func TestPartitionStalls(t *testing.T) {
	for seed := uint64(1); seed <= 50; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed})
		var got []byte
		var gotErr error
		res := sim.Run(func(w *dst.World) {
			c := pair(sim, w, &got, &gotErr)
			c.Write([]byte("before "))
			w.Sleep(50 * time.Millisecond)
			sim.SimNet().Partition([]string{"main"}, []string{"srv"})
			c.Write([]byte("during "))
			w.Sleep(50 * time.Millisecond)
			if len(got) > 0 {
				panic("ReadAll returned during the partition")
			}
			sim.SimNet().Heal()
			c.Write([]byte("after"))
			c.Close()
			w.Sleep(time.Second)
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		if string(got) != "before during after" || gotErr != nil {
			t.Fatalf("seed %d: got %q, %v", seed, got, gotErr)
		}
	}
	// Negative: a partition really stops traffic (reads time out).
	sim := simworld.New(simworld.Options{Seed: 1})
	var timedOut bool
	sim.Run(func(w *dst.World) {
		srv := sim.Machine("srv")
		ln, _ := srv.World.Net().Listen("tcp", "srv:7")
		srv.World.Go(func() {
			c, _ := ln.Accept()
			c.SetReadDeadline(srv.World.Now().Add(100 * time.Millisecond))
			_, err := c.Read(make([]byte, 1))
			timedOut = errors.Is(err, osErrDeadline)
		})
		c, _ := w.Net().Dial("tcp", "srv:7")
		sim.SimNet().Partition([]string{"main"}, []string{"srv"})
		c.Write([]byte("x"))
		w.Sleep(time.Second)
	})
	if !timedOut {
		t.Fatal("a read across a partition didn't time out")
	}
}

var osErrDeadline = os.ErrDeadlineExceeded

// Verifies: [crash-is-silent]
// Fails if: a crashed machine's peer sees EOF or an error before the
// machine restarts, or doesn't see a reset after it restarts.
func TestCrashIsSilent(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 5})
	srv := sim.Machine("srv")
	srv.Start = func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "srv:7")
		if err != nil {
			panic(err)
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			w.Go(func() { io.Copy(io.Discard, c) })
		}
	}
	var whileDead, afterRestart error
	res := sim.Run(func(w *dst.World) {
		srv.Boot()
		w.Sleep(time.Millisecond)
		c, err := w.Net().Dial("tcp", "srv:7")
		if err != nil {
			panic(err)
		}
		srv.Crash()
		c.Write([]byte("into the void"))
		c.SetReadDeadline(w.Now().Add(100 * time.Millisecond))
		_, whileDead = c.Read(make([]byte, 1)) // must time out, not EOF
		srv.Restart()
		w.Sleep(10 * time.Millisecond)
		c.SetReadDeadline(time.Time{})
		c.Write([]byte("hello again"))
		_, afterRestart = c.Read(make([]byte, 1))
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if !errors.Is(whileDead, osErrDeadline) {
		t.Fatalf("while the peer was dead: %v, want a timeout", whileDead)
	}
	if !errors.Is(afterRestart, syscall.ECONNRESET) {
		t.Fatalf("after the peer restarted: %v, want a reset", afterRestart)
	}
}

// Verifies: [crash-is-silent]
// Fails if: the peer of a connection still waiting to be accepted hears
// anything when the listener's machine loses power, at once or (across a
// partition) after the Heal; its write once the machine is back isn't
// answered with a reset; or (negative) the same peer isn't reset when only
// the listener's process is killed.
func TestCrashIsSilentUnaccepted(t *testing.T) {
	for _, c := range []struct {
		name      string
		cut, kill bool
		want      error
	}{
		{"power loss", false, false, os.ErrDeadlineExceeded},
		{"power loss across a partition", true, false, os.ErrDeadlineExceeded},
		{"kill", false, true, syscall.ECONNRESET},
	} {
		sim := simworld.New(simworld.Options{Seed: 5})
		srv := sim.Machine("srv")
		srv.Start = func(w *dst.World) {
			if _, err := w.Net().Listen("tcp", "srv:7"); err != nil {
				panic(err)
			}
			w.Sleep(time.Hour) // never accepts
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(10 * time.Millisecond)
			conn, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				t.Errorf("%s: dial: %v", c.name, err)
				return
			}
			if c.cut {
				sim.SimNet().Block("main", "srv")
				sim.SimNet().Block("srv", "main")
			}
			if c.kill {
				srv.Kill()
			} else {
				srv.Crash()
			}
			w.Sleep(time.Second)
			sim.SimNet().Heal()
			conn.SetReadDeadline(w.Now().Add(10 * time.Second))
			if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, c.want) {
				t.Errorf("%s: read: %v, want %v", c.name, err, c.want)
			}
			if c.kill {
				return
			}
			srv.Restart()
			w.Sleep(10 * time.Millisecond)
			conn.SetReadDeadline(w.Now().Add(10 * time.Second))
			conn.Write([]byte("x"))
			if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, syscall.ECONNRESET) {
				t.Errorf("%s: after the restart: %v, want a reset", c.name, err)
			}
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
	}
}

// Verifies: [loopback-is-local]
// Fails if: a dial from another host connects to a listener bound to a
// loopback address, or isn't refused; a loopback UDP socket gets another
// host's datagram or can send to one; or (the negative) a process
// sharing the host can't reach them, or a listener bound to the host's
// name or the wildcard can't be dialed from another.
func TestLoopbackIsLocal(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 5})
	srv := sim.Machine("srv")
	local := []string{"localhost:1", "127.0.0.1:2", "[::1]:3"}
	open := []string{"srv:4", "0.0.0.0:5", ":6", "[::]:7"}
	peer := srv.AddProcess("peer", "/")
	var got []string
	ran := false
	srv.Start = func(w *dst.World) {
		for _, a := range append(local, open...) {
			ln, err := w.Net().Listen("tcp", a)
			if err != nil {
				panic(err)
			}
			w.Go(func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					c.Close()
				}
			})
		}
		pc, err := w.Net().ListenPacket("udp", "127.0.0.1:8")
		if err != nil {
			panic(err)
		}
		if _, err := pc.WriteTo([]byte("x"), strAddr("main:9")); !errors.Is(err, syscall.EINVAL) {
			t.Errorf("send from loopback to another host: %v, want EINVAL", err)
		}
		buf := make([]byte, 16)
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			got = append(got, string(buf[:n]))
		}
	}
	peer.Start = func(w *dst.World) {
		w.Sleep(10 * time.Millisecond)
		for _, a := range append(local, "srv:1", "srv:2") {
			c, err := w.Net().Dial("tcp", a)
			if err != nil {
				t.Errorf("a process of the host dialing %s: %v", a, err)
				continue
			}
			c.Close()
		}
		c, err := w.Net().Dial("udp", "localhost:8")
		if err != nil {
			panic(err)
		}
		c.Write([]byte("own"))
		ran = true
	}
	res := sim.Run(func(w *dst.World) {
		srv.Boot()
		peer.Boot()
		w.Sleep(time.Second)
		for port := 1; port <= 7; port++ {
			a := fmt.Sprintf("srv:%d", port)
			c, err := w.Net().Dial("tcp", a)
			if port <= len(local) && !errors.Is(err, syscall.ECONNREFUSED) {
				t.Errorf("another host dialing %s (loopback): %v, want refused", a, err)
			}
			if port > len(local) && err != nil {
				t.Errorf("another host dialing %s: %v", a, err)
			}
			if err == nil {
				c.Close()
			}
		}
		c, err := w.Net().Dial("udp", "srv:8")
		if err != nil {
			t.Fatal(err)
		}
		c.Write([]byte("remote"))
		w.Sleep(time.Second)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if !ran || !slices.Equal(got, []string{"own"}) {
		t.Errorf("the loopback socket received %q (peer ran: %v), want only %q", got, ran, "own")
	}
}

type strAddr string

func (strAddr) Network() string  { return "udp" }
func (a strAddr) String() string { return string(a) }

// Verifies: [kill-closes-sockets]
// Fails if: a killed process's peer doesn't read what it wrote and then
// EOF promptly, its next write isn't reset, or a dial isn't refused; or
// (the negative) a powered-off machine's peer sees anything but silence:
// EOF, a reset or a refusal instead of its read and dial timing out.
func TestKillClosesSockets(t *testing.T) {
	type result struct {
		got               string
		readErr, afterErr error
		afterWrite        error
		readTook          time.Duration
		dialErr           error
	}
	run := func(kill bool) result {
		sim := simworld.New(simworld.Options{Seed: 3})
		srv := sim.Machine("srv")
		wrote := false
		srv.Start = func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:7")
			if err != nil {
				panic(err)
			}
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				w.Go(func() {
					c.Write([]byte("greeting"))
					wrote = true
					io.Copy(io.Discard, c)
				})
			}
		}
		var r result
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			w.Sleep(time.Millisecond)
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				panic(err)
			}
			for !wrote {
				w.Sleep(10 * time.Microsecond)
			}
			if kill {
				srv.Kill() // the greeting is still in flight
			} else {
				srv.Crash()
			}
			start := w.Now()
			c.SetReadDeadline(start.Add(time.Second))
			var b []byte
			b, r.readErr = io.ReadAll(c)
			r.got, r.readTook = string(b), w.Now().Sub(start)
			c.SetReadDeadline(w.Now().Add(time.Second))
			c.Write([]byte("anyone there?"))
			w.Sleep(50 * time.Millisecond) // the reply's round trip
			_, r.afterErr = c.Read(make([]byte, 1))
			_, r.afterWrite = c.Write([]byte("x"))
			ctx, cancel := dst.WithTimeout(w, context.Background(), time.Second)
			defer cancel()
			_, r.dialErr = w.Net().DialContext(ctx, "tcp", "srv:7")
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return r
	}
	k := run(true)
	switch {
	case k.got != "greeting" || k.readErr != nil:
		t.Fatalf("kill: read %q, %v; want the greeting, then EOF", k.got, k.readErr)
	case k.readTook > 100*time.Millisecond:
		t.Fatalf("kill: EOF took %v, want it at once (a network latency)", k.readTook)
	case k.afterErr != io.EOF || !errors.Is(k.afterWrite, syscall.EPIPE):
		// The write drew a reset, which after the FIN changes nothing a
		// Read sees and makes a Write fail with EPIPE ([error-once]).
		t.Fatalf("kill: after a write past EOF, a read: %v, a write: %v; want EOF and EPIPE", k.afterErr, k.afterWrite)
	case !errors.Is(k.dialErr, syscall.ECONNREFUSED):
		t.Fatalf("kill: dial: %v, want connection refused", k.dialErr)
	}
	c := run(false)
	switch {
	case !errors.Is(c.readErr, osErrDeadline):
		t.Fatalf("power loss: read %q, %v; want silence until the deadline", c.got, c.readErr)
	case !errors.Is(c.afterErr, osErrDeadline):
		t.Fatalf("power loss: a later read: %v; want silence", c.afterErr)
	case c.dialErr == nil || errors.Is(c.dialErr, syscall.ECONNREFUSED):
		t.Fatalf("power loss: dial: %v; want it to time out", c.dialErr)
	}
}

// Verifies: [reset-keeps-received] [close-unread-resets]
// Fails if: closing with unread input never resets the connection, or a
// response written before the close isn't read whole before the reset's
// error (the reset must not destroy what had arrived).
func TestCloseWithUnreadInputResets(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		sim := simworld.New(simworld.Options{Seed: seed})
		srv := sim.Machine("srv")
		var got []byte
		var err error
		res := sim.Run(func(w *dst.World) {
			ln, _ := srv.World.Net().Listen("tcp", "srv:7")
			srv.World.Go(func() {
				c, _ := ln.Accept()
				c.Write([]byte("response"))
				srv.World.Sleep(20 * time.Millisecond) // the request has arrived
				c.Close()                              // without reading it
			})
			c, _ := w.Net().Dial("tcp", "srv:7")
			c.Write([]byte("request the server never reads"))
			w.Sleep(50 * time.Millisecond)
			got, err = io.ReadAll(c)
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		if !errors.Is(err, syscall.ECONNRESET) || string(got) != "response" {
			t.Fatalf("seed %d: read %q, %v; want the response, then a reset", seed, got, err)
		}
	}
}

// sendAll sends n chunks main→srv and returns what srv received, whether
// both ends were clean, and the time the transfer took.
func sendAll(t *testing.T, opts simworld.Options, n int) (sent, got []byte, ok bool, took time.Duration) {
	t.Helper()
	sim := simworld.New(opts)
	var gotErr, sendErr error
	res := sim.Run(func(w *dst.World) {
		start := w.Now()
		c := pair(sim, w, &got, &gotErr)
		for i := range n {
			chunk := bytes.Repeat([]byte{byte(i)}, 1+w.Rand().IntN(9))
			if _, err := c.Write(chunk); err != nil {
				sendErr = err
				break
			}
			sent = append(sent, chunk...)
		}
		c.Close()
		for got == nil && gotErr == nil {
			w.Sleep(time.Millisecond)
		}
		took = w.Since(start)
	})
	if res.Err != nil {
		t.Fatalf("seed %d: %v", opts.Seed, res.Err)
	}
	return sent, got, sendErr == nil && gotErr == nil, took
}

// Verifies: [loss-delays]
// Fails if: a lossy link loses, duplicates or reorders bytes, or (negative)
// doesn't delay the stream, or loses nothing at all.
func TestLossDelays(t *testing.T) {
	losses := 0
	var slower int
	for seed := uint64(1); seed <= 100; seed++ {
		base := simworld.Options{Seed: seed, Net: simnet.Options{MinLatency: time.Millisecond, MeanLatency: time.Millisecond}}
		lossy := base
		lossy.Faults = injector.Exactly(fault.Mix{}, "link.lossy", 1, fault.Level(0.2, 0.2))
		lossy.Hooks = &devenv.Hooks{Mark: func(e string) {
			if e == "link lost a segment" {
				losses++
			}
		}}
		sent, got, ok, took := sendAll(t, lossy, 100)
		if !ok || !bytes.Equal(got, sent) {
			t.Fatalf("seed %d: received %d bytes of %d (or out of order), clean %v", seed, len(got), len(sent), ok)
		}
		if _, _, _, plain := sendAll(t, base, 100); took > plain {
			slower++
		}
	}
	if losses == 0 || slower < 90 {
		t.Fatalf("%d segments lost; lossy transfers slower in %d of 100 seeds", losses, slower)
	}
}

// Verifies: [links-per-seed]
// Fails if: a link's behaviour depends on the traffic sent before it is
// first used, every link is alike when only some should be slow, or
// (negative) all seeds draw the same links; or Links unset changes a run.
func TestLinksPerSeed(t *testing.T) {
	opts := func(seed uint64) simworld.Options {
		m := injector.Exactly(fault.Mix{}, "link.slow", 0.5, fault.Size(25*time.Millisecond, 75*time.Millisecond))
		return simworld.Options{Seed: seed, Faults: injector.Exactly(m, "link.lossy", 0.5, fault.Level(0.1, 0.1))}
	}
	draw := func(seed uint64, warm bool) []time.Duration {
		sim := simworld.New(opts(seed))
		var out []time.Duration
		sim.Run(func(w *dst.World) {
			if warm { // traffic on another link first
				var got []byte
				var err error
				c := pair(sim, w, &got, &err)
				c.Write([]byte("warm"))
				c.Close()
				w.Sleep(time.Second)
			}
			for _, l := range [][2]string{{"a", "b"}, {"b", "a"}, {"a", "c"}, {"c", "a"}, {"b", "c"}, {"c", "b"}} {
				li := sim.SimNet().Link(l[0], l[1])
				out = append(out, li.Extra, time.Duration(li.Loss*1e6))
			}
		})
		return out
	}
	seen := map[string]bool{}
	mixed := false
	for seed := uint64(1); seed <= 20; seed++ {
		a, b := draw(seed, false), draw(seed, true)
		if fmt.Sprint(a) != fmt.Sprint(b) {
			t.Fatalf("seed %d: links depend on earlier traffic: %v vs %v", seed, a, b)
		}
		seen[fmt.Sprint(a)] = true
		slow := 0
		for i := 0; i < len(a); i += 2 {
			if a[i] > 0 {
				slow++
			}
		}
		mixed = mixed || (slow > 0 && slow < len(a)/2)
	}
	if len(seen) < 10 || !mixed {
		t.Fatalf("%d distinct link draws in 20 seeds, mixed slow and fast links in a seed: %v", len(seen), mixed)
	}
	// Links unset: the run is what it was.
	for seed := uint64(1); seed <= 20; seed++ {
		plain := simworld.Options{Seed: seed, Net: simnet.Options{MinLatency: time.Millisecond, MeanLatency: time.Millisecond}}
		zeroLinks := plain
		zeroLinks.Faults = injector.Exactly(fault.Mix{}, "link.slow", 0, fault.Size(time.Second, time.Second)) // no link has it
		_, _, _, a := sendAll(t, plain, 50)
		_, _, _, b := sendAll(t, zeroLinks, 50)
		if a != b {
			t.Fatalf("seed %d: Links with zero shares changed the run (%v vs %v)", seed, a, b)
		}
	}
}

// Verifies: [heal-may-reset]
// Fails if: with HealResetProb 1 a connection that crossed a partition
// survives the heal, or one that didn't cross is reset; or with 0 one is
// reset.
func TestHealMayReset(t *testing.T) {
	run := func(prob float64) (crossErr, sameSideErr error) {
		sim := simworld.New(simworld.Options{Seed: 1, Faults: injector.Exactly(fault.Mix{}, "link.heal-reset", prob)})
		sim.Run(func(w *dst.World) {
			srv := sim.Machine("srv")
			ln, _ := srv.World.Net().Listen("tcp", "srv:7")
			srv.World.Go(func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					srv.World.Go(func() { io.Copy(c, c) })
				}
			})
			peer := sim.Machine("peer") // on main's side of the cut
			pln, _ := peer.World.Net().Listen("tcp", "peer:7")
			peer.World.Go(func() {
				c, _ := pln.Accept()
				io.Copy(c, c)
			})
			cross, _ := w.Net().Dial("tcp", "srv:7")
			same, _ := w.Net().Dial("tcp", "peer:7")
			sim.SimNet().Partition([]string{"main", "peer"}, []string{"srv"})
			w.Sleep(50 * time.Millisecond)
			sim.SimNet().Heal()
			buf := make([]byte, 2)
			_, crossErr = cross.Write([]byte("hi"))
			if crossErr == nil {
				_, crossErr = io.ReadFull(cross, buf)
			}
			_, sameSideErr = same.Write([]byte("hi"))
			if sameSideErr == nil {
				_, sameSideErr = io.ReadFull(same, buf)
			}
		})
		return
	}
	if c, s := run(1); !errors.Is(c, syscall.ECONNRESET) || s != nil {
		t.Fatalf("HealResetProb 1: crossing connection %v (want a reset), same side %v (want none)", c, s)
	}
	if c, s := run(0); c != nil || s != nil {
		t.Fatalf("HealResetProb 0: crossing %v, same side %v (want both fine)", c, s)
	}
}

// Verifies: [ip-hosts]
// Fails if: a machine named by an IP has a listener, connection or socket
// address that isn't the net package's type with its IP and port, or
// dialing or sending to that IP doesn't reach it; or (the negative) a
// machine named otherwise gets *net.TCPAddr or *net.UDPAddr addresses.
func TestIPHosts(t *testing.T) {
	check := func(srvName, cliName string, wantIP bool) {
		t.Helper()
		sim := simworld.New(simworld.Options{Seed: 1})
		srv := sim.AddMachine(srvName, simworld.MachineOptions{})
		cli := sim.AddMachine(cliName, simworld.MachineOptions{})
		var errs []string
		fail := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }
		isIP := func(what string, a net.Addr, port int) {
			var ip net.IP
			var p int
			switch v := a.(type) {
			case *net.TCPAddr:
				ip, p = v.IP, v.Port
			case *net.UDPAddr:
				ip, p = v.IP, v.Port
			default:
				if wantIP {
					fail("%s: %T %v, want a net package address", what, a, a)
				}
				return
			}
			if !wantIP {
				fail("%s: %T for a host not named by an IP", what, a)
				return
			}
			host, _, _ := net.SplitHostPort(a.String())
			if ip.String() != host || (port != 0 && p != port) {
				fail("%s: %v (IP %v, port %d), want port %d", what, a, ip, p, port)
			}
		}
		var gotTCP, gotUDP bool
		srv.Start = func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", net.JoinHostPort(srvName, "7"))
			if err != nil {
				fail("listen: %v", err)
				return
			}
			if _, ok := ln.Addr().(*net.TCPAddr); ok != wantIP {
				fail("listener address %T", ln.Addr())
			}
			isIP("listener", ln.Addr(), 7)
			pc, err := w.Net().ListenPacket("udp", net.JoinHostPort(srvName, "8"))
			if err != nil {
				fail("listen udp: %v", err)
				return
			}
			isIP("udp socket", pc.LocalAddr(), 8)
			w.Go(func() {
				buf := make([]byte, 8)
				_, from, err := pc.ReadFrom(buf)
				if err == nil {
					gotUDP = true
					isIP("datagram source", from, 9)
				}
			})
			c, err := ln.Accept()
			if err != nil {
				return
			}
			gotTCP = true
			isIP("accepted local", c.LocalAddr(), 7)
			isIP("accepted remote", c.RemoteAddr(), 0)
		}
		cli.Start = func(w *dst.World) {
			c, err := w.Net().Dial("tcp", net.JoinHostPort(srvName, "7"))
			if err != nil {
				fail("dial: %v", err)
				return
			}
			isIP("dialed remote", c.RemoteAddr(), 7)
			isIP("dialed local", c.LocalAddr(), 0)
			pc, _ := w.Net().ListenPacket("udp", net.JoinHostPort(cliName, "9"))
			var to net.Addr = &net.UDPAddr{IP: net.ParseIP(srvName), Port: 8}
			if !wantIP {
				to = udpTo(net.JoinHostPort(srvName, "8"))
			}
			pc.WriteTo([]byte("hi"), to)
			cu, err := w.Net().Dial("udp", net.JoinHostPort(srvName, "8"))
			if err == nil {
				isIP("connected udp peer", cu.RemoteAddr(), 8)
			}
		}
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			cli.Boot()
			w.Sleep(time.Second)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		if !gotTCP || !gotUDP {
			errs = append(errs, fmt.Sprintf("reached by TCP %v, by UDP %v", gotTCP, gotUDP))
		}
		if len(errs) > 0 {
			t.Errorf("%s and %s: %v", srvName, cliName, errs)
		}
	}
	check("10.0.0.1", "10.0.0.2", true)
	check("fd00::1", "fd00::2", true)
	check("srv", "cli", false)
}

type udpTo string

func (a udpTo) Network() string { return "udp" }
func (a udpTo) String() string  { return string(a) }

// Verifies: [kill-closes-sockets]
// Fails if: a dial held by a partition connects after its process was
// killed (the listener accepts a socket of a dead process, whose peer
// would never see a FIN); or (the negative) the same dial doesn't
// connect when its process lives.
func TestDeadDialerNeverConnects(t *testing.T) {
	run := func(kill bool) int {
		sim := simworld.New(simworld.Options{Seed: 3})
		srv, cli := sim.Machine("srv"), sim.Machine("cli")
		accepted := 0
		srv.Start = func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:7")
			if err != nil {
				panic(err)
			}
			for {
				if _, err := ln.Accept(); err != nil {
					return
				}
				accepted++
			}
		}
		cli.Start = func(w *dst.World) { w.Net().Dial("tcp", "srv:7") }
		res := sim.Run(func(w *dst.World) {
			srv.Boot()
			sim.Net.Block("cli", "srv")
			cli.Boot()
			w.Sleep(10 * time.Millisecond) // the dial is held by the partition
			if kill {
				cli.Kill()
			}
			sim.Net.Heal()
			w.Sleep(2 * time.Second) // past the SYN's first retransmission
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return accepted
	}
	if n := run(false); n != 1 {
		t.Fatalf("a living dialer's held dial: %d accepted, want 1", n)
	}
	if n := run(true); n != 0 {
		t.Fatalf("a killed dialer's held dial: %d accepted, want 0", n)
	}
}
