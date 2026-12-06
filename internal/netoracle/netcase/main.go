// Command netcase runs the network oracle's cases (tools/oracle/net): the
// same code, written against *dst.World, once on the simulated network
// and once on a real kernel, between two network namespaces that run.sh
// sets up. Each case prints what its client saw, one line per event,
// with when (seconds after the case's own zero), so the two can be
// compared line by line.
//
//	netcase list                       the cases, one per line
//	netcase sim CASE                   run CASE on simnet, print its lines
//	netcase client CASE ADDR           the client, on the real kernel (in
//	                                   the namespace "a"); faults run as
//	                                   $NETCASE_ACT ACTION
//	netcase server MODE ADDR           the server, on the real kernel (in
//	                                   the namespace "b")
//	netcase compare OUTDIR CASE...     the results table: a case's simnet
//	                                   lines against its kernel ones, and
//	                                   whether they agree
package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

// A netCase is one scenario: the server's mode, and the client's steps.
// The client dials the server, which greets with one byte, reads it (the
// exchange; the case's zero), then runs steps.
type netCase struct {
	name, about string
	server      string // the server's mode (serve)
	steps       func(c *client)
}

// client is what a case's steps use: the connection, the faults, and
// the lines they print.
type client struct {
	w     *dst.World
	conn  net.Conn
	addr  string
	zero  time.Time
	act   func(action string)
	lines []string
}

func (c *client) at() float64 { return c.w.Since(c.zero).Seconds() }

func (c *client) say(format string, args ...any) {
	c.lines = append(c.lines, fmt.Sprintf("%.1f\t", c.at())+fmt.Sprintf(format, args...))
}

// read reads once, with a deadline d from now (0: none), and says what
// it got.
func (c *client) read(what string, d time.Duration) {
	if d > 0 {
		c.conn.SetReadDeadline(c.w.Now().Add(d))
	}
	buf := make([]byte, 64)
	n, err := c.conn.Read(buf)
	if n > 0 {
		c.say("%s: %q", what, buf[:n])
		return
	}
	c.say("%s: %s", what, kind(err))
}

func (c *client) write(what, data string) {
	_, err := c.conn.Write([]byte(data))
	if err == nil {
		c.say("%s: ok", what)
		return
	}
	c.say("%s: %s", what, kind(err))
}

// kind names an error as the comparison needs it.
func kind(err error) string {
	for _, k := range []struct {
		err  error
		name string
	}{
		{syscall.ETIMEDOUT, "ETIMEDOUT"}, {syscall.ECONNRESET, "ECONNRESET"}, {syscall.EPIPE, "EPIPE"},
		{syscall.EHOSTUNREACH, "EHOSTUNREACH"}, {syscall.ECONNREFUSED, "ECONNREFUSED"},
		{os.ErrDeadlineExceeded, "deadline"}, {net.ErrClosed, "closed"}, {io.EOF, "EOF"},
	} {
		if errors.Is(err, k.err) {
			return k.name
		}
	}
	if err == nil {
		return "ok"
	}
	return "other: " + err.Error()
}

var cases = []netCase{
	{"ka-silent", "an idle connection whose peer goes silent (power off): keep-alive, Go's defaults", "greet", func(c *client) {
		c.act("silence")
		c.read("read", 0)
		c.read("then read", 0)
		c.write("then write", "x")
	}},
	{"ka-config", "the same with SetKeepAliveConfig(5s, 2s, 3)", "greet", func(c *client) {
		dst.SetKeepAliveConfig(c.conn, net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 2 * time.Second, Count: 3})
		c.act("silence")
		c.read("read", 0)
	}},
	{"ka-stopped", "an idle connection whose peer process is stopped (its kernel answers)", "greet", func(c *client) {
		c.act("stop")
		c.read("read, with a 200s deadline", 200*time.Second)
		c.act("cont")
	}},
	{"ka-reboot", "an idle connection whose peer goes silent and is back, rebooted, after 20s", "greet", func(c *client) {
		c.act("silence")
		done := dst.MakeChan[struct{}](c.w, 0)
		c.w.Go(func() { c.read("read", 0); done.Close() })
		c.w.Sleep(20 * time.Second)
		c.act("reboot")
		done.Recv()
	}},
	{"rto-silent", "data written to a peer gone silent: the retransmission timeout", "greet", func(c *client) {
		c.act("silence")
		c.write("write", "void")
		c.read("read", 0)
		c.read("then read", 0)
		c.write("then write", "x")
	}},
	{"rto-reboot", "data written to a peer gone silent and back, rebooted, after 20s", "greet", func(c *client) {
		c.act("silence")
		c.write("write", "void")
		done := dst.MakeChan[struct{}](c.w, 0)
		c.w.Go(func() { c.read("read", 0); done.Close() })
		c.w.Sleep(20 * time.Second)
		c.act("reboot")
		done.Recv()
	}},
	{"heal", "data written across a partition healed after 30s: when it arrives", "echo", func(c *client) {
		c.act("cut")
		c.write("write", "held")
		done := dst.MakeChan[struct{}](c.w, 0)
		c.w.Go(func() { c.read("read (the echo)", 0); done.Close() })
		c.w.Sleep(30 * time.Second)
		c.act("heal")
		done.Recv()
	}},
	{"heal-write", "the same, with another write a second after the heal: what a later segment does for the held one", "echo", func(c *client) {
		c.act("cut")
		c.write("write", "held")
		done := dst.MakeChan[struct{}](c.w, 0)
		c.w.Go(func() {
			c.read("read (the echo)", 0)
			done.Close()
		})
		c.w.Sleep(30 * time.Second)
		c.act("heal")
		c.w.Sleep(time.Second)
		c.write("write after the heal", "more")
		done.Recv()
	}},
	{"syn-heal", "a dial into a partition healed after 20s: when it connects", "greet", func(c *client) {
		c.act("cut")
		done := dst.MakeChan[struct{}](c.w, 0)
		c.w.Go(func() {
			_, err := c.w.Net().Dial("tcp", c.addr)
			c.say("dial: %s", kind(err))
			done.Close()
		})
		c.w.Sleep(20 * time.Second)
		c.act("heal")
		done.Recv()
	}},
	{"syn-silent", "a dial to a silent host: SYN retransmission", "greet", func(c *client) {
		c.act("silence")
		_, err := c.w.Net().Dial("tcp", c.addr)
		c.say("dial: %s", kind(err))
	}},
	{"refused", "a dial to a port nobody listens on", "greet", func(c *client) {
		host, _, _ := net.SplitHostPort(c.addr)
		_, err := c.w.Net().Dial("tcp", net.JoinHostPort(host, "7001"))
		c.say("dial: %s", kind(err))
	}},
	{"half-close", "CloseWrite: the peer reads EOF and still writes", "echo-then-bye", func(c *client) {
		c.write("write", "hi")
		dst.CloseWrite(c.conn)
		c.read("read", 5*time.Second)
		c.read("read", 5*time.Second)
		c.read("read", 5*time.Second)
		c.write("then write", "x")
	}},
	{"close-unread", "the peer writes, then closes with our data unread: a reset, behind its data or not", "close-unread", func(c *client) {
		c.write("write", "unread")
		c.w.Sleep(2 * time.Second)
		c.read("read", 5*time.Second)
		c.read("then read", 5*time.Second)
		c.write("then write", "x")
	}},
	{"linger0", "the peer writes, then closes with SetLinger(0): a reset behind the data", "linger0", func(c *client) {
		c.w.Sleep(time.Second)
		c.read("read", 5*time.Second)
		c.read("then read", 5*time.Second)
		c.write("then write", "x")
	}},
	{"reset-write-first", "the same, the first operation after the reset a write", "linger0", func(c *client) {
		c.w.Sleep(time.Second)
		c.write("write", "x")
		c.write("then write", "x")
		c.read("then read", 5*time.Second)
		c.read("then read", 5*time.Second)
	}},
	{"kill", "the peer process is killed: FIN, then a reset for what follows", "greet", func(c *client) {
		c.act("kill")
		c.read("read", 5*time.Second)
		c.write("write", "x")
		c.w.Sleep(time.Second)
		c.read("then read", 5*time.Second)
		c.write("then write", "x")
		c.write("then write", "x")
	}},
}

// serve is the server: it listens on addr and, for each connection,
// greets with "k" and then, by mode: reads and drops (greet), echoes
// (echo), echoes until EOF then writes "bye" and closes (echo-then-bye),
// closes without reading once something arrived (close-unread), or
// closes at once with SetLinger(0) (linger0).
func serve(w *dst.World, mode, addr string) {
	ln, err := w.Net().Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		w.Go(func() {
			conn.Write([]byte("k"))
			switch mode {
			case "greet":
				io.Copy(io.Discard, conn)
			case "echo":
				io.Copy(conn, conn)
			case "echo-then-bye":
				io.Copy(conn, conn)
				conn.Write([]byte("bye"))
				conn.Close()
			case "close-unread":
				conn.Write([]byte("data"))
				w.Sleep(500 * time.Millisecond)
				conn.Close()
			case "linger0":
				conn.Write([]byte("data"))
				w.Sleep(200 * time.Millisecond)
				dst.SetLinger(conn, 0)
				conn.Close()
			}
		})
	}
}

func find(name string) netCase {
	for _, c := range cases {
		if c.name == name {
			return c
		}
	}
	fmt.Fprintf(os.Stderr, "netcase: no case %q\n", name)
	os.Exit(2)
	return netCase{}
}

// run dials, takes the greeting, and runs the case's steps.
func run(w *dst.World, nc netCase, addr string, act func(string)) []string {
	c := &client{w: w, addr: addr, act: act}
	conn, err := w.Net().Dial("tcp", addr)
	if err != nil {
		return []string{"0.0\tdial: " + kind(err)}
	}
	c.conn = conn
	if _, err := conn.Read(make([]byte, 1)); err != nil {
		return []string{"0.0\tgreeting: " + kind(err)}
	}
	c.zero = w.Now()
	nc.steps(c)
	return c.lines
}

// simulate runs a case on simnet: the server is the host "10.0.0.2", and
// the actions are the simulation's faults.
func simulate(nc netCase) []string {
	sim := simworld.New(simworld.Options{Seed: 1, MaxTime: 40 * time.Minute})
	srv := sim.Machine("10.0.0.2")
	srv.Start = func(w *dst.World) { serve(w, nc.server, "10.0.0.2:7000") }
	var lines []string
	res := sim.Run(func(w *dst.World) {
		srv.Boot()
		w.Sleep(time.Millisecond)
		lines = run(w, nc, "10.0.0.2:7000", func(a string) {
			switch a {
			case "silence":
				srv.Crash()
			case "reboot":
				srv.Restart()
			case "stop":
				srv.Pause()
			case "cont":
				srv.Resume()
			case "kill":
				srv.Kill()
			case "cut":
				sim.SimNet().Block("main", "10.0.0.2")
				sim.SimNet().Block("10.0.0.2", "main")
			case "heal":
				sim.SimNet().Heal()
			default:
				panic("netcase: no action " + a)
			}
		})
	})
	if res.Err != nil {
		lines = append(lines, "error: "+res.Err.Error())
	}
	return lines
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: netcase list | sim CASE | client CASE ADDR | server MODE ADDR")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "list":
		for _, c := range cases {
			fmt.Printf("%s\t%s\t%s\n", c.name, c.server, c.about)
		}
	case "sim":
		for _, l := range simulate(find(os.Args[2])) {
			fmt.Println(l)
		}
	case "client":
		nc := find(os.Args[2])
		act := func(a string) {
			cmd := exec.Command("sh", "-c", os.Getenv("NETCASE_ACT")+" "+a)
			cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
			if err := cmd.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "netcase: action %s: %v\n", a, err)
			}
		}
		for _, l := range run(realworld.Default(), nc, os.Args[3], act) {
			fmt.Println(l)
		}
	case "server":
		serve(realworld.Default(), os.Args[2], os.Args[3])
	case "compare":
		if len(os.Args) < 4 {
			fmt.Fprintln(os.Stderr, "usage: netcase compare OUTDIR CASE...")
			os.Exit(2)
		}
		if err := compare(os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, "netcase:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "netcase: unknown command", os.Args[1])
		os.Exit(2)
	}
}
