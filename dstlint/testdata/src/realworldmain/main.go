// A simulated program: main makes the real World; nothing else may.
//
//dst:simulated
package main

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

type Server struct{ w *dst.World }

func NewServer(w *dst.World) *Server { return &Server{w: w} }

func main() {
	w := realworld.Default() // fine: the entry point, where the real World is meant
	_ = NewServer(w)
	_ = NewServer(realworld.New(realworld.Options{}))
	func() { _ = realworld.Default() }() // still main's
}

func serve(w *dst.World) *Server {
	if w == nil {
		w = realworld.Default() // want `realworld.Default is the real World`
	}
	return NewServer(w)
}

var _ = serve
