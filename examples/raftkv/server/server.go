// Package server runs a raftkv node for real: OS files, HTTP between peers,
// a wall-clock ticker, and an HTTP key-value API compatible with
// raftexample's.
//
// All concurrency lives here, at the edge. The node is owned by exactly one
// goroutine (Server.loop), and everything else (HTTP handlers, peer
// senders, the ticker) talks to that goroutine over channels. This split is
// what lets the simulator drive the same node deterministically:
// production adds goroutines around the state machine, never inside it.
//
// Verified:
//   - [real-cluster] Three real servers commit writes made on any node and serve
//     them linearizably from every node. This runs over real HTTP and real
//     files, with snapshots enabled.
//
// Children: Server
// Depends on: raftkv, osplatform
package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/examples/raftkv"
	"github.com/prince776/go-dst-kit/osplatform"
)

// ---- server ----

type Server struct {
	id    uint64
	peers map[uint64]string // id -> base URL
	node  *raftkv.Node

	inbox   chan []byte
	submits chan submit
	stop    chan struct{}
	done    chan struct{}
	waiters map[uint64]chan raftkv.Response // owned by loop
	seq     uint64                          // owned by loop

	sendq map[uint64]chan []byte
	hc    *http.Client
	wg    sync.WaitGroup
}

type submit struct {
	req raftkv.Request
	ch  chan raftkv.Response
}

type httpTransport struct{ s *Server }

// Send never blocks: if a peer's queue is full the message is dropped,
// which raft tolerates.
func (t httpTransport) Send(to uint64, p []byte) {
	q, ok := t.s.sendq[to]
	if !ok {
		return
	}
	select {
	case q <- bytes.Clone(p):
	default:
	}
}

func NewServer(id uint64, peers map[uint64]string, dir string, cfg raftkv.Config) (*Server, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	s := &Server{
		id: id, peers: peers,
		inbox:   make(chan []byte, 1024),
		submits: make(chan submit, 256),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		waiters: map[uint64]chan raftkv.Response{},
		sendq:   map[uint64]chan []byte{},
		hc:      &http.Client{Timeout: 2 * time.Second},
	}
	for pid := range peers {
		if pid != id {
			s.sendq[pid] = make(chan []byte, 1024)
		}
	}
	cfg.ID = id
	for pid := range peers {
		cfg.Peers = append(cfg.Peers, pid)
	}
	node, err := raftkv.Open(cfg, raftkv.Env{
		FS:        osplatform.OSFS{Dir: dir},
		Transport: httpTransport{s},
		Rand:      osplatform.Rand{},
		Reply:     s.onReply,
	})
	if err != nil {
		return nil, err
	}
	s.node = node
	return s, nil
}

// onReply runs on the loop goroutine (called from inside node methods).
func (s *Server) onReply(r raftkv.Response) {
	if ch, ok := s.waiters[r.Seq]; ok {
		delete(s.waiters, r.Seq)
		ch <- r
	}
}

func (s *Server) Start() {
	for pid, q := range s.sendq {
		s.wg.Add(1)
		go s.sender(s.peers[pid], q)
	}
	go s.loop()
}

func (s *Server) Stop() {
	close(s.stop)
	<-s.done
	s.wg.Wait()
}

func (s *Server) loop() {
	defer close(s.done)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var err error
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			err = s.node.Tick()
		case p := <-s.inbox:
			err = s.node.Receive(p)
		case sub := <-s.submits:
			s.seq++
			sub.req.Client = s.id // one logical client per server
			sub.req.Seq = s.seq
			s.waiters[s.seq] = sub.ch
			err = s.node.Submit(sub.req)
		}
		if err != nil {
			log.Fatalf("node %d: %v", s.id, err)
		}
	}
}

func (s *Server) sender(base string, q chan []byte) {
	defer s.wg.Done()
	for {
		select {
		case <-s.stop:
			return
		case p := <-q:
			resp, err := s.hc.Post(base+"/raft", "application/octet-stream", bytes.NewReader(p))
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}
	}
}

// Do submits a request and waits for its outcome.
func (s *Server) Do(req raftkv.Request, timeout time.Duration) (raftkv.Response, error) {
	ch := make(chan raftkv.Response, 1)
	select {
	case s.submits <- submit{req, ch}:
	case <-time.After(timeout):
		return raftkv.Response{}, errors.New("busy")
	}
	select {
	case r := <-ch:
		if r.Err != "" {
			return r, errors.New(r.Err)
		}
		return r, nil
	case <-time.After(timeout):
		return raftkv.Response{}, errors.New("timeout (outcome unknown)")
	}
}

// Handler serves the peer endpoint (/raft) and a raftexample-compatible key
// API (PUT /key with the value as body, GET /key).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /raft", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		select {
		case s.inbox <- b:
		default: // overloaded: drop, raft will retry
		}
	})
	mux.HandleFunc("/{key...}", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		switch r.Method {
		case http.MethodPut:
			v, _ := io.ReadAll(r.Body)
			if _, err := s.Do(raftkv.Request{Op: raftkv.OpPut, Key: key, Value: string(v)}, 5*time.Second); err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			resp, err := s.Do(raftkv.Request{Op: raftkv.OpGet, Key: key}, 5*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			if !resp.Found {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(resp.Value))
		default:
			w.Header().Set("Allow", "PUT, GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	return mux
}

// DefaultConfig mirrors raftexample's settings.
func DefaultConfig() raftkv.Config {
	return raftkv.Config{
		ElectionTick:   10,
		HeartbeatTick:  1,
		SnapshotEvery:  10000,
		CatchUpEntries: 10000,
		MaxSizePerMsg:  1 << 20,
		MaxInflight:    256,
	}
}

func ParseID(s string) (uint64, error) {
	id, err := strconv.ParseUint(s, 10, 64)
	if err != nil || id == 0 {
		return 0, fmt.Errorf("bad id %q", s)
	}
	return id, nil
}
