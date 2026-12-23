package dstgrpc_test

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
)

// cancelSvc's handlers report how their call ended. Chat receives until
// it fails; Collect never receives, only waits on its context.
type cancelSvc struct {
	w     *dst.World
	ended dst.Chan[string]
}

func (s cancelSvc) Chat(st grpc.BidiStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	for {
		if _, err := st.Recv(); err != nil {
			serr := st.Send(&emptypb.Empty{})
			s.ended.Send("recv " + status.Code(err).String() + ", send failed " + yes(serr != nil) + ", ctx " + st.Context().Err().Error())
			return err
		}
	}
}

func (s cancelSvc) Collect(st grpc.ClientStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	dst.Done(st.Context()).Recv()
	s.ended.Send("ctx " + st.Context().Err().Error())
	return nil
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// Verifies: [client-cancel-ends-handler]
// Fails if: after the client cancels without receiving again, a handler
// waiting in Recv doesn't get Canceled (or can still send), or one only
// waiting on its context isn't told, including with more sent than the
// server holds for it; or a handler's context ends before the client
// cancels; or the client's CloseSend after cancelling fails. In either
// World.
func TestCancelEndsStreamHandler(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		svc := cancelSvc{w: srv, ended: dst.MakeChan[string](srv, 4)}
		s := dstgrpc.NewServer(srv)
		s.RegisterService(&emptyDesc, svc)
		srv.Go(func() { s.Serve(ln) })
		defer s.Stop()
		conn := dial(t, cli, ln.Addr().String())
		defer conn.Close()

		for _, c := range []struct {
			name, method string
			messages     int
			size         int
			want         string
		}{
			{"receiving", "Chat", 1, 1, "recv Canceled, send failed yes, ctx context canceled"},
			{"not receiving", "Collect", 1, 1, "ctx context canceled"},
			{"more than it holds", "Collect", 1000, 1 << 10, "ctx context canceled"},
		} {
			ctx, cancel := dst.WithCancel(cli, context.Background())
			st, err := conn.NewStream(ctx, &grpc.StreamDesc{StreamName: c.method, ClientStreams: true, ServerStreams: c.method == "Chat"}, "/echo.Echo/"+c.method)
			if err != nil {
				t.Fatal(err)
			}
			sent := dst.MakeChan[error](cli, 1)
			cli.Go(func() {
				var err error
				for i := 0; i < c.messages && err == nil; i++ {
					err = st.SendMsg(wrapperspb.Bytes(make([]byte, c.size)))
				}
				sent.Send(err)
			})
			cli.Sleep(300 * time.Millisecond)
			if v, _, ok := svc.ended.TryRecv(); ok {
				t.Fatalf("%s %s: the handler ended before the cancel: %s", name, c.name, v)
			}
			cancel()
			ctx2, cancel2 := dst.WithTimeout(cli, context.Background(), 10*time.Second)
			dst.Select2(cli,
				dst.OnRecv(svc.ended, func(got string, _ bool) {
					if got != c.want {
						t.Errorf("%s %s: the handler: %s", name, c.name, got)
					}
				}),
				dst.OnDone(ctx2, func() { t.Errorf("%s %s: the handler wasn't told", name, c.name) }))
			cancel2()
			if err, _ := sent.Recv(); err != nil && err != io.EOF {
				t.Errorf("%s %s: the client's sends: %v", name, c.name, err)
			}
			if err := st.CloseSend(); err != nil {
				t.Errorf("%s %s: CloseSend: %v", name, c.name, err)
			}
			if err := st.RecvMsg(&emptypb.Empty{}); status.Code(err) != codes.Canceled {
				t.Errorf("%s %s: the client's Recv: %v", name, c.name, err)
			}
		}
	})
}

// flood's Chat only sends, until that fails.
type flood struct {
	cancelSvc
}

func (s flood) Chat(st grpc.BidiStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	big := wrapperspb.Bytes(make([]byte, 100<<10))
	for {
		if err := st.SendMsg(big); err != nil {
			s.ended.Send(fmt.Sprint(status.Code(err), ", ctx ", st.Context().Err()))
			return err
		}
	}
}

// Verifies: [client-cancel-ends-handler]
// Fails if: a handler blocked sending to a client that isn't receiving,
// when the client cancels, gets anything but Canceled and a cancelled
// context; in either World.
func TestCancelEndsBlockedSend(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		svc := flood{cancelSvc{w: srv, ended: dst.MakeChan[string](srv, 1)}}
		s := dstgrpc.NewServer(srv)
		s.RegisterService(&emptyDesc, svc)
		srv.Go(func() { s.Serve(ln) })
		defer s.Stop()
		conn := dial(t, cli, ln.Addr().String())
		defer conn.Close()
		ctx, cancel := dst.WithCancel(cli, context.Background())
		if _, err := conn.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/echo.Echo/Chat"); err != nil {
			t.Fatal(err)
		}
		cli.Sleep(500 * time.Millisecond) // the handler is stuck in Send
		if v, _, ok := svc.ended.TryRecv(); ok {
			t.Fatalf("%s: the handler ended before the cancel: %s", name, v)
		}
		cancel()
		if got, _ := svc.ended.Recv(); got != "Canceled, ctx context canceled" {
			t.Errorf("%s: the handler's Send: %s", name, got)
		}
	})
}
