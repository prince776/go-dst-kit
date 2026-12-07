package old

import (
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func TestSometimes(t *testing.T) {
	dsttest.Sweep(t, dsttest.Options{Seeds: 1}, func(h *dsttest.Harness) {
		marker := h.Sometimes("leader elected") // TODO(dstupgrade)
		marker = h.Sometimes("fault: link.cut") // TODO(dstupgrade)
		marker1 := h.Sometimes("a quorum")      // TODO(dstupgrade)
		h.Sometimes("stays in setup")
		h.Host("a", func(w *dst.World) {
			h.Mark("leader elected")
			h.Mark("got a reply")
			w.Sleep(0)
		})
		h.Always("checks", func() error {
			h.Mark("in a check")
			return nil
		})
	})
}
