package dstgrpc_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [plain-interceptor-refused]
// Fails if: a simulated NewServer or NewClient takes an interceptor
// given with any of grpc's own four options, or refuses this package's
// options or an option that installs none.
func TestPlainInterceptorRefused(t *testing.T) {
	var (
		us grpc.UnaryServerInterceptor = func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			return h(ctx, req)
		}
		ss grpc.StreamServerInterceptor = func(srv any, st grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			return h(srv, st)
		}
		uc grpc.UnaryClientInterceptor = func(ctx context.Context, m string, req, reply any, cc *grpc.ClientConn, inv grpc.UnaryInvoker, o ...grpc.CallOption) error {
			return inv(ctx, m, req, reply, cc, o...)
		}
		sc grpc.StreamClientInterceptor = func(ctx context.Context, d *grpc.StreamDesc, cc *grpc.ClientConn, m string, s grpc.Streamer, o ...grpc.CallOption) (grpc.ClientStream, error) {
			return s(ctx, d, cc, m, o...)
		}
	)
	res := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		server := func(o grpc.ServerOption) (refused string) {
			defer func() {
				if r := recover(); r != nil {
					refused = fmt.Sprint(r)
				}
			}()
			dstgrpc.NewServer(w, o).Stop()
			return ""
		}
		client := func(o grpc.DialOption) string {
			cc, err := dstgrpc.NewClient(w, "srv:1", grpc.WithTransportCredentials(insecure.NewCredentials()), o)
			if err != nil {
				return err.Error()
			}
			cc.Close()
			return ""
		}
		for i, o := range []grpc.ServerOption{grpc.UnaryInterceptor(us), grpc.StreamInterceptor(ss), grpc.ChainUnaryInterceptor(us), grpc.ChainStreamInterceptor(ss)} {
			if got := server(o); !strings.Contains(got, "would not run") {
				t.Errorf("server option %d: %q", i, got)
			}
		}
		for i, o := range []grpc.DialOption{grpc.WithUnaryInterceptor(uc), grpc.WithStreamInterceptor(sc), grpc.WithChainUnaryInterceptor(uc), grpc.WithChainStreamInterceptor(sc)} {
			if got := client(o); !strings.Contains(got, "would not run") {
				t.Errorf("dial option %d: %q", i, got)
			}
		}
		for i, o := range []grpc.ServerOption{dstgrpc.UnaryInterceptorOption(us), dstgrpc.ChainStreamInterceptorOption(ss), grpc.MaxRecvMsgSize(1)} {
			if got := server(o); got != "" {
				t.Errorf("server option %d refused: %s", i, got)
			}
		}
		for i, o := range []grpc.DialOption{dstgrpc.WithStreamInterceptorOption(sc), dstgrpc.WithChainUnaryInterceptorOption(uc), grpc.WithUserAgent("x")} {
			if got := client(o); got != "" {
				t.Errorf("dial option %d refused: %s", i, got)
			}
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}
