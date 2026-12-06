package dstgrpc_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	hv1 "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/prince776/go-dst-kit/integration/dstgrpc"
	"github.com/prince776/go-dst-kit/realworld"
)

// refusingNet records each dial and refuses it: nothing can reach the
// operating system's network through it.
type refusingNet struct {
	mu    sync.Mutex
	calls []string
}

var errRefused = errors.New("refusingNet: refused")

func (n *refusingNet) note(s string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, s)
}
func (n *refusingNet) Listen(network, address string) (net.Listener, error) {
	n.note("listen " + network + " " + address)
	return nil, errRefused
}
func (n *refusingNet) Dial(network, address string) (net.Conn, error) {
	n.note("dial " + network + " " + address)
	return nil, errRefused
}
func (n *refusingNet) DialContext(_ context.Context, network, address string) (net.Conn, error) {
	n.note("dialctx " + network + " " + address)
	return nil, errRefused
}
func (n *refusingNet) ListenPacket(network, address string) (net.PacketConn, error) {
	n.note("listenpacket " + network + " " + address)
	return nil, errRefused
}

// Verifies: [own-net-dials-it]
// Fails if: in a real World with a network of the program's own, a call
// through NewClient or NewClient doesn't dial through it (with the
// target's address as given), or reaches the operating system's network
// (a real server listening at that address accepts a connection).
func TestOwnNetDialsIt(t *testing.T) {
	real, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) {
		t.Skipf("no real listener in this sandbox: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer real.Close()
	var leaked atomic.Int32
	go func() {
		for {
			c, err := real.Accept()
			if err != nil {
				return
			}
			leaked.Add(1)
			c.Close()
		}
	}()
	addr := real.Addr().String()
	for _, name := range []string{"NewClient", "NewClient"} {
		n := &refusingNet{}
		w := realworld.New(realworld.Options{Net: n})
		var cc dstgrpc.ClientConn
		if name == "NewClient" {
			cc, err = dstgrpc.NewClient(w, addr)
		} else {
			cc, err = dstgrpc.NewClient(w, addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := hv1.NewHealthClient(cc).Check(ctx, &hv1.HealthCheckRequest{}, grpc.WaitForReady(false))
		cancel()
		if err == nil || !strings.Contains(err.Error(), errRefused.Error()) {
			t.Errorf("%s: the call ended with %v, want the given Net's refusal", name, err)
		}
		if c, ok := cc.(interface{ Close() error }); ok {
			c.Close()
		}
		n.mu.Lock()
		calls := strings.Join(n.calls, "; ")
		n.mu.Unlock()
		if !strings.HasPrefix(calls, "dialctx tcp "+addr) {
			t.Errorf("%s: the Net saw %q, want a dial of tcp %s", name, calls, addr)
		}
	}
	time.Sleep(50 * time.Millisecond) // a leaked dial would have been accepted by now
	if k := leaked.Load(); k > 0 {
		t.Errorf("%d connections reached the operating system's network", k)
	}
}
