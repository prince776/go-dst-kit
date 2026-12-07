package old

import (
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func TestSometimes(t *testing.T) {
	dsttest.Sweep(t, dsttest.Options{Seeds: 1}, func(h *dsttest.Harness) {
		h.Expect("leader elected", "fault: link.cut"); h.Expect("a quorum")
		h.Sometimes("stays in setup")
		h.Host("a", func(w *dst.World) {
			h.Sometimes("leader elected")
			h.Sometimes("got a reply")
			w.Sleep(0)
		})
		h.Always("checks", func() error {
			h.Sometimes("in a check")
			return nil
		})
	})
}
