package dstgrpc_test

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// stopEcho's Collect runs until its context ends.
type stopEcho struct {
	echo
	w     *dst.World
	begun *dst.Int64
	ended *dst.Int64
}

func (s stopEcho) Collect(st grpc.ClientStreamingServer[emptypb.Empty, emptypb.Empty]) error {
	s.begun.Add(1)
	dst.Done(st.Context()).Recv()
	s.ended.Add(1)
	return nil
}

// Verifies: [stop-ends-calls]
// Fails if: over 400 seeds, a Stop that comes while a call is arriving
// (its connection accepted, its handler not begun) leaves the handler
// running or its client waiting a minute later; or no seed's Stop comes
// while a call is arriving, or none after a handler began (it would test
// nothing).
func TestStopEndsArrivingCalls(t *testing.T) {
	before, after := 0, 0
	for seed := uint64(1); seed <= 400; seed++ {
		r := simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) {
			var opened, begun, ended, answered dst.Int64
			ln, err := w.Net().Listen("tcp", "main:1")
			if err != nil {
				t.Fatal(err)
			}
			srv := dstgrpc.NewServer(w)
			srv.RegisterService(&emptyDesc, stopEcho{w: w, begun: &begun, ended: &ended})
			w.Go(func() { srv.Serve(ln) })
			w.Go(func() {
				defer answered.Add(1)
				conn, err := dstgrpc.NewClient(w, "main:1", grpc.WithTransportCredentials(insecure.NewCredentials()))
				if err != nil {
					t.Error(err)
					return
				}
				st, err := conn.NewStream(context.Background(), &grpc.StreamDesc{ClientStreams: true}, "/echo.Echo/Collect")
				if err == nil {
					opened.Add(1)
					st.RecvMsg(&emptypb.Empty{})
				}
			})
			w.Sleep(time.Duration(w.Rand().IntN(2000)) * time.Microsecond)
			arriving, begunBy := opened.Load() > 0, begun.Load() > 0
			srv.Stop()
			w.Sleep(time.Minute)
			switch {
			case begunBy:
				after++
			case arriving:
				before++
			}
			if begun.Load() != ended.Load() || answered.Load() != 1 {
				t.Errorf("seed %d: a minute after Stop: %d handlers began, %d ended, %d of 1 clients answered", seed, begun.Load(), ended.Load(), answered.Load())
			}
		})
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
	}
	t.Logf("Stop came while the call was arriving in %d seeds, after its handler began in %d", before, after)
	if before == 0 || after == 0 {
		t.Errorf("Stop came while the call was arriving in %d seeds, after its handler began in %d: want both", before, after)
	}
}
