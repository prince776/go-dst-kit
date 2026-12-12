package dsttest

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/runhook"
)

func init() {
	runhook.New = func(t testing.TB, opts, setup any) runhook.Runner {
		t.Helper()
		return hooked{newRunner(t, opts.(Options), setup.(func(h *Harness)))}
	}
	runhook.RaceOffWhy = func(t testing.TB) string {
		if *flagInProcess || !execution.Supported() || t.Name() == "" {
			return inProcessWhy(Options{}, t)
		}
		return ""
	}
	runhook.InProcess = func(opts any) any {
		o := opts.(Options)
		o.inProcess = true
		return o
	}
}

// hooked is a runner for internal/runhook.
type hooked struct{ r *runner }

func (h hooked) Run(paths []any, off []string, faultPhase time.Duration) []any {
	ps := make([]Path, len(paths))
	for i, p := range paths {
		ps[i] = p.(Path)
	}
	var results []Result
	if h.r.skip { // a worker's earlier runner: what it returned in the test's process
		results = make([]Result, len(ps))
		copy(results, h.r.replayed().Results)
	} else {
		results = h.r.Run(ps, variant{Off: off, FaultPhase: faultPhase})
		h.r.done(Report{Results: results})
	}
	var out []any
	for _, res := range results {
		out = append(out, res)
	}
	return out
}

func (h hooked) Close() { h.r.Close() }
