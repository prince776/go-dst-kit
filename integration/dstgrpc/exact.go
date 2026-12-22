package dstgrpc

import (
	"errors"
	"fmt"
	"reflect"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/prince776/go-dst-kit/dst"
)

// NewServer is grpc.NewServer for w, taking grpc's own options: in
// the real World it is grpc.NewServer(opts...) itself, untouched. In a
// simulated World the options are checked by grpc.NewServer (so what
// panics there panics here), an interceptor given with grpc's own option
// panics ([plain-interceptor-refused]), and the interceptors made with
// the options below (UnaryInterceptorOption, ChainUnaryInterceptorOption,
// ...) run in grpc's order; other options (credentials, message sizes,
// keepalive) don't apply to the simulated transport. dstmigrate rewrites
// grpc.UnaryInterceptor and the rest to these, and reports options it
// can't see through.
func NewServer(w *dst.World, opts ...grpc.ServerOption) *Server {
	if !dst.Simulated(w) {
		return &Server{w: w, real: grpc.NewServer(opts...), services: map[string]*service{}}
	}
	grpc.NewServer(opts...).Stop() // grpc's own checks, its panics
	s := &Server{w: w, services: map[string]*service{}}
	var unary grpc.UnaryServerInterceptor
	var stream grpc.StreamServerInterceptor
	var chainU []grpc.UnaryServerInterceptor
	var chainS []grpc.StreamServerInterceptor
	for _, o := range opts {
		if _, ok := o.(serverOption); !ok && serverIntercepts(o) {
			panic("dstgrpc: NewServer: " + errPlainInterceptor + "(dstgrpc.UnaryInterceptorOption, StreamInterceptorOption, ChainUnaryInterceptorOption, ChainStreamInterceptorOption)")
		}
		if c, ok := o.(serverOption); ok {
			if c.unary != nil {
				unary = c.unary
			}
			if c.stream != nil {
				stream = c.stream
			}
			chainU = append(chainU, c.chainUnary...)
			chainS = append(chainS, c.chainStream...)
		}
	}
	// grpc's order: the single interceptor outermost, then the chain.
	if unary != nil {
		chainU = append([]grpc.UnaryServerInterceptor{unary}, chainU...)
	}
	if stream != nil {
		chainS = append([]grpc.StreamServerInterceptor{stream}, chainS...)
	}
	for _, i := range chainU {
		s.unary = chainUnary(s.unary, i)
	}
	for _, i := range chainS {
		s.stream = chainStream(s.stream, i)
	}
	return s
}

// errPlainInterceptor is why an interceptor given with grpc's own
// option is refused in a simulation: it would not run.
const errPlainInterceptor = "an interceptor given with grpc's own option can't be seen by a simulation and would not run: use this package's "

// serverIntercepts reports whether o installs an interceptor.
func serverIntercepts(o grpc.ServerOption) bool {
	with, without := grpc.NewServer(o), grpc.NewServer()
	defer with.Stop()
	defer without.Stop()
	field := func(s *grpc.Server) reflect.Value { return reflect.ValueOf(s).Elem().FieldByName("opts") }
	return addsInterceptor(field(with), field(without))
}

// dialIntercepts reports whether o installs an interceptor. An option
// that grpc.NewClient refuses here installs none: NewClient has already
// checked them together.
func dialIntercepts(o grpc.DialOption) bool {
	creds := grpc.WithTransportCredentials(insecure.NewCredentials())
	with, err := grpc.NewClient("passthrough:///probe", creds, o)
	if err != nil {
		return false
	}
	defer with.Close()
	without, err := grpc.NewClient("passthrough:///probe", creds)
	if err != nil {
		return false
	}
	defer without.Close()
	field := func(cc *grpc.ClientConn) reflect.Value { return reflect.ValueOf(cc).Elem().FieldByName("dopts") }
	return addsInterceptor(field(with), field(without))
}

// addsInterceptor reports whether grpc's options with hold an
// interceptor that without (which may hold grpc's own default) don't.
// grpc has no way to ask, so the fields are read.
func addsInterceptor(with, without reflect.Value) bool {
	added := false
	for _, name := range []string{"unaryInt", "streamInt", "chainUnaryInts", "chainStreamInts"} {
		var f, base reflect.Value
		if with.Kind() == reflect.Struct && without.Kind() == reflect.Struct {
			f, base = with.FieldByName(name), without.FieldByName(name)
		}
		switch f.Kind() {
		case reflect.Func:
			added = added || f.Pointer() != base.Pointer()
		case reflect.Slice:
			added = added || f.Len() > base.Len()
		default:
			panic(fmt.Sprintf("dstgrpc: grpc %s keeps its interceptors where this adapter doesn't know to look", grpc.Version))
		}
	}
	return added
}

// serverOption is a grpc.ServerOption that also carries its interceptors
// for a simulated World.
type serverOption struct {
	grpc.ServerOption
	unary       grpc.UnaryServerInterceptor
	stream      grpc.StreamServerInterceptor
	chainUnary  []grpc.UnaryServerInterceptor
	chainStream []grpc.StreamServerInterceptor
}

// UnaryInterceptorOption is grpc.UnaryInterceptor, carried into a
// simulated World by NewServer.
func UnaryInterceptorOption(i grpc.UnaryServerInterceptor) grpc.ServerOption {
	return serverOption{ServerOption: grpc.UnaryInterceptor(i), unary: i}
}

// StreamInterceptorOption is grpc.StreamInterceptor, carried into a
// simulated World by NewServer.
func StreamInterceptorOption(i grpc.StreamServerInterceptor) grpc.ServerOption {
	return serverOption{ServerOption: grpc.StreamInterceptor(i), stream: i}
}

// ChainUnaryInterceptorOption is grpc.ChainUnaryInterceptor, carried
// into a simulated World by NewServer.
func ChainUnaryInterceptorOption(is ...grpc.UnaryServerInterceptor) grpc.ServerOption {
	return serverOption{ServerOption: grpc.ChainUnaryInterceptor(is...), chainUnary: is}
}

// ChainStreamInterceptorOption is grpc.ChainStreamInterceptor, carried
// into a simulated World by NewServer.
func ChainStreamInterceptorOption(is ...grpc.StreamServerInterceptor) grpc.ServerOption {
	return serverOption{ServerOption: grpc.ChainStreamInterceptor(is...), chainStream: is}
}

// NewClient is grpc.NewClient for w, taking grpc's own options: in
// the real World it is grpc.NewClient(target, opts...) itself, with no
// default added (no credentials fails as it does there). In a simulated
// World the options are checked by grpc.NewClient, which doesn't
// connect (so its errors are grpc's, word for word: "no transport
// security set" among them), an interceptor given with grpc's own option
// is refused, and the interceptors made with the options
// below run in grpc's order; other options don't apply to the simulated
// transport.
func NewClient(w *dst.World, target string, opts ...grpc.DialOption) (ClientConn, error) {
	if !dst.Simulated(w) {
		if t, dial, ok := ownNet(w, target); ok { // a network of the program's own: dial through it
			target, opts = t, append(opts[:len(opts):len(opts)], dial)
		}
		cc, err := grpc.NewClient(target, opts...)
		if err != nil {
			return nil, err // not a typed-nil *grpc.ClientConn
		}
		return cc, nil
	}
	check, err := grpc.NewClient(target, opts...)
	if err != nil {
		return nil, err
	}
	check.Close()
	addr, err := simTarget(target)
	if err != nil {
		return nil, err
	}
	authority, agent, err := identity(check)
	if err != nil {
		return nil, err
	}
	cc := &client{w: w, target: addr, authority: authority, userAgent: agent}
	var unary grpc.UnaryClientInterceptor
	var stream grpc.StreamClientInterceptor
	var chainU []grpc.UnaryClientInterceptor
	var chainS []grpc.StreamClientInterceptor
	for _, o := range opts {
		if _, ok := o.(dialOption); !ok && dialIntercepts(o) {
			return nil, errors.New("dstgrpc: NewClient: " + errPlainInterceptor + "(dstgrpc.WithUnaryInterceptorOption, WithStreamInterceptorOption, WithChainUnaryInterceptorOption, WithChainStreamInterceptorOption)")
		}
		if c, ok := o.(dialOption); ok {
			if c.unary != nil {
				unary = c.unary // a later one replaces it, as in grpc
			}
			if c.stream != nil {
				stream = c.stream
			}
			chainU = append(chainU, c.chainUnary...)
			chainS = append(chainS, c.chainStream...)
		}
	}
	if unary != nil {
		chainU = append([]grpc.UnaryClientInterceptor{unary}, chainU...)
	}
	if stream != nil {
		chainS = append([]grpc.StreamClientInterceptor{stream}, chainS...)
	}
	for _, i := range chainU {
		cc.unary = chainUnaryClient(cc.unary, i)
	}
	for _, i := range chainS {
		cc.stream = chainStreamClient(cc.stream, i)
	}
	return cc, nil
}

// dialOption is a grpc.DialOption that also carries its interceptors for
// a simulated World.
type dialOption struct {
	grpc.DialOption
	unary       grpc.UnaryClientInterceptor
	stream      grpc.StreamClientInterceptor
	chainUnary  []grpc.UnaryClientInterceptor
	chainStream []grpc.StreamClientInterceptor
}

// WithUnaryInterceptorOption is grpc.WithUnaryInterceptor, carried into
// a simulated World by NewClient.
func WithUnaryInterceptorOption(i grpc.UnaryClientInterceptor) grpc.DialOption {
	return dialOption{DialOption: grpc.WithUnaryInterceptor(i), unary: i}
}

// WithStreamInterceptorOption is grpc.WithStreamInterceptor, carried
// into a simulated World by NewClient.
func WithStreamInterceptorOption(i grpc.StreamClientInterceptor) grpc.DialOption {
	return dialOption{DialOption: grpc.WithStreamInterceptor(i), stream: i}
}

// WithChainUnaryInterceptorOption is grpc.WithChainUnaryInterceptor,
// carried into a simulated World by NewClient.
func WithChainUnaryInterceptorOption(is ...grpc.UnaryClientInterceptor) grpc.DialOption {
	return dialOption{DialOption: grpc.WithChainUnaryInterceptor(is...), chainUnary: is}
}

// WithChainStreamInterceptorOption is grpc.WithChainStreamInterceptor,
// carried into a simulated World by NewClient.
func WithChainStreamInterceptorOption(is ...grpc.StreamClientInterceptor) grpc.DialOption {
	return dialOption{DialOption: grpc.WithChainStreamInterceptor(is...), chainStream: is}
}
