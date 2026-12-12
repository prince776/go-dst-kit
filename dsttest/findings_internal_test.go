package dsttest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// bothDetectorsSetup makes a seed that lock-order detection and leak
// detection both fail: two goroutines take two locks in opposite orders
// (sequenced, so the run never really deadlocks), and a process drops an
// open file. With own, the seed also fails a check of its own.
func bothDetectorsSetup(own bool) func(h *Harness) {
	return func(h *Harness) {
		var mu1, mu2 dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			mu1.Lock()
			mu2.Lock()
			mu2.Unlock()
			mu1.Unlock()
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			mu2.Lock()
			mu1.Lock()
			mu1.Unlock()
			mu2.Unlock()
		})
		h.Host("app", func(w *dst.World) { scenFile(w, true); w.Sleep(time.Hour) })
		if own {
			h.Go(func(w *dst.World) {
				w.Sleep(50 * time.Millisecond)
				h.FailCheck("own-check", errors.New("the seed's own failure"))
			})
		}
	}
}

func bothDetectorsOpts() Options {
	return Options{Lockdep: true, Leaks: true, Faults: fault.Mix{}, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond}
}

// Verifies: [findings-join-in-order]
// A seed both detectors fail shows both findings, in one error: the
// seed's own failure first when it had one (and then its Kind and its
// Signature are the seed's own), the lock-order findings, then the
// leaks; without an own failure the Kind is "lockorder" (the first
// detector's) and the Signature is the lock-order finding's. errors.As
// finds every part, and the Kind, the Signature and the text are the
// same in this process, over the record's encoding and over a worker's
// pipe.
// Fails if: a detector's findings are lost, or reorder, in any of the
// three routes (the record's encoding keeps one join only; the worker's
// result differs from the in-process one), or the Kind or Signature
// moves with the second detector.
func TestBothDetectorsJoinOneSeed(t *testing.T) {
	needWorkers(t)
	for _, own := range []bool{false, true} {
		name := map[bool]string{false: "findings alone", true: "with the seed's own failure"}[own]
		t.Run(name, func(t *testing.T) {
			setup := bothDetectorsSetup(own)
			local := runSeed(1, bothDetectorsOpts(), setup, nil)
			encoded := encodeErr(local.Err).decode()
			wopts := bothDetectorsOpts()
			wopts.Seeds, wopts.Parallel, wopts.DeterminismChecks = 1, 1, -1
			rep := Sweep(t, wopts, setup)
			if len(rep.Results) != 1 {
				t.Fatalf("the worker's sweep gave %d results", len(rep.Results))
			}
			wire := rep.Results[0]

			wantKind := "lockorder"
			if own {
				wantKind = "always"
			}
			for route, r := range map[string]struct {
				err  error
				kind string
			}{"in-process": {local.Err, local.Kind}, "encoded": {encoded, failureOf(encoded).Kind}, "worker": {wire.Err, wire.Kind}} {
				var lo *LockOrderError
				var le *LeakError
				var inv *InvariantError
				if !errors.As(r.err, &lo) || !errors.As(r.err, &le) {
					t.Errorf("%s: a detector's type is lost: %v", route, r.err)
					continue
				}
				if own && !errors.As(r.err, &inv) {
					t.Errorf("%s: the seed's own failure's type is lost: %v", route, r.err)
				}
				if r.kind != wantKind {
					t.Errorf("%s: Kind %q, want %q", route, r.kind, wantKind)
				}
				msg := r.err.Error()
				iOwn := strings.Index(msg, "the seed's own failure")
				iLock := strings.Index(msg, "lock order inversion")
				iLeak := strings.Index(msg, "wal.log")
				if iLock < 0 || iLeak < 0 || iLock > iLeak || (own && (iOwn < 0 || iOwn > iLock)) {
					t.Errorf("%s: the parts are missing or out of order (own %d, lock order %d, leak %d):\n%s", route, iOwn, iLock, iLeak, msg)
				}
				if msg != local.Err.Error() {
					t.Errorf("%s: the text differs from the in-process one:\n%s\n---\n%s", route, msg, local.Err.Error())
				}
				if Signature(r.err) != Signature(local.Err) {
					t.Errorf("%s: Signature %q, in-process %q", route, Signature(r.err), Signature(local.Err))
				}
			}
			sig := Signature(local.Err)
			if own && !strings.Contains(sig, "own-check") && !strings.Contains(sig, "own failure") {
				t.Errorf("the Signature is not the seed's own: %q", sig)
			}
			if !own && !strings.Contains(sig, "lock order") {
				t.Errorf("a failure by findings alone has Signature %q, want the lock-order finding's", sig)
			}
		})
	}
}
