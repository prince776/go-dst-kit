package dstgrpc_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	hv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
)

// whoSvc reports what its handler's context says about the caller.
type whoSvc struct {
	hv1.UnimplementedHealthServer
	saw dst.Chan[string]
}

func (s whoSvc) Check(ctx context.Context, _ *hv1.HealthCheckRequest) (*hv1.HealthCheckResponse, error) {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil || p.LocalAddr == nil {
		s.saw.Send("no peer")
		return &hv1.HealthCheckResponse{}, nil
	}
	md, _ := metadata.FromIncomingContext(ctx)
	s.saw.Send(fmt.Sprintf("local %s auth %v :authority %q user-agent %q content-type %q k %q", p.LocalAddr, p.AuthInfo,
		md.Get(":authority"), md.Get("user-agent"), md.Get("content-type"), md.Get("k")))
	return &hv1.HealthCheckResponse{}, nil
}

// Verifies: [server-knows-the-caller]
// Fails if: a handler's context lacks the peer, or its metadata's
// ":authority", "user-agent" or "content-type" aren't grpc's (the
// target's or WithAuthority's authority, WithUserAgent's prefix, not the
// caller's own values of those keys), or grpc.Peer doesn't give the
// server's address; in either World.
func TestServerKnowsTheCaller(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		svc := whoSvc{saw: dst.MakeChan[string](srv, 1)}
		s := dstgrpc.NewServer(srv)
		hv1.RegisterHealthServer(s, svc)
		srv.Go(func() { s.Serve(ln) })
		defer s.Stop()
		at := ln.Addr().String()

		for _, c := range []struct {
			target           string
			opts             []grpc.DialOption
			authority, agent string
		}{
			{at, nil, at, "grpc-go/" + grpc.Version},
			{"dns:///" + at, nil, at, "grpc-go/" + grpc.Version},
			{"passthrough:///" + at, []grpc.DialOption{grpc.WithUserAgent("app/1"), grpc.WithAuthority("kv.example")}, "kv.example", "app/1 grpc-go/" + grpc.Version},
		} {
			if name == "real" && c.target == "dns:///"+at {
				continue // the machine's resolver
			}
			conn, err := dstgrpc.NewClient(cli, c.target, append(c.opts, grpc.WithTransportCredentials(insecure.NewCredentials()))...)
			if err != nil {
				t.Fatal(err)
			}
			ctx := metadata.AppendToOutgoingContext(context.Background(), "k", "v", "user-agent", "mine", "content-type", "text/mine")
			var p peer.Peer
			if _, err := hv1.NewHealthClient(conn).Check(ctx, &hv1.HealthCheckRequest{}, grpc.Peer(&p)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			conn.Close()
			if p.Addr == nil {
				t.Errorf("%s %s: grpc.Peer gave nothing", name, c.target)
				continue
			}
			want := fmt.Sprintf("local %s auth <nil> :authority %q user-agent %q content-type %q k %q", p.Addr,
				[]string{c.authority}, []string{c.agent}, []string{"application/grpc"}, []string{"v"})
			if got, _ := svc.saw.Recv(); got != want {
				t.Errorf("%s %s: the handler saw\n%s\nwant\n%s", name, c.target, got, want)
			}
		}
	})
}

// Verifies: [server-knows-the-caller]
// Fails if: a handler doesn't see the authority and content type that
// grpc.CallAuthority and grpc.CallContentSubtype("proto") give a call,
// or the next call keeps them, in either World; or a simulated call
// with another content subtype succeeds.
func TestCallOptionsReachTheServer(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		svc := whoSvc{saw: dst.MakeChan[string](srv, 1)}
		s := dstgrpc.NewServer(srv)
		hv1.RegisterHealthServer(s, svc)
		srv.Go(func() { s.Serve(ln) })
		defer s.Stop()
		at := ln.Addr().String()
		conn := dial(t, cli, at)
		defer conn.Close()
		check := func(opts ...grpc.CallOption) error {
			_, err := hv1.NewHealthClient(conn).Check(context.Background(), &hv1.HealthCheckRequest{}, opts...)
			return err
		}
		for _, c := range []struct {
			opts                   []grpc.CallOption
			authority, contentType string
		}{
			{[]grpc.CallOption{grpc.CallAuthority("kv.example"), grpc.CallContentSubtype("Proto")}, "kv.example", "application/grpc+proto"},
			{nil, at, "application/grpc"},
		} {
			if err := check(c.opts...); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got, _ := svc.saw.Recv()
			want := fmt.Sprintf(":authority %q user-agent [\"grpc-go/%s\"] content-type %q", []string{c.authority}, grpc.Version, []string{c.contentType})
			if !strings.Contains(got, want) {
				t.Errorf("%s: the handler saw %s, want %s", name, got, want)
			}
		}
		if name == "sim" {
			if err := check(grpc.CallContentSubtype("json")); status.Code(err) != codes.Internal || !strings.Contains(err.Error(), "only proto") {
				t.Errorf("%s: a json call: %v", name, err)
			}
		}
	})
}
