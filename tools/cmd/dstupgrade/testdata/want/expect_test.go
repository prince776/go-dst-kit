package old

import "github.com/prince776/go-dst-kit/dsttest"

var required = []string{"a quorum"}

func setup(h *dsttest.Harness) {
	marker := h.Sometimes("leader elected") // TODO(dstupgrade)
	marker = h.Sometimes("fault: link.cut") // TODO(dstupgrade)
	for _, name := range required {
		marker1 := h.Sometimes(name) // TODO(dstupgrade)
	}
}
