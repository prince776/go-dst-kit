// Package realtests is simulated code whose ordinary tests run on the
// real World (dstmigrate -tests -test-world 'realworld.New(...)').
package realtests

import "github.com/prince776/go-dst-kit/dst"

func Wait(w *dst.World) { w.Sleep(0) }
