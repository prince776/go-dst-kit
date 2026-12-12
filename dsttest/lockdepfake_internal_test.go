package dsttest

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/internal/openedprog"
	"github.com/prince776/go-dst-kit/fault"
)

// lockFake is a fake with a lock of its own that calls back into the
// program while holding it (a subscription's callback).
type lockFake struct {
	mu dst.Mutex
	cb func()
}

func (f *lockFake) Open(ctx context.Context, key string) (openedprog.Reader, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &aReader{}, nil
}

func (f *lockFake) Notify() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cb()
}

// lockdepFakeRun plants the inversion between the program's lock P and the
// fake's lock F: one goroutine holds P across a store call whose fake
// takes F (P then F); then another calls the fake's Notify, which holds F
// and calls the program's callback taking P (F then P). Sequenced, so the
// run itself never waits.
func lockdepFakeRun(svc, notify bool) Result {
	return RunSeed(1, Options{Lockdep: true, Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		if svc {
			h.Service("blob", func(w *dst.World) { w.Sleep(time.Hour) })
		}
		fk := &lockFake{}
		var p dst.Mutex
		fk.cb = openedprog.Callback(&p)
		done := dst.MakeChan[bool](h.World(), 0)
		h.Host("app", func(w *dst.World) {
			ctx := bgCtx(w)
			st := storeFunc{w, func(ctx context.Context, key string) (openedprog.Reader, error) { return fk.Open(ctx, key) }}
			w.Go(func() {
				openedprog.LockThenOpen(ctx, &p, st, "k")
				done.Send(true)
			})
			w.Go(func() {
				done.Recv()
				if notify {
					_ = dst.Do(w, "blob.notify", func() error { fk.Notify(); return nil })
				}
			})
			w.Sleep(time.Hour)
		})
	}, nil)
}

// lockdepProgramRun is the twin with no fake: the same two orders between
// two program locks.
func lockdepProgramRun() Result {
	return RunSeed(1, Options{Lockdep: true, Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		var p, f dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Host("app", func(w *dst.World) {
			w.Go(func() { openedprog.LockPair(&p, &f); done.Send(true) })
			w.Go(func() { done.Recv(); openedprog.LockPair(&f, &p) })
			w.Sleep(time.Hour)
		})
	}, nil)
}

var reTaken = regexp.MustCompile(`first taken by .*?:\d+\)`)

// Verifies: [lockdep-fake-like-program]
// A fake's dst.Mutex taken inside a dst.Call operation that runs in the
// caller's goroutine (no service host) is seen by lock-order detection
// exactly like a program's lock: an inversion between a fake's lock and a
// program's lock is reported, with a cycle of the same shape as the
// program-only twin's (two orders, each with the task and site where its
// second lock was taken: the fake's Lock line for the program-then-fake
// order, the program's for the other), and the same locks taken in one
// order, with no fake call back, are quiet.
// Fails if: the planted inversion is not reported, its cycle's shape
// differs from the twin's, it names neither the fake's lock site nor the
// program's, or the consistent order is reported.
func TestLockdepFakeLikeProgram(t *testing.T) {
	res := lockdepFakeRun(false, true)
	if res.Kind != "lockorder" || res.Err == nil {
		t.Fatalf("the inversion with a fake's lock was not reported: kind %q, %v", res.Kind, res.Err)
	}
	msg := res.Err.Error()
	for _, want := range []string{"lock order inversion", "L0 -> L1", "L1 -> L0", "(*lockFake).Open", "openedprog.takeBriefly"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the report lacks %q:\n%s", want, msg)
		}
	}
	twin := lockdepProgramRun()
	if twin.Kind != "lockorder" {
		t.Fatalf("the program-only twin was not reported: %v", twin.Err)
	}
	if got, want := reTaken.ReplaceAllString(msg, "first taken by T"), reTaken.ReplaceAllString(twin.Err.Error(), "first taken by T"); got != want {
		t.Errorf("shape differs from the program-only twin's:\nfake:\n%s\ntwin:\n%s", got, want)
	}
	if quiet := lockdepFakeRun(false, false); quiet.Err != nil {
		t.Errorf("one consistent order was reported: %v", quiet.Err)
	}
}

// With a service host the same inversion is NOT seen: the fake's lock is
// taken in the serve task of the service host (a goroutine of its own, on
// the service's machine), and lock-order detection records orders per
// goroutine, so the program lock the caller holds across the Call and the
// fake's lock are never held together by one task. This is the lockdep
// analogue of the open-site/owner problem Opened solves for leaks. A known
// gap, reported to the maintainer and deliberately not fixed here: the test
// skips while the gap stays, and fails loudly (asks for a real test) when
// it closes.
func TestLockdepFakeServiceHostGap(t *testing.T) {
	res := lockdepFakeRun(true, true)
	if res.Err == nil {
		t.Skip("KNOWN GAP: with a service host the inversion between the program's lock and the fake's is not reported (orders are per goroutine; the fake runs in a serve task)")
	}
	t.Errorf("the gap closed (%v): turn this into a law like TestLockdepFakeLikeProgram", res.Err)
}
