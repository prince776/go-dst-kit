package old

import "github.com/prince776/go-dst-kit/dsttest"

var required = []string{"a quorum"}

func setup(h *dsttest.Harness) {
	h.Expect("leader elected", "fault: link.cut")
	h.Expect(required...)
}
