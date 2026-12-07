package old

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dstgrpc"
)

var (
	unary   grpc.UnaryServerInterceptor
	stream  grpc.StreamServerInterceptor
	cUnary  grpc.UnaryClientInterceptor
	cStream grpc.StreamClientInterceptor
)

func setup(w *dst.World) {
	srv := dstgrpc.NewServer(w, dstgrpc.UnaryInterceptor(unary), dstgrpc.StreamInterceptor(stream))
	_ = srv
	srv2 := dstgrpc.NewServerExact(w, grpc.UnaryInterceptor(unary))
	_ = srv2
	srv3 := dstgrpc.NewServer(w, dstgrpc.RealServerOptions(grpc.MaxRecvMsgSize(1024)))
	_ = srv3
	var sopt dstgrpc.ServerOption = dstgrpc.UnaryInterceptor(unary)
	srv4 := dstgrpc.NewServer(w, sopt)
	_ = srv4
}

func dial(w *dst.World) error {
	cc, err := dstgrpc.NewClient(w, "db:50051", dstgrpc.WithUnaryInterceptor(cUnary), dstgrpc.WithStreamInterceptor(cStream))
	if err != nil {
		return err
	}
	defer cc.Close()
	cc2, err := dstgrpc.NewClientExact(w, "db:50051", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer cc2.Close()
	cc3, err := dstgrpc.NewClient(w, "db:50051")
	if err != nil {
		return err
	}
	defer cc3.Close()
	cc4, err := dstgrpc.NewClient(w, "db:50051", dstgrpc.RealDialOptions(grpc.WithAuthority("db")))
	if err != nil {
		return err
	}
	defer cc4.Close()
	var dopt dstgrpc.DialOption = dstgrpc.RealDialOptions(grpc.WithAuthority("db"))
	cc5, err := dstgrpc.NewClient(w, "db:50051", dopt)
	if err != nil {
		return err
	}
	defer cc5.Close()
	return nil
}
