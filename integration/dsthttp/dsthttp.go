// Package dsthttp runs net/http code in a World: your http.Handlers,
// http.Server settings and http.Client calls stay unchanged; only how
// the server is started and which transport the client uses come from
// here.
//
//	srv := &http.Server{Handler: mux, ReadTimeout: time.Second}
//	w.Go(func() { dsthttp.Serve(w, srv, ln) })                // instead of go srv.Serve(ln)
//	client := dsthttp.Client(w, &http.Client{Timeout: d})     // instead of the client as it is
//
// In the real World each call is the net/http call with the settings
// given: Serve is srv.Serve(ln), Client is the client itself,
// Transport the transport itself, untouched. (With a network of the
// program's own, realworld.Options.Net, a server listens on it and a
// transport dials through it.) In a simulated World, the server is a
// small loop that parses requests with http.ReadRequest and calls the
// handler (buffering the response until the handler returns or
// flushes), and the transport dials through the World's network, one
// connection per request.
//
// A simulated server models, on the World's clock: the Handler (nil is
// http.DefaultServeMux), ReadTimeout, ReadHeaderTimeout, WriteTimeout,
// MaxHeaderBytes, and Shutdown (which drains the calls being served)
// and Close (which cuts them), as net/http does. A simulated client
// keeps its CheckRedirect, Jar and a RoundTripper of its own, and its
// Timeout bounds the whole request on the World's clock. An
// *http.Transport is replaced by one that dials the World's network; a
// RoundTripper of the caller's own (retries, authentication, tracing)
// runs as it is, so build it over Transport(w, base), not over an
// *http.Transport: that would reach the operating system's network,
// and fails the run.
//
// What the simulation doesn't model (a production setting of any of
// these is kept: the real World uses it, the simulated one ignores it):
// TLS (ServeTLS and Serve simulate plaintext, so TLSConfig does
// nothing; no https URLs), keep-alive reuse (one connection per
// request), HTTP/2, CONNECT, protocol upgrades and websockets, the
// server's IdleTimeout, ConnContext, ConnState, BaseContext, ErrorLog
// and the rest of http.Server, and everything on http.Transport but
// the dial.
//
// Two differences to watch for. Shutdown in a simulation waits for a
// kept-alive connection that is idle, where net/http closes it; the
// simulated client keeps none, so only a connection the program dials
// itself does this. And a client's own RoundTripper is caught using an
// *http.Transport only on the request it was given (or one with its
// context): one that builds a request with a fresh context and sends it
// through http.DefaultTransport reaches the operating system's network
// unnoticed.
//
// Verified:
//   - [handlers-run-unchanged] The same handlers and client calls work
//     in both Worlds (status, headers, bodies, methods).
//   - [client-honours-context] A request ends with the context's error
//     when the context ends. That holds even if the server never
//     answers.
//   - [no-unpassable-option] Every call takes the library's own
//     objects, and in the real World is the library call with them,
//     untouched: Serve is srv.Serve(ln), Shutdown srv.Shutdown(ctx),
//     Transport the transport given (nil: http.DefaultTransport),
//     Client the client given (nil: http.DefaultClient), DefaultClient
//     http.DefaultClient itself. With a network of the program's own
//     (realworld.Options.Net), Client keeps every field of the client
//     given (Timeout, Jar, CheckRedirect, and its Transport's settings),
//     only dialing through that network. No production option is dropped or
//     excused to run in simulation: the simulated World models what it
//     cheaply can (above) and ignores the rest.
//   - [server-options-modelled] In both Worlds a handler that takes
//     too long reads or writes against the server's clock: a
//     ReadHeaderTimeout ends a slow request with no response, a
//     ReadTimeout fails a slow body read (the handler's response is
//     still written, then the connection closes, as net/http does), a
//     WriteTimeout ends a slow response, a header block beyond
//     MaxHeaderBytes (plus net/http's 4096 bytes of read slop) is
//     refused with 431, a nil Handler is http.DefaultServeMux, Shutdown
//     lets a call in flight finish while Close cuts it, and a client's
//     Timeout ends a request that outlives it,
//     redirects and all.
//   - [client-transport-kept] In a simulated World a client's
//     RoundTripper of its own sees every request and its answer is the
//     client's, as in the real World; a request it hands to an
//     *http.Transport (http.DefaultTransport among them) panics before
//     that transport opens a connection.
//   - [write-timeout-ends-response] In both Worlds a response not sent
//     by the server's WriteTimeout, flushed or not, isn't: its client
//     gets io.EOF (or the stream cut), and the handler's write that
//     would reach the connection fails and ends the request's context.
//     A simulated server holds a response until Flush or the handler's
//     return, so a client gets nothing of a large one that net/http
//     would have sent in part.
//   - [close-cuts] In both Worlds Close cuts the calls being served at
//     once, their handlers still running: a client waiting for an answer
//     gets io.EOF, one reading a stream an error, and what the handler
//     flushes fails. Its context ends at once if it has read its request
//     body or has none; otherwise when a read of the body fails (a
//     handler that neither reads nor writes isn't told, in either).
//   - [serve-returns-on-shutdown] In both Worlds Serve returns
//     http.ErrServerClosed as Shutdown begins, not when the calls being
//     served end; Shutdown returns when they have.
//   - [handler-panic-fails-run] A panic in a handler fails the
//     simulated run (unlike net/http, which logs it), except
//     http.ErrAbortHandler.
//   - [handler-ctx-ends-with-client] In both Worlds a handler's
//     request context ends when the client goes away (its connection
//     closes, once the handler has read the request body, or for a
//     request with none), not only when the handler returns.
//   - [flush-streams] In both Worlds a handler's Flush sends what it
//     has written so far: the status and headers at once (a chunked
//     body unless the handler set Content-Length), so a client reads a
//     stream (server-sent events, a watch) while the handler is still
//     running.
//   - [own-net-through-it] With a network of the program's own
//     (realworld.Options.Net), Transport, Client, DefaultClient (one
//     per World) and the listeners dial and listen through it only,
//     never the operating system's (a client's RoundTripper of its own,
//     not an *http.Transport, is kept as given: it dials as it does).
//
// Depends on: dst
package dsthttp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// Serve is srv.Serve(ln) for w. In the real World it is exactly
// srv.Serve(ln). In a simulated World it accepts connections on ln and
// serves each with srv's handler, modelling the package's list (above)
// of srv's settings, until ln fails or the server is shut down: at
// Shutdown or Close it returns http.ErrServerClosed at once, as
// srv.Serve does, whatever calls are still being served; wait for
// Shutdown to return, not Serve.
//
// Serve blocks: start it with w.Go, not a go statement, so the
// simulation runs it.
func Serve(w *dst.World, srv *http.Server, ln net.Listener) error {
	if !dst.Simulated(w) {
		return srv.Serve(ln)
	}
	s := simServer(w, srv)
	if !s.track(ln) {
		return http.ErrServerClosed
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			if s.down() {
				return http.ErrServerClosed
			}
			return err
		}
		// Known to Close and Shutdown from here, before the goroutine
		// that serves it first runs.
		s.add(1)
		cc := &countingConn{Conn: c}
		s.addConn(cc)
		w.GoNamed("http "+c.RemoteAddr().String(), func() {
			defer s.add(-1)
			serveConn(w, cc, s)
		})
	}
}

// ServeTLS is srv.ServeTLS(ln, certFile, keyFile) for w. In the real
// World it is exactly that. A simulated World has no TLS: it serves
// plaintext, as Serve does.
func ServeTLS(w *dst.World, srv *http.Server, ln net.Listener, certFile, keyFile string) error {
	if !dst.Simulated(w) {
		return srv.ServeTLS(ln, certFile, keyFile)
	}
	return Serve(w, srv, ln)
}

// ListenAndServe is srv.ListenAndServe() for w: it listens on srv.Addr
// ("tcp"; empty: ":http") on the World's network and serves there. In
// the real World with the operating system's network it is exactly
// srv.ListenAndServe().
func ListenAndServe(w *dst.World, srv *http.Server) error {
	if worldhook.OSNet(w) {
		return srv.ListenAndServe()
	}
	addr := srv.Addr
	if addr == "" {
		addr = ":http"
	}
	ln, err := w.Net().Listen("tcp", addr)
	if err != nil {
		return err
	}
	return Serve(w, srv, ln)
}

// ListenAndServeTLS is srv.ListenAndServeTLS(certFile, keyFile) for w.
// In the real World with the operating system's network it is exactly
// that. A simulated World has no TLS: it serves plaintext on srv.Addr,
// as ListenAndServe does.
func ListenAndServeTLS(w *dst.World, srv *http.Server, certFile, keyFile string) error {
	if worldhook.OSNet(w) {
		return srv.ListenAndServeTLS(certFile, keyFile)
	}
	addr := srv.Addr
	if addr == "" {
		addr = ":https"
	}
	ln, err := w.Net().Listen("tcp", addr)
	if err != nil {
		return err
	}
	return Serve(w, srv, ln)
}

// Shutdown is srv.Shutdown(ctx) for w: it stops the server accepting
// new connections and waits for the calls being served to finish, or
// for ctx to end. In the real World it is exactly srv.Shutdown(ctx).
func Shutdown(w *dst.World, srv *http.Server, ctx context.Context) error {
	if !dst.Simulated(w) {
		return srv.Shutdown(ctx)
	}
	s := simServer(w, srv)
	s.stopAccepting()
	for s.conns() > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.Sleep(time.Millisecond) // poll, on the World's clock
	}
	return ctx.Err()
}

// Close is srv.Close() for w: it stops the server accepting and cuts
// the calls being served, as srv.Close() does. In the real World it is
// exactly srv.Close().
func Close(w *dst.World, srv *http.Server) error {
	if !dst.Simulated(w) {
		return srv.Close()
	}
	s := simServer(w, srv)
	s.stopAccepting()
	for _, c := range s.active() {
		// The connection goes at once, whatever its handler is doing:
		// the client sees it end and the request's context ends.
		c.Close()
	}
	return nil
}

// server is a *http.Server's simulated state, made once per World by
// simServer.
type server struct {
	w   *dst.World
	srv *http.Server

	mu   sync.Mutex
	shut bool
	lis  []net.Listener
	n    int // the connections being served (Shutdown drains them)
	live map[net.Conn]bool
}

// stopAccepting closes the listeners, once.
func (s *server) stopAccepting() {
	s.mu.Lock()
	if !s.shut {
		s.shut = true
		for _, ln := range s.lis {
			ln.Close()
		}
	}
	s.mu.Unlock()
}

func (s *server) conns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

// simServers holds each *http.Server's simulated state, by World and
// server (held weakly).
var simServers sync.Map // map[serverKey]*server

type serverKey struct {
	w   weak.Pointer[dst.World]
	srv *http.Server
}

// simServer returns srv's simulated state on w, making it on first
// use.
func simServer(w *dst.World, srv *http.Server) *server {
	key := serverKey{weak.Make(w), srv}
	if s, ok := simServers.Load(key); ok {
		return s.(*server)
	}
	s := &server{w: w, srv: srv, live: map[net.Conn]bool{}}
	got, loaded := simServers.LoadOrStore(key, s)
	if !loaded {
		runtime.AddCleanup(srv, func(k serverKey) { simServers.Delete(k) }, key)
	}
	return got.(*server)
}

// track starts serving ln, unless the server is already shut down.
func (s *server) track(ln net.Listener) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shut {
		ln.Close()
		return false
	}
	s.lis = append(s.lis, ln)
	return true
}

func (s *server) down() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shut
}

func (s *server) add(delta int) {
	s.mu.Lock()
	s.n += delta
	s.mu.Unlock()
}

func (s *server) addConn(c net.Conn) {
	s.mu.Lock()
	s.live[c] = true
	s.mu.Unlock()
}

func (s *server) dropConn(c net.Conn) {
	s.mu.Lock()
	delete(s.live, c)
	s.mu.Unlock()
}

// active is the connections being served, in a deterministic order
// for the simulation.
func (s *server) active() []net.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs := make([]net.Conn, 0, len(s.live))
	names := make([]string, 0, len(s.live))
	byName := map[string]net.Conn{}
	for c := range s.live {
		n := c.LocalAddr().String() + "<-" + c.RemoteAddr().String()
		names = append(names, n)
		byName[n] = c
	}
	sort.Strings(names)
	for _, n := range names {
		cs = append(cs, byName[n])
	}
	return cs
}

// countingConn counts what the server reads off a connection, for
// MaxHeaderBytes.
type countingConn struct {
	net.Conn
	read int
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read += n
	return n, err
}

func serveConn(w *dst.World, c *countingConn, s *server) {
	defer c.Close()
	defer s.dropConn(c)
	h := s.srv.Handler
	if h == nil {
		h = http.DefaultServeMux
	}
	br := bufio.NewReader(c)
	for {
		// ReadHeaderTimeout, else ReadTimeout, bounds reading the
		// request; ReadTimeout runs on through the body.
		readDeadline := setReadDeadline(w, c, firstTimeout(s.srv.ReadHeaderTimeout, s.srv.ReadTimeout))
		before := c.read
		req, err := http.ReadRequest(br)
		clearReadDeadline(c)
		if err != nil {
			return
		}
		// MaxHeaderBytes: the head (what the read took off the
		// connection, less the body's start left in the reader) over
		// the limit is refused, as net/http does with 431 — beyond
		// MaxHeaderBytes plus its 4096 bytes of read slop
		// (http.Server.initialReadLimitSize).
		head := c.read - before - br.Buffered()
		if max := s.srv.MaxHeaderBytes; max > 0 && head > max+4096 {
			io.WriteString(c, "HTTP/1.1 431 Request Header Fields Too Large\r\nConnection: close\r\n\r\n")
			return
		}
		req.RemoteAddr = c.RemoteAddr().String()
		ctx, cancel := dst.WithCancel(w, context.Background())
		// net/http's background read: once the request body is read (or
		// there is none), a closed connection ends the context
		// ([handler-ctx-ends-with-client]).
		watch := &watcher{w: w, c: c, br: br, cancel: cancel}
		var timedOut *bool
		if req.Body == nil || req.Body == http.NoBody {
			watch.start()
		} else {
			if s.srv.ReadTimeout > 0 {
				timedOut = new(bool)
				c.SetReadDeadline(readDeadline)
			}
			req.Body = &bodyEOF{ReadCloser: req.Body, eof: watch.start, done: func() { clearReadDeadline(c) }, fail: cancel, timedOut: timedOut}
		}
		req = req.WithContext(ctx)
		rw := &responseWriter{header: http.Header{}, req: req, c: c, w: w, cancel: cancel}
		// WriteTimeout bounds every write of this response, from the
		// request's headers on; a handler that returns after it sends
		// nothing, as net/http's doesn't.
		c.SetWriteDeadline(time.Time{})
		if s.srv.WriteTimeout > 0 {
			rw.writeDeadline = w.Now().Add(s.srv.WriteTimeout)
			c.SetWriteDeadline(rw.writeDeadline)
		}
		aborted := serveOne(h, rw, req)
		watch.stop()
		cancel()
		// Drain the body the handler didn't read (net/http does, up to a
		// point); a body read that hits ReadTimeout marks the connection
		// for closing after the response, as net/http's closeAfterReply.
		if s.srv.ReadTimeout > 0 {
			c.SetReadDeadline(readDeadline)
		}
		io.Copy(io.Discard, req.Body)
		req.Body.Close()
		clearReadDeadline(c)
		if aborted {
			return
		}
		bodyTimedOut := timedOut != nil && *timedOut
		if bodyTimedOut {
			rw.header.Set("Connection", "close")
		}
		if rw.streaming {
			if rw.cw != nil { // end the chunked body
				rw.streamOK(0, rw.cw.Close())
				rw.streamOK(io.WriteString(c, "\r\n"))
			}
			if rw.err != nil || req.Close || bodyTimedOut {
				return
			}
			continue
		}
		resp := rw.response()
		if err := resp.Write(c); err != nil || req.Close || resp.Close || bodyTimedOut {
			return
		}
	}
}

// firstTimeout is the first of the timeouts set (0: the other).
func firstTimeout(ds ...time.Duration) time.Duration {
	for _, d := range ds {
		if d > 0 {
			return d
		}
	}
	return 0
}

// setReadDeadline puts w's read deadline d from now on c (never: none)
// and returns it.
func setReadDeadline(w *dst.World, c net.Conn, d time.Duration) time.Time {
	if d <= 0 {
		return time.Time{}
	}
	dl := w.Now().Add(d)
	c.SetReadDeadline(dl)
	return dl
}

// clearReadDeadline takes a deadline the model set off c.
func clearReadDeadline(c net.Conn) { c.SetReadDeadline(time.Time{}) }

// watcher ends a request's context when the client's connection closes
// while the handler runs.
type watcher struct {
	w       *dst.World
	c       net.Conn
	br      *bufio.Reader
	cancel  context.CancelFunc
	started bool
	stopped bool
	done    dst.Chan[struct{}]
}

// start watches the connection: a peek waits for the next request's
// first byte (left for the next ReadRequest) or the connection's end.
func (wt *watcher) start() {
	if wt.started || wt.stopped {
		return
	}
	wt.started = true
	wt.done = dst.MakeChan[struct{}](wt.w, 0)
	wt.w.Go(func() {
		defer wt.done.Close()
		// An error is the client going away, or stop's deadline once the
		// handler has returned, when the context ends anyway.
		if _, err := wt.br.Peek(1); err != nil {
			wt.cancel()
		}
	})
}

// stop ends the watch once the handler has returned: a read deadline
// in the past wakes the peek, whose error the buffered reader then
// forgets.
func (wt *watcher) stop() {
	wt.stopped = true
	if !wt.started {
		return
	}
	wt.c.SetReadDeadline(longAgo)
	wt.done.Recv()
	wt.c.SetReadDeadline(time.Time{})
}

// bodyEOF calls eof once the body has been read to its end, and fail on
// a read that failed before it (net/http ends the request's context
// then), noting one that hit the server's ReadTimeout.
type bodyEOF struct {
	io.ReadCloser
	eof      func()
	done     func()
	fail     context.CancelFunc
	timedOut *bool
	once     bool
}

func (b *bodyEOF) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF && !b.once {
		b.once = true
		if b.done != nil {
			b.done()
		}
		b.eof()
	}
	if err != nil && err != io.EOF {
		b.fail()
		if b.timedOut != nil && isTimeout(err) {
			*b.timedOut = true
		}
	}
	return n, err
}

// isTimeout reports whether err is a network timeout (a deadline hit).
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// serveOne runs the handler, reporting whether it aborted with
// http.ErrAbortHandler. Any other panic propagates and fails the run.
func serveOne(h http.Handler, rw http.ResponseWriter, req *http.Request) (aborted bool) {
	defer func() {
		if r := recover(); r != nil {
			if r == http.ErrAbortHandler {
				aborted = true
				return
			}
			panic(fmt.Sprintf("http handler for %s %s panicked: %v", req.Method, req.URL, r))
		}
	}()
	h.ServeHTTP(rw, req)
	return false
}

type responseWriter struct {
	header http.Header
	req    *http.Request
	c      net.Conn
	status int
	body   bytes.Buffer

	w             *dst.World
	cancel        context.CancelFunc // ends the request's context
	writeDeadline time.Time
	streaming     bool           // Flush sent the status and headers
	cw            io.WriteCloser // the chunked body, when streaming without a Content-Length
	err           error          // a write to the connection failed
}

func (r *responseWriter) Header() http.Header { return r.header }

func (r *responseWriter) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *responseWriter) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	if r.streaming {
		return r.writeBody(p)
	}
	if r.err == nil && r.body.Len()+len(p) > writeBuffer && !r.writeDeadline.IsZero() && r.w.Until(r.writeDeadline) <= 0 {
		// net/http would be writing to the connection by now.
		r.fail(&net.OpError{Op: "write", Net: "tcp", Source: r.c.LocalAddr(), Addr: r.c.RemoteAddr(), Err: os.ErrDeadlineExceeded})
	}
	if r.err != nil {
		return 0, r.err
	}
	return r.body.Write(p)
}

// writeBuffer is how much of a response net/http holds before it writes
// to the connection.
const writeBuffer = 4096

// fail notes that a write to the client failed, which ends the
// request's context, as in net/http.
func (r *responseWriter) fail(err error) {
	if err != nil && r.err == nil {
		r.err = err
		r.cancel()
	}
}

// writeBody writes p to the client, streaming.
func (r *responseWriter) writeBody(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if r.req.Method == http.MethodHead || !bodyAllowed(r.status) {
		return len(p), nil
	}
	var n int
	var err error
	if r.cw != nil {
		n, err = r.cw.Write(p)
	} else {
		n, err = r.c.Write(p)
	}
	r.fail(err)
	return n, r.err
}

func (r *responseWriter) streamOK(_ int, err error) bool {
	r.fail(err)
	return err == nil
}

// FlushError is Flush, returning what failed: http.ResponseController
// reports it.
func (r *responseWriter) FlushError() error {
	r.Flush()
	return r.err
}

// Flush sends the status, the headers and what the handler has written
// so far ([flush-streams]); later writes go straight to the client.
func (r *responseWriter) Flush() {
	if r.err != nil || r.streaming {
		return
	}
	r.WriteHeader(http.StatusOK)
	if r.header.Get("Content-Type") == "" && r.body.Len() > 0 {
		r.header.Set("Content-Type", http.DetectContentType(r.body.Bytes()))
	}
	chunked := r.header.Get("Content-Length") == "" && bodyAllowed(r.status) && r.req.Method != http.MethodHead
	if chunked {
		r.header.Set("Transfer-Encoding", "chunked")
	}
	if r.req.Close {
		r.header.Set("Connection", "close")
	}
	var hb bytes.Buffer
	fmt.Fprintf(&hb, "HTTP/1.1 %03d %s\r\n", r.status, http.StatusText(r.status))
	r.header.Write(&hb)
	hb.WriteString("\r\n")
	if !r.streamOK(r.c.Write(hb.Bytes())) {
		return
	}
	r.streaming = true
	if chunked {
		r.cw = httputil.NewChunkedWriter(r.c)
	}
	if buffered := r.body.Bytes(); len(buffered) > 0 {
		r.writeBody(buffered)
	}
	r.body = bytes.Buffer{}
}

// bodyAllowed reports whether a response with status may have a body.
func bodyAllowed(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

func (r *responseWriter) response() *http.Response {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.header.Get("Content-Type") == "" && r.body.Len() > 0 {
		r.header.Set("Content-Type", http.DetectContentType(r.body.Bytes()))
	}
	return &http.Response{
		StatusCode:    r.status,
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        r.header,
		Body:          io.NopCloser(bytes.NewReader(r.body.Bytes())),
		ContentLength: int64(r.body.Len()),
		Request:       r.req,
		Close:         r.req.Close,
	}
}

// Transport is w's http.RoundTripper for base. In the real World on
// the operating system's network it is base itself, untouched (nil:
// http.DefaultTransport); on a network of the program's own, base with
// its dial through w.Net() (nil: http.DefaultTransport's settings,
// dialing through it). In a simulated World it dials through the
// World's network, one connection per request; the rest of base (TLS,
// proxy, pooling) is the simulation's "doesn't model" list.
func Transport(w *dst.World, base *http.Transport) http.RoundTripper {
	if worldhook.OSNet(w) {
		if base == nil {
			return http.DefaultTransport
		}
		return base
	}
	if !dst.Simulated(w) {
		return ownNetTransport(w, base)
	}
	return transport{w}
}

// ownNetTransport is a real World's transport over its own network
// (realworld.Options.Net): base's (nil: http.DefaultTransport's)
// settings, dialing through w.Net(), one per World so connections are
// pooled as it pools them.
func ownNetTransport(w *dst.World, base *http.Transport) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport.(*http.Transport)
	}
	key := transportKey{weak.Make(w), base}
	if t, ok := ownNetTransports.Load(key); ok {
		return t.(http.RoundTripper)
	}
	t := base.Clone()
	t.DialContext = w.Net().DialContext
	got, loaded := ownNetTransports.LoadOrStore(key, t)
	if !loaded {
		runtime.AddCleanup(w, func(k transportKey) { ownNetTransports.Delete(k) }, key)
	}
	return got.(http.RoundTripper)
}

// ownNetTransports holds ownNetTransport's transports, by World and
// base (the World held weakly).
var ownNetTransports sync.Map

type transportKey struct {
	w    weak.Pointer[dst.World]
	base *http.Transport
}

// Client is the http.Client c for w. In the real World on the
// operating system's network it is c itself (nil: http.DefaultClient).
// On a network of the program's own it is a copy of c with every field
// kept (Timeout, Jar, CheckRedirect) and its Transport's dial swapped
// for w.Net()'s: an *http.Transport (nil: http.DefaultTransport) as
// Transport(w, it) makes it, keeping its settings; a RoundTripper of
// the caller's own is kept as it is, since only it knows how it dials
// (nil c: DefaultClient(w)). In a simulated World it is a copy of c
// (nil: http.DefaultClient) keeping CheckRedirect and Jar. Its
// Transport (nil: http.DefaultTransport), if an *http.Transport, is
// replaced by Transport(w, it); a RoundTripper of the caller's own is
// kept, and must send through Transport(w, base)
// ([client-transport-kept]). c's Timeout bounds the whole request on
// the World's clock.
func Client(w *dst.World, c *http.Client) *http.Client {
	if !dst.Simulated(w) {
		if worldhook.OSNet(w) {
			if c == nil {
				return http.DefaultClient
			}
			return c
		}
		// A network of the program's own: c's settings, dialing
		// through it.
		if c == nil {
			return DefaultClient(w)
		}
		out := *c
		switch t := c.Transport.(type) {
		case nil:
			out.Transport = ownNetTransport(w, nil)
		case *http.Transport:
			out.Transport = ownNetTransport(w, t)
		}
		return &out
	}
	if c == nil {
		c = http.DefaultClient
	}
	out := *c
	rt := out.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	switch rt.(type) {
	case *http.Transport, transport:
		out.Transport = transport{w}
	default:
		out.Transport = ownRoundTripper{rt}
	}
	if out.Timeout > 0 {
		// Bound each request on the World's clock: http.Client's own
		// Timeout is a real timer a simulated World can't watch.
		out.Transport = &timeoutTransport{w: w, d: out.Timeout, rt: out.Transport}
		out.Timeout = 0
	}
	return &out
}

// ownRoundTripper is a simulated client's RoundTripper of the caller's
// own, watched for requests that would leave the simulation.
type ownRoundTripper struct{ rt http.RoundTripper }

func (o ownRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// An *http.Transport asks for a connection (GetConn) before it
	// opens one; the simulated transport never does.
	ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GetConn: func(addr string) {
		panic(fmt.Sprintf("dsthttp: a client's RoundTripper (%T) sends %s through an *http.Transport, outside the simulation: build it over dsthttp.Transport(w, base)", o.rt, addr))
	}})
	resp, err := o.rt.RoundTrip(req.WithContext(ctx))
	if err != nil {
		return resp, err
	}
	// What http.Client makes of a RoundTripper's answer, done here so
	// that a client's Timeout, which wraps the body, sees it too.
	switch {
	case resp == nil:
		return nil, fmt.Errorf("http: RoundTripper implementation (%T) returned a nil *Response with a nil error", o.rt)
	case resp.Body != nil:
	case resp.ContentLength > 0 && req.Method != http.MethodHead:
		return nil, fmt.Errorf("http: RoundTripper implementation (%T) returned a *Response with content length %d but a nil Body", o.rt, resp.ContentLength)
	default:
		resp.Body = io.NopCloser(strings.NewReader(""))
	}
	return resp, nil
}

// timeoutTransport bounds the whole request (redirects, to the last
// body's end) on the World's clock, as http.Client.Timeout does.
type timeoutTransport struct {
	w  *dst.World
	d  time.Duration
	rt http.RoundTripper
}

func (t *timeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// http.Client calls this once per redirect, naming the response
	// that redirected: its body carries the request's one deadline.
	deadline := t.w.Now().Add(t.d)
	if prev := req.Response; prev != nil {
		if b, ok := prev.Body.(*timeoutBody); ok {
			deadline = b.deadline
		}
	}
	ctx, cancel := dst.WithDeadline(t.w, req.Context(), deadline)
	resp, err := t.rt.RoundTrip(req.Clone(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &timeoutBody{ReadCloser: resp.Body, cancel: cancel, deadline: deadline}
	return resp, nil
}

type timeoutBody struct {
	io.ReadCloser
	cancel   context.CancelFunc
	deadline time.Time
}

func (b *timeoutBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// DefaultClient is http.DefaultClient for w: http.DefaultClient itself
// in the real World (settings a program makes on it apply, as they
// would there); in a simulated World, or a real one with its own
// network, one client per World, so settings made on it last for that
// World, as on http.DefaultClient.
func DefaultClient(w *dst.World) *http.Client {
	if worldhook.OSNet(w) {
		return http.DefaultClient
	}
	key := weak.Make(w)
	if c, ok := defaultClients.Load(key); ok {
		return c.(*http.Client)
	}
	var nc *http.Client
	if dst.Simulated(w) {
		nc = Client(w, nil)
	} else { // a real World with a network of its own
		nc = &http.Client{Transport: ownNetTransport(w, nil)}
	}
	c, loaded := defaultClients.LoadOrStore(key, nc)
	if !loaded {
		runtime.AddCleanup(w, func(k weak.Pointer[dst.World]) { defaultClients.Delete(k) }, key)
	}
	return c.(*http.Client)
}

// defaultClients holds DefaultClient's per-World clients, by World
// (held weakly: a finished simulation's Worlds go, and their clients
// with them).
var defaultClients sync.Map

type transport struct{ w *dst.World }

var longAgo = time.Unix(1, 0)

// ctxErr is err, or ctx's error if ctx is what ended the request. The
// connection's deadline is ctx's, and may fire first at that instant.
func (t transport) ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if dl, ok := ctx.Deadline(); ok && errors.Is(err, os.ErrDeadlineExceeded) && t.w.Until(dl) <= 0 {
		return context.DeadlineExceeded
	}
	return err
}

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "http" {
		return nil, fmt.Errorf("dsthttp: unsupported scheme %q", req.URL.Scheme)
	}
	host := req.URL.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}
	ctx := req.Context()
	c, err := t.w.Net().DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, t.ctxErr(ctx, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	stop := worldhook.AfterDoneSync(ctx, func() { c.SetDeadline(longAgo) })
	fail := func(err error) (*http.Response, error) {
		stop()
		c.Close()
		return nil, t.ctxErr(ctx, err)
	}
	out := req.Clone(ctx)
	out.Close = true // one request per connection
	if err := out.Write(c); err != nil {
		return fail(err)
	}
	br := bufio.NewReader(c)
	if _, err := br.Peek(1); err != nil {
		// A connection closed with no answer: io.EOF, as the
		// net/http transport reports it, not io.ErrUnexpectedEOF.
		return fail(err)
	}
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return fail(err)
	}
	resp.Body = &body{ReadCloser: resp.Body, c: c, stop: stop, ctx: ctx, t: t}
	return resp, nil
}

type body struct {
	io.ReadCloser
	c    net.Conn
	stop func() bool
	ctx  context.Context
	t    transport
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = b.t.ctxErr(b.ctx, err)
	}
	return n, err
}

func (b *body) Close() error {
	b.stop()
	b.ReadCloser.Close()
	return b.c.Close()
}
