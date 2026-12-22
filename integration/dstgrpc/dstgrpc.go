// Package dstgrpc runs gRPC services and clients in a World. Your
// generated code and service implementations stay unchanged:
//
//	s := dstgrpc.NewServer(w)              // instead of grpc.NewServer()
//	pb.RegisterFooServer(s, impl)          // unchanged
//	w.Go(func() { s.Serve(ln) })           // ln from w.Net().Listen; not a go statement
//
//	conn, _ := dstgrpc.NewClient(w, "db-1:50051", opts...) // instead of grpc.NewClient
//	client := pb.NewFooClient(conn)                        // unchanged
//
// NewServer and NewClient take grpc's own options (what dstmigrate
// rewrites grpc.NewServer and grpc.NewClient to): grpc's own calls in
// the real World, with interceptors made by UnaryInterceptorOption and
// its kin carried into simulation. They add nothing: a client without
// transport credentials fails in the real World, as grpc's does.
//
// In the real World these are grpc-go's server and client. In a
// simulated World, Server implements grpc.ServiceRegistrar and the
// client implements grpc.ClientConnInterface over the World's network
// with a compact framing (one connection per call), so faults, latency
// and deadlines follow the seed and the World's clock. Unary and
// streaming calls, metadata (headers and trailers), status codes and
// interceptors are supported.
//
// What the simulation doesn't model (a production option of any of
// these is kept: the real World uses it, the simulated one ignores
// it): HTTP/2 — one connection per call, no multiplexing, flow
// control, keepalive or GOAWAY — compression, message-size limits, and
// status details (dropped).
//
// Verified:
//   - [services-run-unchanged] The same generated code and implementation
//     work in both Worlds: unary and streaming calls, status codes,
//     metadata.
//   - [deadline-propagates] A call's deadline reaches the server's context
//     and ends the call with DeadlineExceeded, even if the server never
//     answers.
//   - [client-cancel-ends-handler] In both Worlds a client cancelling a
//     call, unary or streaming, ends its handler's context and fails the
//     handler's receives and sends, whether or not either side is
//     receiving at the time.
//   - [plain-interceptor-refused] In a simulated World NewClient fails,
//     and NewServer panics, on an interceptor given with grpc's own
//     option (grpc.UnaryInterceptor, grpc.WithUnaryInterceptor, ...)
//     rather than this package's, since it would not run.
//   - [server-knows-the-caller] In both Worlds a handler's context has
//     the client's peer (its address, and the server's) and incoming
//     metadata with ":authority", "user-agent" and "content-type" as
//     grpc's client would send them, whatever the caller put in those
//     keys; the call options CallAuthority and CallContentSubtype("proto")
//     change them as in grpc (another content subtype fails the call: a
//     simulation marshals only proto); grpc.Peer gives the client the
//     server's address. A simulated
//     peer has no AuthInfo, as a real one without transport security.
//   - [interceptors-run] Unary and stream interceptors wrap every call, on
//     both sides.
//   - [no-unpassable-option] NewServer and NewClient take grpc's own
//     options and are grpc.NewServer and grpc.NewClient in the real World
//     (no default added, except a dialer through a network of the
//     program's own, below); in both Worlds a client without credentials
//     is refused with grpc's error, a second unary server interceptor
//     panics as in grpc, and the carried interceptors
//     (UnaryInterceptorOption, WithChainUnaryInterceptorOption, ...) run
//     in grpc's order.
//   - [own-net-dials-it] In a real World with a network of the program's
//     own (realworld.Options.Net), NewClient dials through it, never the
//     operating system's network or resolver (a target without a scheme
//     goes to the dialer as it is).
//   - [graceful-stop-waits] GracefulStop returns only after the calls
//     being served have finished, and no new call is accepted.
//   - [stop-ends-calls] In both Worlds Stop ends the calls being served:
//     each handler's context is cancelled and its client's call fails
//     (Unavailable), and Serve returns nil; Serve on a stopped server
//     returns grpc.ErrServerStopped.
//   - [status-as-grpc] In both Worlds a handler's error reaches the
//     client with grpc's code: a status error's own, a (wrapped)
//     context.DeadlineExceeded or Canceled as DeadlineExceeded or
//     Canceled, anything else as Unknown.
//   - [targets-as-grpc] In a simulated World a target naming the dns or
//     passthrough scheme ("dns:///db:50051") dials its endpoint, as grpc
//     does; any other scheme (unix:, xds:) is refused by NewClient,
//     since the simulated network has only host:port.
//   - [closed-conn-refuses] In both Worlds a call on a closed ClientConn
//     fails with Canceled ("grpc: the client connection is closing").
//   - [wait-for-ready] In both Worlds a call with grpc.WaitForReady(true)
//     whose server can't be reached yet waits (retrying) until it can, or
//     its context ends; without it the call fails at once (Unavailable).
//   - [service-info] Server.GetServiceInfo lists the registered services
//     and their methods in both Worlds, so grpc's reflection.Register and
//     its kin take a Server.
//
// Depends on: dst, google.golang.org/grpc
package dstgrpc

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

// ---- server ----

// Server is a gRPC server for a World.
type Server struct {
	w        *dst.World
	real     *grpc.Server
	unary    grpc.UnaryServerInterceptor
	stream   grpc.StreamServerInterceptor
	services map[string]*service
	calls    dst.WaitGroup // calls being served (GracefulStop waits)

	mu      dst.Mutex // what Serve, the calls and Stop share
	lis     []net.Listener
	stopped bool
	active  map[net.Conn]context.CancelFunc // calls being served: Stop ends them
}

type service struct {
	impl     any
	methods  map[string]grpc.MethodDesc
	streams  map[string]grpc.StreamDesc
	metadata any
}

// RegisterService implements grpc.ServiceRegistrar.
func (s *Server) RegisterService(desc *grpc.ServiceDesc, impl any) {
	if s.real != nil {
		s.real.RegisterService(desc, impl)
		return
	}
	svc := &service{impl: impl, methods: map[string]grpc.MethodDesc{}, streams: map[string]grpc.StreamDesc{}, metadata: desc.Metadata}
	for _, m := range desc.Methods {
		svc.methods[m.MethodName] = m
	}
	for _, st := range desc.Streams {
		svc.streams[st.StreamName] = st
	}
	s.services[desc.ServiceName] = svc
}

// GetServiceInfo is (*grpc.Server).GetServiceInfo: the registered
// services, by name, with their methods ([service-info]).
func (s *Server) GetServiceInfo() map[string]grpc.ServiceInfo {
	if s.real != nil {
		return s.real.GetServiceInfo()
	}
	info := map[string]grpc.ServiceInfo{}
	for name, svc := range s.services {
		var ms []grpc.MethodInfo
		for m := range svc.methods {
			ms = append(ms, grpc.MethodInfo{Name: m})
		}
		for m, sd := range svc.streams {
			ms = append(ms, grpc.MethodInfo{Name: m, IsClientStream: sd.ClientStreams, IsServerStream: sd.ServerStreams})
		}
		slices.SortFunc(ms, func(a, b grpc.MethodInfo) int { return strings.Compare(a.Name, b.Name) })
		info[name] = grpc.ServiceInfo{Methods: ms, Metadata: svc.metadata}
	}
	return info
}

// Serve accepts connections on ln until it fails or the server stops: it
// returns nil after Stop or GracefulStop, and grpc.ErrServerStopped on a
// server already stopped.
func (s *Server) Serve(ln net.Listener) error {
	if s.real != nil {
		return s.real.Serve(ln)
	}
	s.mu.Lock()
	stopped := s.stopped
	if !stopped {
		s.lis = append(s.lis, ln)
	}
	s.mu.Unlock()
	if stopped {
		ln.Close()
		return grpc.ErrServerStopped
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			if s.isStopped() {
				return nil
			}
			return err
		}
		// Under mu, so that no Add runs beside a GracefulStop's Wait.
		s.mu.Lock()
		if stopped = s.stopped; !stopped {
			s.calls.Add(1)
			if s.active == nil {
				s.active = map[net.Conn]context.CancelFunc{}
			}
			s.active[c] = func() {} // until its call has a context; Stop closes c
		}
		s.mu.Unlock()
		if stopped {
			c.Close()
			continue
		}
		s.w.GoNamed("grpc "+c.RemoteAddr().String(), func() {
			defer s.calls.Done()
			defer s.untrack(c)
			s.serveCall(c)
		})
	}
}

// Stop is (*grpc.Server).Stop: it closes the listeners and every
// connection, cancelling the calls being served ([stop-ends-calls]).
func (s *Server) Stop() {
	if s.real != nil {
		s.real.Stop()
		return
	}
	lis := s.stopAccepting()
	for _, ln := range lis {
		ln.Close()
	}
	s.mu.Lock()
	active := maps.Clone(s.active)
	s.mu.Unlock()
	conns := slices.Collect(maps.Keys(active))
	slices.SortFunc(conns, func(a, b net.Conn) int { return strings.Compare(a.RemoteAddr().String(), b.RemoteAddr().String()) })
	for _, c := range conns {
		active[c]()
		c.Close()
	}
}

// stopAccepting marks the server stopped and returns its listeners.
func (s *Server) stopAccepting() []net.Listener {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	return slices.Clone(s.lis)
}

func (s *Server) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// track gives the connection c, noted when it was accepted, its call's
// cancel, for Stop to end the call; untrack forgets c.
func (s *Server) track(c net.Conn, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active[c] = cancel
}

func (s *Server) untrack(c net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, c)
}

// GracefulStop is (*grpc.Server).GracefulStop: it stops accepting and
// waits for the calls being served to finish.
func (s *Server) GracefulStop() {
	if s.real != nil {
		s.real.GracefulStop()
		return
	}
	for _, ln := range s.stopAccepting() {
		ln.Close()
	}
	s.calls.Wait()
}

// Frames: a type byte, a 4-byte length, the payload.
const (
	fCallHeader = 'H' // client: method, timeout, metadata
	fMessage    = 'M' // either side: one message
	fCloseSend  = 'E' // client: no more messages
	fHeader     = 'h' // server: response header metadata
	fTrailer    = 't' // server: status and trailer metadata
	fPing       = 'p' // server: nothing, to learn whether the client is there
)

type framer struct {
	c  net.Conn
	br *bufio.Reader
}

func (f *framer) write(t byte, payload []byte) error {
	buf := make([]byte, 5+len(payload))
	buf[0] = t
	binary.BigEndian.PutUint32(buf[1:], uint32(len(payload)))
	copy(buf[5:], payload)
	_, err := f.c.Write(buf)
	return err
}

func (f *framer) read() (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(f.br, hdr[:]); err != nil {
		return 0, nil, err
	}
	p := make([]byte, binary.BigEndian.Uint32(hdr[1:]))
	if _, err := io.ReadFull(f.br, p); err != nil {
		return 0, nil, err
	}
	return hdr[0], p, nil
}

// Metadata and strings are encoded as length-prefixed strings.
func putString(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	return append(b, s...)
}

func getString(b []byte) (string, []byte, error) {
	if len(b) < 4 {
		return "", nil, errors.New("dstgrpc: short frame")
	}
	n := binary.BigEndian.Uint32(b)
	if uint32(len(b)-4) < n {
		return "", nil, errors.New("dstgrpc: short frame")
	}
	return string(b[4 : 4+n]), b[4+n:], nil
}

func putMD(b []byte, md metadata.MD) []byte {
	keys := make([]string, 0, len(md))
	for k := range md {
		keys = append(keys, k)
	}
	sortStrings(keys)
	n := 0
	for _, k := range keys {
		n += len(md[k])
	}
	b = binary.BigEndian.AppendUint32(b, uint32(n))
	for _, k := range keys {
		for _, v := range md[k] {
			b = putString(putString(b, k), v)
		}
	}
	return b
}

func getMD(b []byte) (metadata.MD, []byte, error) {
	if len(b) < 4 {
		return nil, nil, errors.New("dstgrpc: short frame")
	}
	n := binary.BigEndian.Uint32(b)
	b = b[4:]
	md := metadata.MD{}
	for range n {
		var k, v string
		var err error
		if k, b, err = getString(b); err != nil {
			return nil, nil, err
		}
		if v, b, err = getString(b); err != nil {
			return nil, nil, err
		}
		md.Append(k, v)
	}
	return md, b, nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func marshal(m any) ([]byte, error) {
	pm, ok := m.(proto.Message)
	if !ok {
		return nil, fmt.Errorf("dstgrpc: %T is not a proto message", m)
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(pm)
}

func unmarshal(b []byte, m any) error {
	pm, ok := m.(proto.Message)
	if !ok {
		return fmt.Errorf("dstgrpc: %T is not a proto message", m)
	}
	return proto.Unmarshal(b, pm)
}

// inbox is what the client has sent on one call, read off the
// connection as it arrives, whether or not the handler is receiving, so
// that a client going away ends the call's context at once
// ([client-cancel-ends-handler]).
type inbox struct {
	mu      dst.Mutex // the reader and the handler share the rest
	frames  []inboxFrame
	size    int                // the frames' bytes, bounded by inboxWindow
	gone    bool               // the connection ended
	discard bool               // the handler has returned
	arrived dst.Chan[struct{}] // a frame, or the end
	taken   dst.Chan[struct{}] // room, or discard
}

type inboxFrame struct {
	t byte
	p []byte
}

// inboxWindow is how much a call holds for a handler that isn't
// receiving before the client's sends block: gRPC's stream window.
const inboxWindow = 64 << 10

// read reads f into the inbox until the connection ends.
func (in *inbox) read(w *dst.World, ctx context.Context, cancel context.CancelFunc, f *framer) {
	for {
		t, p, err := f.read()
		if err == nil && in.put(t, p) {
			err = in.awaitRoom(w, ctx, f)
		}
		if err != nil {
			in.mu.Lock()
			in.gone = true
			in.mu.Unlock()
			cancel() // the client hung up
			in.arrived.TrySend(struct{}{})
			return
		}
	}
}

// put holds a frame for the handler, unless it has returned.
func (in *inbox) put(t byte, p []byte) bool {
	in.mu.Lock()
	if in.discard {
		in.mu.Unlock()
		return false
	}
	in.frames = append(in.frames, inboxFrame{t, p})
	in.size += len(p) + 5
	in.mu.Unlock()
	in.arrived.TrySend(struct{}{})
	return true
}

// full reports whether the inbox holds all it will.
func (in *inbox) full() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.size >= inboxWindow && !in.discard
}

// drop throws away what arrives from now on: the handler has returned.
func (in *inbox) drop() {
	in.mu.Lock()
	in.discard = true
	in.mu.Unlock()
	in.taken.TrySend(struct{}{})
}

// awaitRoom waits while the inbox is full. A full inbox isn't reading
// the connection, so it writes a frame the client ignores now and then:
// the write fails once the client has closed it, and awaitRoom returns
// that error.
func (in *inbox) awaitRoom(w *dst.World, ctx context.Context, f *framer) error {
	wait := 50 * time.Millisecond
	var waited time.Duration
	for in.full() && ctx.Err() == nil {
		// After an hour, stop: a timer for ever would hide a deadlock.
		var tc dst.Chan[time.Time]
		if waited < time.Hour {
			tc = w.After(wait)
		}
		ping := false
		dst.Select3(w, dst.OnRecv(in.taken, nil), dst.OnDone(ctx, nil),
			dst.OnRecv(tc, func(time.Time, bool) { ping = true }))
		if ping {
			waited += wait
			wait = min(2*wait, time.Second)
			if err := f.write(fPing, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// next is the client's next frame, or, when it can send no more or the
// call's context has ended, the context's status.
func (in *inbox) next(w *dst.World, ctx context.Context) (byte, []byte, error) {
	for {
		in.mu.Lock()
		if len(in.frames) > 0 {
			fr := in.frames[0]
			in.frames = in.frames[1:]
			in.size -= len(fr.p) + 5
			in.mu.Unlock()
			in.taken.TrySend(struct{}{})
			return fr.t, fr.p, nil
		}
		gone := in.gone
		in.mu.Unlock()
		if gone || ctx.Err() != nil {
			return 0, nil, status.FromContextError(ctx.Err()).Err()
		}
		dst.Select2(w, dst.OnRecv(in.arrived, nil), dst.OnDone(ctx, nil))
	}
}

// serverCall is one call on the server: it implements grpc.ServerStream
// and grpc.ServerTransportStream.
type serverCall struct {
	w          *dst.World
	f          *framer
	in         *inbox
	ctx        context.Context
	cancel     context.CancelFunc // the client is gone
	method     string
	header     metadata.MD
	trailer    metadata.MD
	headerSent bool
	closed     bool // the client sent fCloseSend
}

func (s *Server) serveCall(c net.Conn) {
	defer c.Close()
	f := &framer{c: c, br: bufio.NewReader(c)}
	t, p, err := f.read()
	if err != nil || t != fCallHeader {
		return
	}
	method, rest, err := getString(p)
	if err != nil || len(rest) < 8 {
		return
	}
	timeout := time.Duration(binary.BigEndian.Uint64(rest))
	md, _, err := getMD(rest[8:])
	if err != nil {
		return
	}
	ctx, cancel := dst.WithCancel(s.w, context.Background())
	defer cancel()
	stop := cancel
	s.track(c, cancel)
	if timeout > 0 {
		ctx, cancel = dst.WithTimeout(s.w, ctx, timeout)
		defer cancel()
	}
	call := &serverCall{w: s.w, f: f, cancel: stop, method: method, header: metadata.MD{}, trailer: metadata.MD{}}
	call.in = &inbox{arrived: dst.MakeChan[struct{}](s.w, 1), taken: dst.MakeChan[struct{}](s.w, 1)}
	ctx = peer.NewContext(ctx, &peer.Peer{Addr: c.RemoteAddr(), LocalAddr: c.LocalAddr()})
	ctx = metadata.NewIncomingContext(ctx, md)
	ctx = grpc.NewContextWithServerTransportStream(ctx, transportStream{call})
	call.ctx = ctx
	// The client may cancel (close the connection) at any time.
	readDone := dst.MakeChan[struct{}](s.w, 0)
	s.w.Go(func() {
		defer readDone.Close()
		call.in.read(s.w, ctx, stop, f)
	})

	svcName, mName, ok := splitMethod(method)
	svc := s.services[svcName]
	var reply any
	var handlerErr error
	switch {
	case !ok || svc == nil:
		handlerErr = status.Errorf(codes.Unimplemented, "unknown service %s", svcName)
	case hasMethod(svc, mName):
		md := svc.methods[mName]
		dec := func(m any) error {
			t, p, err := call.in.next(s.w, ctx)
			if err != nil {
				return err
			}
			if t != fMessage {
				return status.Error(codes.Internal, "expected a request message")
			}
			if err := unmarshal(p, m); err != nil {
				return status.Error(codes.Internal, err.Error())
			}
			return nil
		}
		reply, handlerErr = md.Handler(svc.impl, ctx, dec, s.unary)
	case hasStream(svc, mName):
		sd := svc.streams[mName]
		if s.stream != nil {
			info := &grpc.StreamServerInfo{FullMethod: method, IsClientStream: sd.ClientStreams, IsServerStream: sd.ServerStreams}
			handlerErr = s.stream(svc.impl, call, info, sd.Handler)
		} else {
			handlerErr = sd.Handler(svc.impl, call)
		}
	default:
		handlerErr = status.Errorf(codes.Unimplemented, "unknown method %s", mName)
	}
	call.sendHeader()
	if handlerErr == nil && reply != nil {
		b, err := marshal(reply)
		if err != nil {
			handlerErr = status.Error(codes.Internal, err.Error())
		} else {
			f.write(fMessage, b)
		}
	}
	// grpc's conversion ([status-as-grpc]): a status error keeps its
	// code; anything else is a context error's code, or Unknown.
	st, isStatus := status.FromError(handlerErr)
	if !isStatus {
		st = status.FromContextError(handlerErr)
	}
	tb := binary.BigEndian.AppendUint32(nil, uint32(st.Code()))
	tb = putString(tb, st.Message())
	tb = putMD(tb, call.trailer)
	f.write(fTrailer, tb)
	// Linger: let the client read the response and close first. Closing
	// with its frames unread would reset the connection and could destroy
	// the response in flight.
	c.SetReadDeadline(s.w.Now().Add(lingerTimeout))
	call.in.drop()
	readDone.Recv()
}

// lingerTimeout bounds how long a finished call waits for its client.
const lingerTimeout = 30 * time.Second

func hasMethod(s *service, name string) bool { _, ok := s.methods[name]; return ok }
func hasStream(s *service, name string) bool { _, ok := s.streams[name]; return ok }

func splitMethod(m string) (svc, method string, ok bool) {
	m = strings.TrimPrefix(m, "/")
	i := strings.LastIndex(m, "/")
	if i < 0 {
		return "", "", false
	}
	return m[:i], m[i+1:], true
}

// transportStream is what grpc.SetHeader/SendHeader/SetTrailer find in
// the context (its SetTrailer returns an error, unlike ServerStream's).
type transportStream struct{ c *serverCall }

func (t transportStream) Method() string                  { return t.c.method }
func (t transportStream) SetHeader(md metadata.MD) error  { return t.c.SetHeader(md) }
func (t transportStream) SendHeader(md metadata.MD) error { return t.c.SendHeader(md) }
func (t transportStream) SetTrailer(md metadata.MD) error { t.c.SetTrailer(md); return nil }

func (c *serverCall) SetHeader(md metadata.MD) error {
	if c.headerSent {
		return errors.New("dstgrpc: header already sent")
	}
	c.header = metadata.Join(c.header, md)
	return nil
}

func (c *serverCall) SendHeader(md metadata.MD) error {
	if err := c.SetHeader(md); err != nil {
		return err
	}
	return c.sendHeader()
}

func (c *serverCall) sendHeader() error {
	if c.headerSent {
		return nil
	}
	c.headerSent = true
	return c.write(fHeader, putMD(nil, c.header))
}

// write sends one frame of the response. A connection that can't be
// written is a client that is gone: the call's context ends, and the
// error is its status, as grpc's, not the network's.
func (c *serverCall) write(t byte, payload []byte) error {
	if err := c.f.write(t, payload); err != nil {
		c.cancel()
		return status.FromContextError(c.ctx.Err()).Err()
	}
	return nil
}

func (c *serverCall) SetTrailer(md metadata.MD) {
	c.trailer = metadata.Join(c.trailer, md)
}

func (c *serverCall) Context() context.Context { return c.ctx }

func (c *serverCall) SendMsg(m any) error {
	if err := c.ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	if err := c.sendHeader(); err != nil {
		return err
	}
	b, err := marshal(m)
	if err != nil {
		return err
	}
	return c.write(fMessage, b)
}

func (c *serverCall) RecvMsg(m any) error {
	if c.closed {
		return io.EOF
	}
	t, p, err := c.in.next(c.w, c.ctx)
	if err != nil {
		return err
	}
	switch t {
	case fCloseSend:
		c.closed = true
		return io.EOF
	case fMessage:
		return unmarshal(p, m)
	}
	return status.Error(codes.Internal, "unexpected frame")
}

var _ grpc.ServerStream = (*serverCall)(nil)

// ---- client ----

// ClientConn is a client connection: what generated New...Client
// functions take, plus Close.
type ClientConn interface {
	grpc.ClientConnInterface
	Close() error
}

// simTarget is the address a simulated client dials for target, as grpc
// resolves it ([targets-as-grpc]): "host:port" itself; the endpoint of
// a dns or passthrough target ("dns:///db:50051", "dns://8.8.8.8/db:50051");
// an error for any other scheme.
func simTarget(target string) (string, error) {
	scheme, rest, ok := strings.Cut(target, "://")
	if !ok {
		if strings.HasPrefix(target, "unix:") || strings.HasPrefix(target, "unix-abstract:") {
			return "", fmt.Errorf("dstgrpc: target %q: a simulated World's network has no unix sockets", target)
		}
		return target, nil
	}
	switch scheme {
	case "dns", "passthrough":
		_, endpoint, _ := strings.Cut(rest, "/") // after the authority
		if endpoint == "" {
			return "", fmt.Errorf("dstgrpc: target %q has no endpoint", target)
		}
		return endpoint, nil
	}
	return "", fmt.Errorf("dstgrpc: target %q: a simulated World resolves only dns and passthrough targets (host:port)", target)
}

// osNet reports whether w is a real World on the operating system's
// network: its network is the one realworld.Default has.
func osNet(w *dst.World) bool {
	return !dst.Simulated(w) && w.Net() == realworld.Default().Net() //dst:ok real-world: compares networks, runs nothing on it
}

// ownNet is, for a real World with a network of the program's own
// (realworld.Options.Net), what makes grpc dial through it: a context
// dialer on w.Net() ("tcp"), and the target as grpc's passthrough
// resolver hands it to the dialer unchanged, so the operating system's
// resolver never sees it (a target naming a scheme, "dns:///..." or
// "unix:...", is left as it is). ok is false for any other World.
func ownNet(w *dst.World, target string) (string, grpc.DialOption, bool) {
	if dst.Simulated(w) || osNet(w) {
		return target, nil, false
	}
	if !strings.Contains(target, "://") && !strings.HasPrefix(target, "unix:") {
		target = "passthrough:///" + target
	}
	return target, grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
		return w.Net().DialContext(ctx, "tcp", addr)
	}), true
}

// identity is what cc would send as ":authority" and "user-agent".
// grpc works them out from the target and the options (WithAuthority,
// WithUserAgent, ...), which only cc knows and doesn't tell, so they are
// read from its fields.
func identity(cc *grpc.ClientConn) (authority, userAgent string, err error) {
	v := reflect.ValueOf(cc).Elem()
	a := v.FieldByName("authority")
	var u reflect.Value
	if o := v.FieldByName("dopts"); o.Kind() == reflect.Struct {
		if c := o.FieldByName("copts"); c.Kind() == reflect.Struct {
			u = c.FieldByName("UserAgent")
		}
	}
	if a.Kind() != reflect.String || u.Kind() != reflect.String {
		return "", "", fmt.Errorf("dstgrpc: grpc %s keeps a ClientConn's authority and user agent where this adapter doesn't know to look", grpc.Version)
	}
	return a.String(), u.String(), nil
}

type client struct {
	w         *dst.World
	target    string
	authority string
	userAgent string
	unary     grpc.UnaryClientInterceptor
	stream    grpc.StreamClientInterceptor
	mu        dst.Mutex // guards closed: Close runs beside calls
	closed    bool
}

// Close closes the connection: later calls fail with Canceled, as on a
// closed grpc.ClientConn ([closed-conn-refuses]).
func (cc *client) Close() error {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.closed = true
	return nil
}

// errClosing is grpc's error for a call on a closed ClientConn.
var errClosing = status.Error(codes.Canceled, "grpc: the client connection is closing")

// waitForReady reports whether opts ask the call to wait for the server
// (grpc.WaitForReady(true)).
func waitForReady(opts []grpc.CallOption) bool {
	wait := false
	for _, o := range opts {
		if ff, ok := o.(grpc.FailFastCallOption); ok {
			wait = !ff.FailFast
		}
	}
	return wait
}

func (cc *client) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	invoke := func(ctx context.Context, method string, args, reply any, _ *grpc.ClientConn, opts ...grpc.CallOption) error {
		cs, err := cc.open(ctx, method, opts)
		if err != nil {
			return err
		}
		defer cs.finish()
		if err := cs.SendMsg(args); err != nil {
			return cs.toStatus(err)
		}
		if err := cs.CloseSend(); err != nil {
			return cs.toStatus(err)
		}
		err = cs.RecvMsg(reply)
		if err == io.EOF {
			err = status.Error(codes.Internal, "no response message")
		}
		if err == nil {
			// Read through to the trailer: it carries the final status
			// and trailer metadata.
			switch _, end := cs.next(); {
			case end == nil:
				err = status.Error(codes.Internal, "more than one response message")
			case end != io.EOF:
				err = end
			}
		}
		cs.applyCallOptions(opts)
		return err
	}
	if cc.unary != nil {
		return cc.unary(ctx, method, args, reply, nil, invoke, opts...)
	}
	return invoke(ctx, method, args, reply, nil, opts...)
}

func (cc *client) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	streamer := func(ctx context.Context, desc *grpc.StreamDesc, _ *grpc.ClientConn, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		cs, err := cc.open(ctx, method, opts)
		if err != nil {
			return nil, err
		}
		cs.opts = opts
		return cs, nil
	}
	if cc.stream != nil {
		return cc.stream(ctx, desc, nil, method, streamer, opts...)
	}
	return streamer(ctx, desc, nil, method, opts...)
}

// headerOptions is the ":authority" and "content-type" of a call with
// opts, as grpc sets them. A content subtype other than proto names
// another codec, which the simulation doesn't use: the call fails.
func (cc *client) headerOptions(opts []grpc.CallOption) (authority, contentType string, err error) {
	authority, contentType = cc.authority, "application/grpc"
	subtype := ""
	for _, o := range opts {
		switch o := o.(type) {
		case grpc.AuthorityOverrideCallOption:
			authority = o.Authority
		case grpc.ContentSubtypeCallOption:
			subtype = o.ContentSubtype
		}
	}
	switch subtype {
	case "":
	case "proto":
		contentType += "+proto"
	default:
		return "", "", status.Errorf(codes.Internal, "dstgrpc: CallContentSubtype(%q): a simulated World marshals only proto", subtype)
	}
	return authority, contentType, nil
}

func (cc *client) open(ctx context.Context, method string, opts []grpc.CallOption) (*clientCall, error) {
	cc.mu.Lock()
	closed := cc.closed
	cc.mu.Unlock()
	if closed {
		return nil, errClosing
	}
	authority, contentType, err := cc.headerOptions(opts)
	if err != nil {
		return nil, err
	}
	wait := waitForReady(opts)
	c, err := cc.w.Net().DialContext(ctx, "tcp", cc.target)
	// WaitForReady: retry, backing off as grpc's reconnect does (1s,
	// growing 1.6x to 2 minutes, with 20% jitter), until the dial works
	// or ctx ends ([wait-for-ready]).
	for backoff := time.Second; err != nil && wait && ctx.Err() == nil; backoff = min(backoff*8/5, 2*time.Minute) {
		jitter := time.Duration(float64(backoff) * 0.2 * (2*cc.w.Rand().Float64() - 1))
		t := cc.w.NewTimer(backoff + jitter)
		dst.Select2(cc.w, dst.OnRecv(t.C, nil), dst.OnDone(ctx, nil))
		t.Stop()
		if ctx.Err() == nil {
			c, err = cc.w.Net().DialContext(ctx, "tcp", cc.target)
		}
	}
	if err != nil {
		return nil, ctxStatus(ctx, err)
	}
	cs := &clientCall{ctx: ctx, f: &framer{c: c, br: bufio.NewReader(c)}}
	var timeout time.Duration
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
		timeout = max(cc.w.Until(dl), time.Nanosecond)
	}
	// A cancelled call's connection closes at once, received or not, so
	// the server hears of it, as from grpc's RST_STREAM.
	cs.stop = dst.AfterDone(ctx, func() { c.Close() })
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()
	// grpc doesn't send the caller's values of the headers it sets
	// itself.
	for k := range md {
		if reservedHeader(k) {
			delete(md, k)
		}
	}
	md.Set(":authority", authority)
	md.Set("content-type", contentType)
	md.Set("user-agent", cc.userAgent)
	p := putString(nil, method)
	p = binary.BigEndian.AppendUint64(p, uint64(timeout))
	p = putMD(p, md)
	if err := cs.f.write(fCallHeader, p); err != nil {
		cs.finish()
		return nil, cs.toStatus(err)
	}
	return cs, nil
}

// reservedHeader reports whether grpc keeps the metadata key k for
// itself.
func reservedHeader(k string) bool {
	switch k {
	case "content-type", "user-agent", "grpc-message-type", "grpc-encoding", "grpc-message", "grpc-status", "grpc-timeout", "te":
		return true
	}
	return strings.HasPrefix(k, ":")
}

// ctxStatus is the status of a call its connection's err ended: ctx's
// end, if that is behind it. The connection's deadline is ctx's, and may
// fire first at that instant.
func ctxStatus(ctx context.Context, err error) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return status.Error(codes.DeadlineExceeded, "context deadline exceeded")
	case context.Canceled:
		return status.Error(codes.Canceled, "context canceled")
	}
	if _, ok := ctx.Deadline(); ok && errors.Is(err, os.ErrDeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, "context deadline exceeded")
	}
	return status.Error(codes.Unavailable, err.Error())
}

// clientCall is one call on the client: it implements grpc.ClientStream.
type clientCall struct {
	ctx       context.Context
	f         *framer
	stop      func() bool
	opts      []grpc.CallOption
	header    metadata.MD
	gotHeader bool
	trailer   metadata.MD
	pending   [][]byte // messages read while waiting for the header
	done      bool
	err       error
	finished  bool
}

func (cs *clientCall) finish() {
	if !cs.finished {
		cs.finished = true
		cs.stop()
		cs.f.c.Close()
	}
}

func (cs *clientCall) toStatus(err error) error {
	if _, ok := status.FromError(err); ok && err != nil {
		return err
	}
	return ctxStatus(cs.ctx, err)
}

// next reads frames until a message or the end of the call.
func (cs *clientCall) next() ([]byte, error) {
	if len(cs.pending) > 0 {
		m := cs.pending[0]
		cs.pending = cs.pending[1:]
		return m, nil
	}
	for !cs.done {
		t, p, err := cs.f.read()
		if err != nil {
			cs.done, cs.err = true, cs.toStatus(err)
			break
		}
		switch t {
		case fHeader:
			cs.header, _, _ = getMD(p)
			cs.gotHeader = true
		case fMessage:
			return p, nil
		case fTrailer:
			cs.done = true
			code := codes.Code(binary.BigEndian.Uint32(p))
			msg, rest, _ := getString(p[4:])
			cs.trailer, _, _ = getMD(rest)
			if code != codes.OK {
				cs.err = status.Error(code, msg)
			} else {
				cs.err = io.EOF
			}
		}
	}
	return nil, cs.err
}

func (cs *clientCall) Header() (metadata.MD, error) {
	for !cs.gotHeader && !cs.done {
		t, p, err := cs.f.read()
		if err != nil {
			cs.done, cs.err = true, cs.toStatus(err)
			break
		}
		switch t {
		case fHeader:
			cs.header, _, _ = getMD(p)
			cs.gotHeader = true
		case fMessage:
			cs.pending = append(cs.pending, p)
		case fTrailer:
			cs.done = true
			code := codes.Code(binary.BigEndian.Uint32(p))
			msg, rest, _ := getString(p[4:])
			cs.trailer, _, _ = getMD(rest)
			if code != codes.OK {
				cs.err = status.Error(code, msg)
			} else {
				cs.err = io.EOF
			}
		}
	}
	if !cs.gotHeader && cs.err != nil && cs.err != io.EOF {
		return nil, cs.err
	}
	return cs.header, nil
}

func (cs *clientCall) Trailer() metadata.MD { return cs.trailer }

// CloseSend is nil whatever happens, as grpc's: a failure shows in
// RecvMsg.
func (cs *clientCall) CloseSend() error {
	cs.f.write(fCloseSend, nil)
	return nil
}

func (cs *clientCall) Context() context.Context { return cs.ctx }

func (cs *clientCall) SendMsg(m any) error {
	b, err := marshal(m)
	if err != nil {
		return err
	}
	if err := cs.f.write(fMessage, b); err != nil {
		return io.EOF // as grpc-go: the real error comes from RecvMsg
	}
	return nil
}

func (cs *clientCall) RecvMsg(m any) error {
	p, err := cs.next()
	if err != nil {
		if cs.done {
			cs.applyCallOptions(cs.opts)
			cs.finish()
		}
		return err
	}
	return unmarshal(p, m)
}

func (cs *clientCall) applyCallOptions(opts []grpc.CallOption) {
	for _, o := range opts {
		switch o := o.(type) {
		case grpc.HeaderCallOption:
			*o.HeaderAddr = cs.header
		case grpc.TrailerCallOption:
			*o.TrailerAddr = cs.trailer
		case grpc.PeerCallOption:
			*o.PeerAddr = peer.Peer{Addr: cs.f.c.RemoteAddr(), LocalAddr: cs.f.c.LocalAddr()}
		}
	}
}

var _ grpc.ClientStream = (*clientCall)(nil)

// ---- interceptor chaining ----

func chainUnary(a, b grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	if a == nil {
		return b
	}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		return a(ctx, req, info, func(ctx context.Context, req any) (any, error) { return b(ctx, req, info, h) })
	}
}

func chainStream(a, b grpc.StreamServerInterceptor) grpc.StreamServerInterceptor {
	if a == nil {
		return b
	}
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		return a(srv, ss, info, func(srv any, ss grpc.ServerStream) error { return b(srv, ss, info, h) })
	}
}

func chainUnaryClient(a, b grpc.UnaryClientInterceptor) grpc.UnaryClientInterceptor {
	if a == nil {
		return b
	}
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, inv grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return a(ctx, method, req, reply, cc, func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
			return b(ctx, method, req, reply, cc, inv, opts...)
		}, opts...)
	}
}

func chainStreamClient(a, b grpc.StreamClientInterceptor) grpc.StreamClientInterceptor {
	if a == nil {
		return b
	}
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, st grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return a(ctx, desc, cc, method, func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			return b(ctx, desc, cc, method, st, opts...)
		}, opts...)
	}
}
