package dsttest

import (
	"errors"
	"math"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/execution"
)

// sink keeps what a test allocated alive (and written to, so the pages
// are resident) until the test ends.
var sink [][]byte

// hog is a setup whose host holds mb MiB for the rest of the run (kept),
// or allocates and drops it (not kept), over ~1000 steps.
func hog(mb int, kept bool) func(h *Harness) {
	return func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			b := make([]byte, mb<<20)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			if kept {
				sink = append(sink, b)
				defer func() { sink = nil }()
			}
			for range 1000 {
				w.Sleep(time.Millisecond)
			}
		})
	}
}

func heapOpts(b execution.Budget, inProcess bool) Options {
	return Options{Parallel: 1, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, budget: &b, inProcess: inProcess}
}

// Verifies: [heap-limit]
// Fails if: a seed that holds 200 MiB under a 64 MiB limit doesn't fail
// as a LimitError "heap:" naming its size and the limit (in a worker
// and in this process); one that holds 8 MiB, or garbage it dropped, or
// runs under no limit (heap 0), fails; the failure is rerun for
// determinism (a divergence is reported), bundled, or its
// fingerprint differs from the same run's under no limit up to the step
// it ended at.
func TestHeapLimit(t *testing.T) {
	t.Cleanup(func() { sink = nil })
	for _, mode := range []string{"worker", "in-process"} {
		t.Run(mode, func(t *testing.T) {
			inProc := mode == "in-process"
			if !inProc {
				needWorkers(t)
			}
			big := execution.Budget{Heap: 64 << 20}
			path := []Path{{Seed: 1}}
			// Every runner first (see the package doc's "Worker processes"),
			// then the checks.
			type out struct {
				res Result
				div *Divergence
			}
			run := func(b execution.Budget, setup func(h *Harness)) out {
				r := newRunner(t, heapOpts(b, inProc), setup)
				defer r.Close()
				res, div := r.runAll(path, 1, false)
				return out{res[0], div[0]}
			}
			fail := run(big, hog(200, true))
			nolimit := run(execution.Budget{}, hog(200, true))
			small := run(big, hog(8, true))
			garbage := run(big, hog(200, false))

			res := fail.res
			var lim *LimitError
			if !errors.As(res.Err, &lim) || !lim.heap || !strings.HasPrefix(lim.Message, "heap: ") {
				t.Fatalf("a seed holding 200 MiB under 64 MiB: err = %v, want a heap LimitError", res.Err)
			}
			for _, want := range []string{"MiB", "64 MiB", "-dst.budget heap:", "may not reproduce"} {
				if !strings.Contains(lim.Message, want) {
					t.Errorf("message %q lacks %q", lim.Message, want)
				}
			}
			if res.Kind != "limit" {
				t.Errorf("kind %q, want limit", res.Kind)
			}
			if fail.div != nil {
				t.Errorf("a heap failure was reported as nondeterminism: %v", fail.div)
			}
			if _, err := (&runner{t: t}).bundle(Result{Err: res.Err}); err == nil && bundleDir(t.Name(), 1, Path{Seed: 1}) != "" {
				t.Errorf("a heap failure was bundled")
			}
			if !isHeapLimit(decodeErrForTest(res.Err)) {
				t.Errorf("the heap mark didn't survive encoding")
			}
			// The same run, under no limit, passes and runs on: the check
			// ended the failed run early and added nothing else.
			if nolimit.res.Err != nil {
				t.Errorf("the same seed under no limit: %v", nolimit.res.Err)
			}
			if res.Steps >= nolimit.res.Steps {
				t.Errorf("the failed run took %d steps, the unlimited one %d: the check ended nothing", res.Steps, nolimit.res.Steps)
			}
			if small.res.Err != nil {
				t.Errorf("8 MiB under 64 MiB: %v", small.res.Err)
			}
			if garbage.res.Err != nil {
				t.Errorf("200 MiB of garbage under 64 MiB: %v", garbage.res.Err)
			}
		})
	}
}

func decodeErrForTest(err error) error { return encodeErr(err).decode() }

// Verifies: [heap-limit]
// Fails if: a seed holding 200 MiB under a 64 MiB limit passes because
// the process already held over half the limit in uncollected memory
// when the run started: the sample's collection frees that baseline
// garbage, and the growth measured against the stale baseline looks
// under the limit. The baseline carrying a large
// share of the limit must be collected before the run.
func TestHeapLimitPollutedBaseline(t *testing.T) {
	t.Cleanup(func() { sink = nil })
	// Pollution the way a busy test process leaves it: written-then-
	// dropped memory, with the automatic collection off so none of it
	// has been collected by the time the run starts.
	old := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(old)
	for range 8 {
		b := make([]byte, 32<<20)
		b[0] = 1
		runtime.KeepAlive(b)
	}
	r := newRunner(t, heapOpts(execution.Budget{Heap: 64 << 20}, true), hog(200, true))
	defer r.Close()
	res, _ := r.runAll([]Path{{Seed: 1}}, 1, false)
	var lim *LimitError
	if !errors.As(res[0].Err, &lim) || !lim.heap {
		t.Fatalf("200 MiB held under a 64 MiB limit over a polluted baseline: err = %v, want a heap LimitError", res[0].Err)
	}
}

// Verifies: [heap-limit]
// Fails if: heapCheck samples before heapEvery steps, or after a
// garbage collection that brought memory under the limit goes on to fail
// (it must pass and back off), or doesn't fail when memory stays over
// the limit after collecting.
func TestHeapCheckSampling(t *testing.T) {
	var reads int
	use := uint64(0)
	h := &heapCheck{limit: 100, every: 4, inUse: func() uint64 { reads++; return use }}
	h.next = 4
	use = 1000 // over, but not yet sampled
	for range 3 {
		if err := h.step(); err != nil || reads != 0 {
			t.Fatalf("sampled early: err %v, %d reads", err, reads)
		}
	}
	// The 4th step samples; memory is over and stays over after the
	// collection (the fake can't be collected): fails.
	if err := h.step(); err == nil {
		t.Fatalf("over the limit before and after collecting: no failure")
	}
	// Over before collecting, under after: passes, and backs off.
	reads, use = 0, 0
	h = &heapCheck{limit: 100, every: 4, inUse: func() uint64 {
		reads++
		if reads == 1 {
			return 1000
		}
		return 10
	}}
	h.next = 4
	for i := range 4 {
		if err := h.step(); err != nil {
			t.Fatalf("step %d: garbage counted: %v", i, err)
		}
	}
	if h.next != 4+16*4 {
		t.Errorf("no back-off after a collection that passed: next sample at %d", h.next)
	}
	runtime.KeepAlive(h)
}

// chatty logs about 30 MiB of lines over 600 sleeps (nothing kept unless
// a recorder takes the log), then fails a Final check.
func chatty(h *Harness) {
	line := strings.Repeat("x", 400)
	h.Host("a", func(w *dst.World) {
		for i := range 60000 {
			dst.Logf(w, "line %d %s", i, line)
			if i%100 == 0 {
				w.Sleep(time.Millisecond)
			}
		}
	})
	h.Final("always fails", func(w *dst.World) error { return errors.New("final failed") })
}

// Verifies: [heap-limit]
// Fails if: a seed that keeps to a 3 MiB heap limit and fails a Final
// check gets no bundle (in a worker and in this process) because the
// recording rerun, which keeps every log line, grew past the limit.
func TestHeapLimitSparesRecordingReruns(t *testing.T) {
	withBundleDir(t)
	for _, mode := range []string{"worker", "in-process"} {
		t.Run(mode, func(t *testing.T) {
			inProc := mode == "in-process"
			if !inProc {
				needWorkers(t)
			}
			o := heapOpts(execution.Budget{Heap: 3 << 20}, inProc)
			o.FaultPhase = 5 * time.Second
			r := newRunner(t, o, chatty)
			defer r.Close()
			res, _ := r.runAll([]Path{{Seed: 1}}, 1, false)
			var fin *FinalError
			if !errors.As(res[0].Err, &fin) {
				t.Fatalf("the seed: err = %v, want the Final check's failure (under the limit)", res[0].Err)
			}
			dir, err := r.bundle(res[0])
			if err != nil || dir == "" {
				t.Fatalf("no bundle under a 3 MiB heap limit: %q, %v", dir, err)
			}
		})
	}
}

// Verifies: [heap-limit]
// Fails if: a limit so large that base+limit passes 2^64-1 wraps to a
// small ceiling and fails a run that grew by 100 bytes; or, the negative
// case, a small limit doesn't fail it.
func TestHeapCheckSaturates(t *testing.T) {
	use := func() uint64 { return 1200 }
	if err := (&heapCheck{limit: math.MaxUint64 - 10, base: 1100, every: 1, inUse: use}).sample(); err != nil {
		t.Fatalf("a limit past what memory holds: %v", err)
	}
	if err := (&heapCheck{limit: 50, base: 1100, every: 1, inUse: use}).sample(); err == nil {
		t.Fatal("grown by 100 bytes under a 50-byte limit: no failure")
	}
}
