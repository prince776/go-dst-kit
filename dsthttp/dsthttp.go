// Package dsthttp runs net/http code in a World: your http.Handlers and
// http.Client calls stay unchanged; only how the server is started and
// which transport the client uses come from here.
//
//	w.Go(func() { dsthttp.Serve(w, ln, mux) })              // instead of go http.Serve(ln, mux)
//	client := &http.Client{Transport: dsthttp.Transport(w)} // instead of http.DefaultClient
//
// In the real World these are http.Serve and http.DefaultTransport (with
// a network of the program's own, realworld.Options.Net, the transport is
// http.DefaultTransport's settings dialing through it). In a simulated
// World, the server is a small loop that parses requests with
// http.ReadRequest and calls the handler (buffering the response until
// the handler returns or flushes), and the transport dials through the
// World's network, one connection per request.
//
// In simulated code, bound requests with a context (dst.WithTimeout), not
// http.Client.Timeout, which uses real timers.
//
// Verified:
//   - [handlers-run-unchanged] The same handlers and client calls work in
//     both Worlds (status, headers, bodies, keep-alive, methods).
//   - [client-honours-context] A request ends with the context's error when
//     the context ends. That holds even if the server never answers.
//   - [default-client-is-std] DefaultClient is http.DefaultClient in the
//     real World and one client per simulated World; ListenAndServe serves
//     on the World's network (http.ListenAndServe in the real World).
//     With a network of the program's own (realworld.Options.Net),
//     Transport, Client, DefaultClient (one per World) and ListenAndServe
//     dial and listen through it only, never the operating system's.
//   - [handler-panic-fails-run] A panic in a handler fails the simulated
//     run (unlike net/http, which logs it), except http.ErrAbortHandler.
//   - [handler-ctx-ends-with-client] In both Worlds a handler's request
//     context ends when the client goes away (its connection closes,
//     once the handler has read the request body, or for a request with
//     none), not only when the handler returns.
//   - [flush-streams] In both Worlds a handler's Flush sends what it has
//     written so far: the status and headers at once (a chunked body
//     unless the handler set Content-Length), so a client reads a stream
//     (server-sent events, a watch) while the handler is still running.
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
	"net/http/httputil"
	"runtime"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// Serve accepts connections on ln and serves each with h, until ln fails.
// It blocks: start it with w.Go, not a go statement, so the simulation
// runs it.
func Serve(w *dst.World, ln net.Listener, h http.Handler) error {
	if !dst.Simulated(w) {
		return http.Serve(ln, h)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		w.GoNamed("http "+c.RemoteAddr().String(), func() { serveConn(w, c, h) })
	}
}

func serveConn(w *dst.World, c net.Conn, h http.Handler) {
	defer c.Close()
	br := bufio.NewReader(c)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		req.RemoteAddr = c.RemoteAddr().String()
		ctx, cancel := dst.WithCancel(w, context.Background())
		// net/http's background read: once the request body is read (or
		// there is none), a closed connection ends the context
		// ([handler-ctx-ends-with-client]).
		watch := &watcher{w: w, c: c, br: br, cancel: cancel}
		if req.Body == nil || req.Body == http.NoBody {
			watch.start()
		} else {
			req.Body = &bodyEOF{ReadCloser: req.Body, eof: watch.start}
		}
		req = req.WithContext(ctx)
		rw := &responseWriter{header: http.Header{}, req: req, c: c}
		aborted := serveOne(h, rw, req)
		watch.stop()
		cancel()
		io.Copy(io.Discard, req.Body)
		req.Body.Close()
		if aborted {
			return
		}
		if rw.streaming {
			if rw.cw != nil { // end the chunked body
				rw.streamOK(0, rw.cw.Close())
				rw.streamOK(io.WriteString(c, "\r\n"))
			}
			if rw.err != nil || req.Close {
				return
			}
			continue
		}
		resp := rw.response()
		if err := resp.Write(c); err != nil || req.Close || resp.Close {
			return
		}
	}
}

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

// start watches the connection: a peek waits for the next request's first
// byte (left for the next ReadRequest) or the connection's end.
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

// stop ends the watch once the handler has returned: a read deadline in
// the past wakes the peek, whose error the buffered reader then forgets.
func (wt *watcher) stop() {
	wt.stopped = true
	if !wt.started {
		return
	}
	wt.c.SetReadDeadline(longAgo)
	wt.done.Recv()
	wt.c.SetReadDeadline(time.Time{})
}

// bodyEOF calls eof once the body has been read to its end.
type bodyEOF struct {
	io.ReadCloser
	eof func()
}

func (b *bodyEOF) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.eof()
	}
	return n, err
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

	streaming bool           // Flush sent the status and headers
	cw        io.WriteCloser // the chunked body, when streaming without a Content-Length
	err       error          // a write to the connection failed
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
	return r.body.Write(p)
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
	if r.cw != nil {
		n, r.err = r.cw.Write(p)
	} else {
		n, r.err = r.c.Write(p)
	}
	return n, r.err
}

func (r *responseWriter) streamOK(_ int, err error) bool {
	if err != nil && r.err == nil {
		r.err = err
	}
	return err == nil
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

// Transport is the http.RoundTripper for w.
func Transport(w *dst.World) http.RoundTripper {
	if worldhook.OSNet(w) {
		return http.DefaultTransport
	}
	if !dst.Simulated(w) {
		return ownNetTransport(w)
	}
	return transport{w}
}

// ownNetTransport is a real World's transport over its own network
// (realworld.Options.Net): http.DefaultTransport's settings, dialing
// through w.Net(), one per World so connections are pooled as
// http.DefaultTransport pools them.
func ownNetTransport(w *dst.World) http.RoundTripper {
	key := weak.Make(w)
	if t, ok := ownNetTransports.Load(key); ok {
		return t.(http.RoundTripper)
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = w.Net().DialContext
	got, loaded := ownNetTransports.LoadOrStore(key, t)
	if !loaded {
		runtime.AddCleanup(w, func(k weak.Pointer[dst.World]) { ownNetTransports.Delete(k) }, key)
	}
	return got.(http.RoundTripper)
}

// ownNetTransports holds ownNetTransport's transports, by World (held
// weakly).
var ownNetTransports sync.Map

// Client returns a new http.Client using Transport(w).
func Client(w *dst.World) *http.Client { return &http.Client{Transport: Transport(w)} }

// DefaultClient is http.DefaultClient for w: http.DefaultClient itself in
// the real World (settings a program makes on it apply, as they would
// there); in a simulated World, or a real one with its own network, one
// client per World, so settings made on it last for that World, as on
// http.DefaultClient.
func DefaultClient(w *dst.World) *http.Client {
	if worldhook.OSNet(w) {
		return http.DefaultClient
	}
	key := weak.Make(w)
	if c, ok := defaultClients.Load(key); ok {
		return c.(*http.Client)
	}
	c, loaded := defaultClients.LoadOrStore(key, Client(w))
	if !loaded {
		runtime.AddCleanup(w, func(k weak.Pointer[dst.World]) { defaultClients.Delete(k) }, key)
	}
	return c.(*http.Client)
}

// defaultClients holds DefaultClient's per-World clients, by World (held
// weakly: a finished simulation's Worlds go, and their clients with them).
var defaultClients sync.Map

// ListenAndServe is http.ListenAndServe for w: it listens on addr ("tcp")
// on the World's network and serves h there (http.ListenAndServe itself
// in the real World with the operating system's network).
func ListenAndServe(w *dst.World, addr string, h http.Handler) error {
	if worldhook.OSNet(w) {
		return http.ListenAndServe(addr, h)
	}
	if h == nil {
		h = http.DefaultServeMux
	}
	if addr == "" {
		addr = ":http"
	}
	ln, err := w.Net().Listen("tcp", addr)
	if err != nil {
		return err
	}
	return Serve(w, ln, h)
}

type transport struct{ w *dst.World }

var longAgo = time.Unix(1, 0)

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
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	stop := worldhook.AfterDoneSync(ctx, func() { c.SetDeadline(longAgo) })
	fail := func(err error) (*http.Response, error) {
		stop()
		c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	out := req.Clone(ctx)
	out.Close = true // one request per connection
	if err := out.Write(c); err != nil {
		return fail(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), req)
	if err != nil {
		return fail(err)
	}
	resp.Body = &body{ReadCloser: resp.Body, c: c, stop: stop, ctx: ctx}
	return resp, nil
}

type body struct {
	io.ReadCloser
	c    net.Conn
	stop func() bool
	ctx  context.Context
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && b.ctx.Err() != nil {
		err = b.ctx.Err()
	}
	return n, err
}

func (b *body) Close() error {
	b.stop()
	b.ReadCloser.Close()
	return b.c.Close()
}
