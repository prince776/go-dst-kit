package dsttest

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/runhook"
)

func init() {
	runhook.New = func(t testing.TB, opts, setup any) runhook.Runner {
		t.Helper()
		return hooked{newRunner(t, opts.(Options), setup.(func(h *Harness)))}
	}
}

// hooked is a runner for internal/runhook.
type hooked struct{ r *runner }

func (h hooked) Run(paths []any, off []string, faultPhase time.Duration) []any {
	ps := make([]Path, len(paths))
	for i, p := range paths {
		ps[i] = p.(Path)
	}
	var out []any
	for _, res := range h.r.Run(ps, variant{Off: off, FaultPhase: faultPhase}) {
		out = append(out, res)
	}
	return out
}

func (h hooked) Close() { h.r.Close() }
