package old

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
)

var (
	unary   grpc.UnaryServerInterceptor
	stream  grpc.StreamServerInterceptor
	cUnary  grpc.UnaryClientInterceptor
	cStream grpc.StreamClientInterceptor
)

func setup(w *dst.World) {
	srv := dstgrpc.NewServer(w, dstgrpc.UnaryInterceptorOption(unary), dstgrpc.StreamInterceptorOption(stream))
	_ = srv
	srv2 := dstgrpc.NewServer(w, grpc.UnaryInterceptor(unary))
	_ = srv2
	srv3 := dstgrpc.NewServer(w, grpc.MaxRecvMsgSize(1024))
	_ = srv3
	var sopt grpc.ServerOption = dstgrpc.UnaryInterceptorOption(unary)
	srv4 := dstgrpc.NewServer(w, sopt)
	_ = srv4
}

func dial(w *dst.World) error {
	cc, err := dstgrpc.NewClient(w, "db:50051", grpc.WithTransportCredentials(insecure.NewCredentials()), dstgrpc.WithUnaryInterceptorOption(cUnary), dstgrpc.WithStreamInterceptorOption(cStream))
	if err != nil {
		return err
	}
	defer cc.Close()
	cc2, err := dstgrpc.NewClient(w, "db:50051", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer cc2.Close()
	cc3, err := dstgrpc.NewClient(w, "db:50051", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer cc3.Close()
	cc4, err := dstgrpc.NewClient(w, "db:50051", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithAuthority("db"))
	if err != nil {
		return err
	}
	defer cc4.Close()
	var dopt grpc.DialOption = dstgrpc.RealDialOptions(grpc.WithAuthority("db"))
	cc5, err := dstgrpc.NewClient(w, "db:50051", grpc.WithTransportCredentials(insecure.NewCredentials()), dopt)
	if err != nil {
		return err
	}
	defer cc5.Close()
	return nil
}
