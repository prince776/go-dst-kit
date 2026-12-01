package dsthttp

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Server is http.Server's Serve, Shutdown and Close for a World: in the
// real World an *http.Server (Real), in a simulated one the same small
// server Serve runs, which shuts down as net/http's does.
//
// Shutdown stops it gracefully: its listeners close (Serve returns
// http.ErrServerClosed), idle connections close, and requests in
// progress run to the end and are answered, each connection closing
// once answered; it returns when none is left, or with ctx's error when
// ctx ends first (the rest go on: Close ends them). A process's SIGTERM
// handler calls it (contrib/graceful wires that up).
//
// Verified:
//   - [shutdown-finishes-inflight] Every request whose handler started
//     before Shutdown is answered in full, and Shutdown returns nil once
//     they are; with a context that ends first it returns the context's
//     error, and Close then ends the rest.
//   - [shutdown-refuses-new] After Shutdown begins no new connection is
//     accepted (dialing fails or the connection closes unanswered), Serve
//     returns http.ErrServerClosed, and a Serve called later does too.
type Server struct {
	w *dst.World
	h http.Handler
	// Real is the real World's server (nil in a simulated World): set its
	// timeouts and TLS config there.
	Real *http.Server

	listeners map[net.Listener]bool
	conns     map[net.Conn]bool // open, and whether mid-request
	shutting  bool
}

// NewServer returns a server of h.
func NewServer(w *dst.World, h http.Handler) *Server {
	s := &Server{w: w, h: h}
	if !w.Simulated() {
		s.Real = &http.Server{Handler: h}
	} else {
		s.listeners, s.conns = map[net.Listener]bool{}, map[net.Conn]bool{}
	}
	return s
}

// Serve accepts connections on ln and serves each, until ln fails or the
// server shuts down (http.ErrServerClosed).
func (s *Server) Serve(ln net.Listener) error {
	if s.Real != nil {
		return s.Real.Serve(ln)
	}
	if s.shutting {
		ln.Close()
		return http.ErrServerClosed
	}
	s.listeners[ln] = true
	defer delete(s.listeners, ln)
	for {
		c, err := ln.Accept()
		if s.shutting {
			if err == nil {
				c.Close()
			}
			return http.ErrServerClosed
		}
		if err != nil {
			return err
		}
		s.conns[c] = false
		s.w.GoNamed("http "+c.RemoteAddr().String(), func() {
			defer delete(s.conns, c)
			serveConnHooked(s.w, c, s.h, func(busy bool) bool {
				s.conns[c] = busy
				return !s.shutting // between requests: go on only if not shutting down
			})
		})
	}
}

// Shutdown shuts the server down gracefully (see Server).
func (s *Server) Shutdown(ctx context.Context) error {
	if s.Real != nil {
		return s.Real.Shutdown(ctx)
	}
	s.shutting = true
	for ln := range s.listeners {
		ln.Close()
	}
	interval := time.Millisecond
	for {
		for c, busy := range s.conns {
			if !busy {
				c.Close() // idle: its reader returns
			}
		}
		if len(s.conns) == 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		t := s.w.NewTimer(interval)
		dst.Select2(s.w, dst.OnRecv(t.C, nil), dst.OnDone(ctx, nil))
		t.Stop()
		interval = min(2*interval, 500*time.Millisecond) // net/http's polling
	}
}

// Close closes the listeners and every connection now, in progress or
// not, as http.Server.Close does.
func (s *Server) Close() error {
	if s.Real != nil {
		return s.Real.Close()
	}
	s.shutting = true
	for ln := range s.listeners {
		ln.Close()
	}
	for c := range s.conns {
		c.Close()
	}
	return nil
}
