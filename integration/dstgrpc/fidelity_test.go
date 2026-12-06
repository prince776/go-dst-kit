package dstgrpc_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	hv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dstgrpc"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

// bothWorlds runs body in the real World (server and client one World)
// and in a simulation (a server machine "srv"). A sandbox that forbids
// binding a port (EPERM) runs the simulated half only; any other
// listener failure fails the test, so CI runs the real half.
func bothWorlds(t *testing.T, body func(name string, srv, cli *dst.World, addr string)) {
	t.Helper()
	rw := realworld.New(realworld.Options{})
	ln, err := rw.Net().Listen("tcp", "127.0.0.1:0")
	switch {
	case err == nil:
		ln.Close()
		body("real", rw, rw, "127.0.0.1:0")
	case errors.Is(err, syscall.EPERM):
		t.Logf("real World skipped: %v", err)
	default:
		t.Fatalf("real World listener: %v", err)
	}
	sim := simworld.New(simworld.Options{Seed: 1})
	m := sim.Machine("srv")
	if res := sim.Run(func(w *dst.World) { body("sim", m.World, w, "srv:50051") }); res.Err != nil {
		t.Fatalf("sim: %v", res.Err)
	}
}

// errHealth's Check returns the error its request names.
type errHealth struct{ hv1.UnimplementedHealthServer }

func (errHealth) Check(ctx context.Context, req *hv1.HealthCheckRequest) (*hv1.HealthCheckResponse, error) {
	switch req.Service {
	case "deadline":
		return nil, fmt.Errorf("downstream: %w", context.DeadlineExceeded)
	case "canceled":
		return nil, fmt.Errorf("downstream: %w", context.Canceled)
	case "notfound":
		return nil, status.Error(codes.NotFound, "no such thing")
	case "plain":
		return nil, errors.New("plain")
	}
	return &hv1.HealthCheckResponse{}, nil
}

func serve(t *testing.T, srv *dst.World, addr string, impl hv1.HealthServer) (*dstgrpc.Server, net.Listener) {
	t.Helper()
	ln, err := srv.Net().Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	s := dstgrpc.NewServer(srv)
	hv1.RegisterHealthServer(s, impl)
	srv.Go(func() { s.Serve(ln) })
	return s, ln
}

func dial(t *testing.T, w *dst.World, target string) dstgrpc.ClientConn {
	t.Helper()
	conn, err := dstgrpc.NewClient(w, target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

// Verifies: [status-as-grpc]
// Fails if: a handler's wrapped context.DeadlineExceeded or Canceled
// doesn't reach the client as DeadlineExceeded or Canceled, a status
// error loses its code, or a plain error isn't Unknown, in either World.
func TestStatusAsGRPC(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		s, ln := serve(t, srv, addr, errHealth{})
		defer s.Stop()
		conn := dial(t, cli, ln.Addr().String())
		defer conn.Close()
		for svc, want := range map[string]codes.Code{"deadline": codes.DeadlineExceeded, "canceled": codes.Canceled, "notfound": codes.NotFound, "plain": codes.Unknown} {
			_, err := hv1.NewHealthClient(conn).Check(context.Background(), &hv1.HealthCheckRequest{Service: svc})
			if status.Code(err) != want {
				t.Errorf("%s: %s: got %v, want %v", name, svc, err, want)
			}
		}
	})
}

// Verifies: [targets-as-grpc]
// Fails if: a dns:/// or passthrough:/// target doesn't reach its
// server in either World, or a unix: target isn't refused by the
// simulated NewClient and NewClient.
func TestTargetsAsGRPC(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		s, ln := serve(t, srv, addr, errHealth{})
		defer s.Stop()
		for _, target := range []string{"dns:///" + ln.Addr().String(), "passthrough:///" + ln.Addr().String()} {
			conn := dial(t, cli, target)
			ctx, cancel := dst.WithTimeout(cli, context.Background(), 5*time.Second)
			_, err := hv1.NewHealthClient(conn).Check(ctx, &hv1.HealthCheckRequest{})
			cancel()
			conn.Close()
			if err != nil {
				t.Errorf("%s: %s: %v", name, target, err)
			}
		}
		if name == "sim" {
			if _, err := dstgrpc.NewClient(cli, "unix:/tmp/x.sock", grpc.WithTransportCredentials(insecure.NewCredentials())); err == nil {
				t.Errorf("sim: NewClient took a unix: target")
			}
			if _, err := dstgrpc.NewClient(cli, "unix:/tmp/x.sock"); err == nil {
				t.Errorf("sim: NewClient took a unix: target")
			}
		}
	})
}

// Verifies: [closed-conn-refuses]
// Fails if: a call on a closed ClientConn succeeds, or fails with another
// code than Canceled, in either World (the negative: the same call before
// Close succeeds).
func TestClosedConnRefuses(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		s, ln := serve(t, srv, addr, errHealth{})
		defer s.Stop()
		conn := dial(t, cli, ln.Addr().String())
		c := hv1.NewHealthClient(conn)
		if _, err := c.Check(context.Background(), &hv1.HealthCheckRequest{}); err != nil {
			t.Fatalf("%s: before Close: %v", name, err)
		}
		conn.Close()
		_, err := c.Check(context.Background(), &hv1.HealthCheckRequest{})
		if status.Code(err) != codes.Canceled {
			t.Errorf("%s: after Close: %v, want Canceled", name, err)
		}
		if _, err := c.Watch(context.Background(), &hv1.HealthCheckRequest{}); status.Code(err) != codes.Canceled && name == "sim" {
			t.Errorf("%s: stream after Close: %v, want Canceled", name, err)
		}
	})
}

// blockHealth's Check waits for its context, recording that it ended.
type blockHealth struct {
	hv1.UnimplementedHealthServer
	ended dst.Chan[error]
}

func (b blockHealth) Check(ctx context.Context, req *hv1.HealthCheckRequest) (*hv1.HealthCheckResponse, error) {
	dst.Done(ctx).Recv()
	b.ended.TrySend(ctx.Err())
	return nil, ctx.Err()
}

// Verifies: [stop-ends-calls]
// Fails if: after Stop a call being served keeps its handler waiting (its
// context not cancelled) or its client waiting until its own 1h deadline,
// the client's error isn't Unavailable, Serve doesn't return nil, or a
// Serve on the stopped server doesn't return grpc.ErrServerStopped, in
// either World.
func TestStopEndsCalls(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		ln, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		b := blockHealth{ended: dst.MakeChan[error](srv, 1)}
		s := dstgrpc.NewServer(srv)
		hv1.RegisterHealthServer(s, b)
		served := dst.MakeChan[error](srv, 1)
		srv.Go(func() { served.Send(s.Serve(ln)) })
		conn := dial(t, cli, ln.Addr().String())
		defer conn.Close()
		srv.Go(func() { srv.Sleep(500 * time.Millisecond); s.Stop() })
		ctx, cancel := dst.WithTimeout(cli, context.Background(), time.Hour)
		defer cancel()
		start := cli.Now()
		_, err = hv1.NewHealthClient(conn).Check(ctx, &hv1.HealthCheckRequest{})
		if took := cli.Since(start); status.Code(err) != codes.Unavailable || took > 30*time.Second {
			t.Errorf("%s: call across Stop: %v after %v, want Unavailable at once", name, err, took)
		}
		if herr, _ := b.ended.Recv(); herr == nil {
			t.Errorf("%s: the handler's context wasn't cancelled", name)
		}
		if err, _ := served.Recv(); err != nil {
			t.Errorf("%s: Serve after Stop: %v, want nil", name, err)
		}
		ln2, err := srv.Net().Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Serve(ln2); !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("%s: Serve on a stopped server: %v, want ErrServerStopped", name, err)
		}
	})
}

// Verifies: [wait-for-ready]
// Fails if: a WaitForReady call fails while its server isn't up yet
// (it starts 300ms later) instead of waiting for it, or a call without
// it waits instead of failing at once with Unavailable, in either World.
func TestWaitForReady(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		if name == "real" { // a free port, to listen on later
			ln, err := srv.Net().Listen("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			addr = ln.Addr().String()
			ln.Close()
		}
		conn := dial(t, cli, addr)
		defer conn.Close()
		c := hv1.NewHealthClient(conn)
		if _, err := c.Check(context.Background(), &hv1.HealthCheckRequest{}); status.Code(err) != codes.Unavailable {
			t.Fatalf("%s: fail-fast call with no server: %v, want Unavailable", name, err)
		}
		up := dst.MakeChan[*dstgrpc.Server](srv, 1)
		srv.Go(func() {
			srv.Sleep(300 * time.Millisecond)
			s, _ := serve(t, srv, addr, errHealth{})
			up.Send(s)
		})
		ctx, cancel := dst.WithTimeout(cli, context.Background(), 10*time.Second)
		defer cancel()
		_, err := c.Check(ctx, &hv1.HealthCheckRequest{}, grpc.WaitForReady(true))
		if err != nil {
			t.Errorf("%s: WaitForReady call: %v", name, err)
		}
		s, _ := up.Recv()
		s.Stop()
	})
}

// Verifies: [service-info]
// Fails if: GetServiceInfo misses a registered service or method (or a
// stream's direction) in either World, or reflection.Register doesn't
// take a Server.
func TestServiceInfo(t *testing.T) {
	bothWorlds(t, func(name string, srv, cli *dst.World, addr string) {
		s := dstgrpc.NewServer(srv)
		hv1.RegisterHealthServer(s, errHealth{})
		reflection.Register(s)
		info := s.GetServiceInfo()["grpc.health.v1.Health"]
		got := fmt.Sprint(info.Methods)
		for _, want := range []string{"{Check false false}", "{List false false}", "{Watch false true}"} {
			if !contains(got, want) {
				t.Errorf("%s: health methods %s lack %s", name, got, want)
			}
		}
		if _, ok := s.GetServiceInfo()["grpc.reflection.v1.ServerReflection"]; !ok {
			t.Errorf("%s: reflection isn't registered: %v", name, s.GetServiceInfo())
		}
		s.Stop()
	})
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
