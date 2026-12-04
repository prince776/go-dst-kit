// Package sidecar is a lock server behind a proxy that runs beside it,
// on the same host, as a second process: clients reach the proxy, and
// the proxy forwards each client's connection to the server over
// loopback. A lock belongs to the connection that took it: when the
// connection closes, the server releases its locks. Ordinary Go
// (goroutines, TCP) written against a dst.World.
//
// The two processes fail apart: a kill ends one of them, a power loss
// both. Bugs plants the mistake of assuming they always fail together;
// the test shows process.kill catches it, and that power losses can't.
//
// Verified:
//   - [locks-released] At the end of the recovery phase no lock is held:
//     every lock a client took was released, by the client or by its
//     connection closing, under process kills and power losses.
//
// Depends on: dst
//
//dst:simulated
package sidecar

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Bugs are planted mistakes.
type Bugs struct {
	// SessionsOutliveProxy makes the server keep a connection's locks
	// when the connection closes: "the proxy only goes away when the host
	// does, and then so do I".
	SessionsOutliveProxy bool
}

// Server is the lock server: lock name -> the connection holding it.
type Server struct {
	w     *dst.World
	bugs  Bugs
	mu    dst.Mutex
	freed *dst.Cond
	held  map[string]net.Conn
}

// NewServer returns a server with no locks.
func NewServer(w *dst.World, bugs Bugs) *Server {
	s := &Server{w: w, bugs: bugs, held: map[string]net.Conn{}}
	s.freed = dst.NewCond(&s.mu)
	return s
}

// Held lists the locks held now.
func (s *Server) Held() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for name := range s.held {
		out = append(out, name)
	}
	return out
}

// Serve takes connections: "LOCK name" waits until name is free and
// takes it ("OK"); "UNLOCK name" releases it ("OK").
func (s *Server) Serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		s.w.Go(func() { s.session(c) })
	}
}

func (s *Server) session(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if !s.bugs.SessionsOutliveProxy {
				s.releaseAll(c)
			}
			return
		}
		cmd, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		s.mu.Lock()
		switch cmd {
		case "LOCK":
			for s.held[name] != nil {
				s.freed.Wait()
			}
			s.held[name] = c
		case "UNLOCK":
			if s.held[name] == c {
				delete(s.held, name)
				s.freed.Broadcast()
			}
		}
		s.mu.Unlock()
		io.WriteString(c, "OK\n")
	}
}

func (s *Server) releaseAll(c net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, holder := range s.held {
		if holder == c {
			delete(s.held, name)
		}
	}
	s.freed.Broadcast()
}

// Proxy forwards each connection it accepts to the server at upstream.
func Proxy(w *dst.World, ln net.Listener, upstream string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		w.Go(func() {
			defer c.Close()
			u, err := w.Net().Dial("tcp", upstream)
			if err != nil {
				return
			}
			defer u.Close()
			w.Go(func() { io.Copy(u, c); u.Close() })
			io.Copy(c, u)
		})
	}
}

// Client takes and releases a lock through the proxy at addr.
type Client struct {
	w    *dst.World
	addr string
}

// NewClient returns a client of the proxy at addr.
func NewClient(w *dst.World, addr string) *Client { return &Client{w: w, addr: addr} }

// WithLock takes name, holds it for d, and releases it, on one
// connection; any error (a timeout, the proxy gone) abandons the attempt,
// and the connection's close releases what it took.
func (cl *Client) WithLock(name string, d time.Duration) error {
	c, err := cl.w.Net().Dial("tcp", cl.addr)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(cl.w.Now().Add(time.Second))
	r := bufio.NewReader(c)
	if err := roundTrip(c, r, "LOCK "+name); err != nil {
		return err
	}
	cl.w.Sleep(d)
	return roundTrip(c, r, "UNLOCK "+name)
}

func roundTrip(c net.Conn, r *bufio.Reader, req string) error {
	if _, err := fmt.Fprintf(c, "%s\n", req); err != nil {
		return err
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	if strings.TrimSpace(line) != "OK" {
		return fmt.Errorf("%s: %q", req, line)
	}
	return nil
}
