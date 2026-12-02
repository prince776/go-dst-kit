package setupstate

import "github.com/prince776/go-dst-kit/dsttest"

var boots int

// hook is read by the package's code, in the run.
var hook int

func Use() int { return hook }

// Not a test file: not reported.
func Sweep() {
	n := 0
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) { n++ })
	_ = n
}
