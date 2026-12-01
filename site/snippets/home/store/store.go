// Package store stands in for the home page's replicated store.
//
//dst:simulated
package store

import "github.com/prince776/go-dst-kit/dst"

// Serve runs a replica until its process ends.
func Serve(w *dst.World, name string) { w.Sleep(1 << 62) }
