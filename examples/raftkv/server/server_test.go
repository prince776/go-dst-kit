package server

import (
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/examples/raftkv"
)

// TestLaw_RealCluster runs three nodes over real HTTP and real files. It shows
// that the code the simulator tests is the code that runs.
func TestLaw_RealCluster(t *testing.T) {
	const n = 3
	lns := make([]net.Listener, n)
	peers := map[uint64]string{}
	for i := range n {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		lns[i] = ln
		peers[uint64(i+1)] = "http://" + ln.Addr().String()
	}
	servers := make([]*Server, n)
	for i := range n {
		cfg := DefaultConfig()
		cfg.SnapshotEvery = 5 // exercise snapshots for real too
		cfg.CatchUpEntries = 2
		s, err := NewServer(uint64(i+1), peers, t.TempDir(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		servers[i] = s
		s.Start()
		srv := &http.Server{Handler: s.Handler()}
		go srv.Serve(lns[i])
		t.Cleanup(func() { srv.Close(); s.Stop() })
	}

	// Writes on every node, then reads of every key from every node.
	deadline := time.Now().Add(20 * time.Second)
	for i := range 12 {
		s := servers[i%n]
		for {
			_, err := s.Do(raftkv.Request{Op: raftkv.OpPut, Key: fmt.Sprintf("k%d", i), Value: fmt.Sprintf("v%d", i)}, 2*time.Second)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("put k%d: %v", i, err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	for i := range 12 {
		for _, s := range servers {
			r, err := s.Do(raftkv.Request{Op: raftkv.OpGet, Key: fmt.Sprintf("k%d", i)}, 5*time.Second)
			if err != nil || !r.Found || r.Value != fmt.Sprintf("v%d", i) {
				t.Fatalf("node %d get k%d = %+v, %v", s.id, i, r, err)
			}
		}
	}
}
