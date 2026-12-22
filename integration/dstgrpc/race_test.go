package dstgrpc_test

import (
	"context"
	"io"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	hv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
)

// raceEcho is echo with a Chat that answers from a goroutine of its own
// while it receives, and a Collect that receives nothing until its
// caller is gone, so what was sent waits for it.
type raceEcho struct {
	echo
	w *dst.World
}

func (s raceEcho) Chat(st grpc.BidiStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	got := dst.MakeChan[struct{}](s.w, 100)
	sent := dst.MakeChan[struct{}](s.w, 0)
	s.w.Go(func() {
		defer sent.Close()
		for {
			if _, ok := got.Recv(); !ok || st.Send(&emptypb.Empty{}) != nil {
				return
			}
		}
	})
	defer func() { got.Close(); sent.Recv() }()
	for {
		if _, err := st.Recv(); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		got.Send(struct{}{})
	}
}

func (s raceEcho) Collect(st grpc.ClientStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	dst.Done(st.Context()).Recv()
	for {
		if _, err := st.Recv(); err != nil {
			return err
		}
	}
}

// Verifies: [client-cancel-ends-handler], [services-run-unchanged]
// Fails if: under go test -race, race detection reports a data race in
// the adapter for a unary call, a stream sending both ways at once, a
// cancelled call holding more than its handler took, two calls at once
// or a Stop beside them; or a call doesn't end as it should.
func TestNoDataRaces(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 20, Race: true, FaultPhase: time.Second}, func(h *dsttest.Harness) {
		var server *dstgrpc.Server
		h.Host("srv", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:1")
			if err != nil {
				return
			}
			server = dstgrpc.NewServer(w)
			hv1.RegisterHealthServer(server, errHealth{})
			server.RegisterService(&emptyDesc, raceEcho{w: w})
			server.Serve(ln)
		})
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			conn, err := dstgrpc.NewClient(w, "srv:1", grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				h.T("call").Fatal(err)
			}
			unary := func() {
				if _, err := hv1.NewHealthClient(conn).Check(context.Background(), &hv1.HealthCheckRequest{}); err != nil {
					h.T("call").Errorf("unary: %v", err)
				}
			}
			chat := func() {
				st, err := echoClient{conn}.Chat(context.Background())
				if err != nil {
					h.T("call").Fatal(err)
				}
				w.Go(func() {
					for range 5 {
						st.Send(&emptypb.Empty{})
					}
					st.CloseSend()
				})
				n := 0
				for {
					if _, err := st.Recv(); err == io.EOF {
						break
					} else if err != nil {
						h.T("call").Fatal(err)
					}
					n++
				}
				if n != 5 {
					h.T("call").Errorf("chat: %d answers", n)
				}
			}
			cancelled := func() {
				ctx, cancel := dst.WithCancel(w, context.Background())
				st, err := conn.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true}, "/echo.Echo/Collect")
				if err != nil {
					h.T("call").Fatal(err)
				}
				w.Go(func() {
					for range 100 {
						if st.SendMsg(wrapperspb.Bytes(make([]byte, 1<<10))) != nil {
							return
						}
					}
				})
				w.Sleep(200 * time.Millisecond)
				cancel()
				if err := st.RecvMsg(&emptypb.Empty{}); status.Code(err) != codes.Canceled {
					h.T("call").Errorf("cancelled: %v", err)
				}
			}
			unary()
			chat()
			cancelled()
			done := dst.MakeChan[struct{}](w, 0)
			for _, call := range []func(){unary, unary, chat, cancelled} {
				w.Go(func() { call(); done.Send(struct{}{}) })
			}
			for range 4 {
				done.Recv()
			}
			conn.Close()
			server.Stop()
		})
	})
}
