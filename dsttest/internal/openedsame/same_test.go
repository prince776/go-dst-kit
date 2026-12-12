package openedsame

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [opened-site]
// When the program and the fake share a package (an ordinary internal
// test: program in prog.go, fake and wrapper in fake_test.go), the open
// site is the program's line, not the fake's, with and without a service
// host.
// Fails if: the report names fake_test.go, or lacks prog.go's ReadFirst.
func TestSamePackageSite(t *testing.T) {
	for _, svc := range []bool{false, true} {
		res := dsttest.RunSeed(1, dsttest.Options{Faults: fault.Mix{}, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Leaks: true}, func(h *dsttest.Harness) {
			if svc {
				h.Service("blob", func(w *dst.World) { w.Sleep(time.Hour) })
			}
			h.Host("app", func(w *dst.World) {
				_ = ReadFirst(dst.WithWorld(context.Background(), w), fakeStore{w}, "k1")
				w.Sleep(time.Hour)
			})
		}, nil)
		if res.Err == nil {
			t.Fatalf("svc=%v: the leak was not caught", svc)
		}
		msg := res.Err.Error()
		if !strings.Contains(msg, "openedsame.ReadFirst") || !strings.Contains(msg, "prog.go") || strings.Contains(msg, "fake_test.go") {
			t.Errorf("svc=%v: the site is not the program's line:\n%s", svc, msg)
		}
	}
}
