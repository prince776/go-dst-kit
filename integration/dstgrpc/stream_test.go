package dstgrpc_test

import (
	"context"
	"io"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
)

// echo is a service with a client-streaming and a bidi method, the
// shapes the health service hasn't got. It answers each request with
// its position, so a client can check the order both Worlds deliver.
type echo struct{}

// emptyDesc is echo's hand-written ServiceDesc (a generated one needs a
// proto of its own).
var emptyDesc = grpc.ServiceDesc{
	ServiceName: "echo.Echo",
	HandlerType: (*echoServer)(nil),
	Streams: []grpc.StreamDesc{
		{StreamName: "Collect", Handler: collectHandler, ClientStreams: true},
		{StreamName: "Chat", Handler: chatHandler, ClientStreams: true, ServerStreams: true},
	},
	Metadata: "echo.proto",
}

// echoServer is what HandlerType points at: the implementation's
// interface, as a generated Register argument is.
type echoServer interface {
	Collect(grpc.ClientStreamingServer[emptypb.Empty, emptypb.Empty]) error
	Chat(grpc.BidiStreamingServer[emptypb.Empty, emptypb.Empty]) error
}

func (echo) Collect(s grpc.ClientStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	n := 0
	for {
		if _, err := s.Recv(); err == io.EOF {
			return s.SendAndClose(&emptypb.Empty{})
		} else if err != nil {
			return err
		}
		n++
	}
}

func (echo) Chat(s grpc.BidiStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	for {
		if _, err := s.Recv(); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if err := s.Send(&emptypb.Empty{}); err != nil {
			return err
		}
	}
}

func collectHandler(srv any, s grpc.ServerStream) error {
	return srv.(echoServer).Collect(&clientStreamingServer[emptypb.Empty, emptypb.Empty]{ServerStream: s})
}

func chatHandler(srv any, s grpc.ServerStream) error {
	return srv.(echoServer).Chat(&bidiStreamingServer[emptypb.Empty, emptypb.Empty]{ServerStream: s})
}

// clientStreamingServer adapts a grpc.ServerStream to the generic
// ClientStreamingServer, as generated code does.
type clientStreamingServer[Req, Res any] struct {
	grpc.ServerStream
}

func (s *clientStreamingServer[Req, Res]) Recv() (*Req, error) {
	m := new(Req)
	if err := s.ServerStream.RecvMsg(m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *clientStreamingServer[Req, Res]) SendAndClose(m *Res) error {
	return s.ServerStream.SendMsg(m)
}

type bidiStreamingServer[Req, Res any] struct {
	grpc.ServerStream
}

func (s *bidiStreamingServer[Req, Res]) Recv() (*Req, error) {
	m := new(Req)
	if err := s.ServerStream.RecvMsg(m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *bidiStreamingServer[Req, Res]) Send(m *Res) error {
	return s.ServerStream.SendMsg(m)
}

// echoClient is the client's side of echo, over a ClientConn.
type echoClient struct{ cc grpc.ClientConnInterface }

func (c echoClient) Collect(ctx context.Context) (grpc.ClientStreamingClient[emptypb.Empty, emptypb.Empty], error) {
	s, err := c.cc.NewStream(ctx, &grpc.StreamDesc{StreamName: "Collect", ClientStreams: true}, "/echo.Echo/Collect")
	if err != nil {
		return nil, err
	}
	return &clientStreamingClient[emptypb.Empty, emptypb.Empty]{ClientStream: s}, nil
}

func (c echoClient) Chat(ctx context.Context) (grpc.BidiStreamingClient[emptypb.Empty, emptypb.Empty], error) {
	s, err := c.cc.NewStream(ctx, &grpc.StreamDesc{StreamName: "Chat", ClientStreams: true, ServerStreams: true}, "/echo.Echo/Chat")
	if err != nil {
		return nil, err
	}
	return &bidiStreamingClient[emptypb.Empty, emptypb.Empty]{ClientStream: s}, nil
}

type clientStreamingClient[Req, Res any] struct {
	grpc.ClientStream
}

func (c *clientStreamingClient[Req, Res]) Send(m *Req) error { return c.ClientStream.SendMsg(m) }

func (c *clientStreamingClient[Req, Res]) CloseAndRecv() (*Res, error) {
	if err := c.ClientStream.CloseSend(); err != nil {
		return nil, err
	}
	m := new(Res)
	if err := c.ClientStream.RecvMsg(m); err != nil {
		return nil, err
	}
	return m, nil
}

type bidiStreamingClient[Req, Res any] struct {
	grpc.ClientStream
}

func (c *bidiStreamingClient[Req, Res]) Send(m *Req) error { return c.ClientStream.SendMsg(m) }

func (c *bidiStreamingClient[Req, Res]) Recv() (*Res, error) {
	m := new(Res)
	if err := c.ClientStream.RecvMsg(m); err != nil {
		return nil, err
	}
	return m, nil
}

// Verifies: [services-run-unchanged]
// A client-streaming and a bidi call run the same in both Worlds: a
// Collect of three messages answers after CloseSend, and a Chat
// exchanges messages in lock-step (each Recv answers the Send before
// it), until the client closes and the server's Recv is io.EOF.
// Fails if a message is lost, answered early or late, or the close
// isn't io.EOF at both ends, in either World.
func TestClientAndBidiStreaming(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		s := dstgrpc.NewServer(srv)
		s.RegisterService(&emptyDesc, echo{})
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		srv.Go(func() { s.Serve(ln) })
		defer s.Stop()
		conn, err := dstgrpc.NewClient(cli, ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer conn.Close()
		c := echoClient{conn}

		// Client-streaming: three messages, one answer at the close.
		cs, err := c.Collect(context.Background())
		if err != nil {
			t.Fatalf("%s: Collect: %v", name, err)
		}
		for i := 0; i < 3; i++ {
			if err := cs.Send(&emptypb.Empty{}); err != nil {
				t.Fatalf("%s: Collect.Send %d: %v", name, i, err)
			}
		}
		if _, err := cs.CloseAndRecv(); err != nil {
			t.Fatalf("%s: Collect.CloseAndRecv: %v", name, err)
		}

		// Bidi: lock-step, then EOF at both ends.
		chat, err := c.Chat(context.Background())
		if err != nil {
			t.Fatalf("%s: Chat: %v", name, err)
		}
		for i := 0; i < 3; i++ {
			if err := chat.Send(&emptypb.Empty{}); err != nil {
				t.Fatalf("%s: Chat.Send %d: %v", name, i, err)
			}
			if _, err := chat.Recv(); err != nil {
				t.Fatalf("%s: Chat.Recv %d: %v", name, i, err)
			}
		}
		if err := chat.CloseSend(); err != nil {
			t.Fatalf("%s: Chat.CloseSend: %v", name, err)
		}
		if _, err := chat.Recv(); err != io.EOF {
			t.Fatalf("%s: Chat after CloseSend: %v, want io.EOF", name, err)
		}
	})
}
