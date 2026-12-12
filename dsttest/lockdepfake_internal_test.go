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
	mu             dst.Mutex
	cb             func()
	opens, notifys int
}

func (f *lockFake) Open(ctx context.Context, key string) (openedprog.Reader, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens++
	return &aReader{}, nil
}

func (f *lockFake) Notify() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifys++
	f.cb()
}

// lockdepFakeRun plants the inversion between the program's lock P and the
// fake's lock F: one goroutine holds P across a store call whose fake
// takes F (P then F); then another calls the fake's Notify, which holds F
// and calls the program's callback taking P (F then P). Sequenced, so the
// run itself never waits.
func lockdepFakeRun(svc, notify bool) Result {
	res, _ := lockdepFakeRunCounts(svc, notify)
	return res
}

func lockdepFakeRunCounts(svc, notify bool) (Result, *lockFake) {
	fk := &lockFake{}
	res := RunSeed(1, Options{Lockdep: true, Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		if svc {
			h.Service("blob", func(w *dst.World) { w.Sleep(time.Hour) })
		}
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
	return res, fk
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

// Verifies: [lockdep-service-host-separate]
// With a service host, a fake's locks are the service's process's, not the
// program's: the inversion that is reported with the fake in the caller's
// goroutine (TestLockdepFakeLikeProgram) is not reported when the same
// fake runs behind a service host, because the program's lock and the
// fake's belong to different processes and no schedule makes one wait on
// the other's lock ([lockdep-per-process-graphs]).
// Fails if: the inversion between a program lock and a service host's
// fake's lock is reported, or the run never reached the fake (vacuous), or
// the control (the same code, no service host) is not reported.
func TestLockdepServiceHostSeparate(t *testing.T) {
	res, fk := lockdepFakeRunCounts(true, true)
	if fk.opens == 0 || fk.notifys == 0 {
		t.Fatalf("vacuous: the fake saw %d opens and %d notifies", fk.opens, fk.notifys)
	}
	if res.Err != nil {
		t.Errorf("a program lock and a service host's fake lock were reported as an inversion: %v", res.Err)
	}
	if ctl := lockdepFakeRun(false, true); ctl.Kind != "lockorder" {
		t.Errorf("control: the same inversion with no service host was not reported: %v", ctl.Err)
	}
}
