// Package kv stands in for the workload guide's replicated store.
//
//dst:simulated
package kv

import "github.com/prince776/go-dst-kit/dst"

type Server struct {
	w *dst.World
	// OnLeaderChange, if set, is called when the replica becomes leader
	// in place of another.
	OnLeaderChange func()
}

// Start recovers a replica from w.FS().
func Start(w *dst.World, name string, peers []string) *Server { return &Server{w: w} }

// Serve serves until the process ends.
func (s *Server) Serve() { s.w.Sleep(1 << 62) }

// IsLeader reports whether the replica leads, and in which term.
func (s *Server) IsLeader() (bool, uint64) { return false, 0 }
