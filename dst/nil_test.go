package dst_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// nilCases runs every kind of Select case with a nil body in w and
// reports what went wrong ("" if nothing).
func nilCases(w *dst.World) string {
	c := dst.MakeChan[int](w, 1)
	c.Send(1)
	dst.Select(w, dst.OnRecv(c, nil))
	if c.Len() != 0 {
		return "OnRecv(nil) didn't receive"
	}
	dst.Select(w, dst.OnSend(c, 2, nil))
	if c.Len() != 1 {
		return "OnSend(nil) didn't send"
	}
	dst.Select2(w, dst.OnRecv(c, nil), dst.OnRecv(dst.Chan[int]{}, nil))
	if c.Len() != 0 {
		return "Select2's OnRecv(nil) didn't receive"
	}
	dst.Select3(w, dst.OnSend(c, 3, nil), dst.OnRecv(dst.Chan[int]{}, nil), dst.OnRecv(dst.Chan[int]{}, nil))
	if c.Len() != 1 {
		return "Select3's OnSend(nil) didn't send"
	}
	ctx, cancel := dst.WithCancel(w, context.Background())
	cancel()
	dst.Select(w, dst.OnDone(ctx, nil), dst.OnRecv(dst.Chan[int]{}, nil))
	dst.Select(w, dst.OnRecv(dst.Chan[int]{}, nil), dst.Default(nil))
	return ""
}

// Verifies: [nil-case-is-empty]
// Fails if: a Select case with a nil body panics, or doesn't receive or
// send, through Select, Select2 or Select3, in the real World or a
// simulated one.
func TestNilCaseIsEmpty(t *testing.T) {
	if msg := nilCases(dst.Current()); msg != "" {
		t.Fatalf("real World: %s", msg)
	}
	var msg string
	res := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) { msg = nilCases(w) })
	if res.Err != nil || msg != "" {
		t.Fatalf("simulated: %v %s", res.Err, msg)
	}
}

// Verifies: [nil-func-panics]
// Fails if: in a simulation a nil function given to Go, GoNamed,
// AfterFunc, WaitGroup.Go or AfterDone doesn't panic
// in the caller at that call naming the API (it would panic later in a
// goroutine of its own, or never), or OnceFunc, OnceValue, OnceValues,
// or Once.Do on a Once not yet done, don't, in either World; or Do(nil)
// on a done Once panics (sync.Once's doesn't).
func TestNilFuncPanics(t *testing.T) {
	panicsNaming := func(api string, f func()) (msg string) {
		defer func() {
			r := recover()
			if s, _ := r.(string); !strings.Contains(s, api) || !strings.Contains(s, "nil func") {
				msg = api + ": recovered " + strings.TrimSpace(strings.ReplaceAll(func() string { s, _ := r.(string); return s }(), "\n", " "))
			}
		}()
		f()
		return ""
	}
	sim := func(w *dst.World) []string {
		ctx, cancel := dst.WithCancel(w, context.Background())
		defer cancel()
		var wg dst.WaitGroup
		return []string{
			panicsNaming("World.Go", func() { w.Go(nil) }),
			panicsNaming("World.GoNamed", func() { w.GoNamed("x", nil) }),
			panicsNaming("World.AfterFunc", func() { w.AfterFunc(time.Second, nil) }),
			panicsNaming("WaitGroup.Go", func() { wg.Go(w, nil) }),
			panicsNaming("AfterDone", func() { dst.AfterDone(ctx, nil) }),
		}
	}
	both := func() []string {
		var o dst.Once
		return []string{
			panicsNaming("Once.Do", func() { o.Do(nil) }),
			panicsNaming("OnceFunc", func() { dst.OnceFunc(nil) }),
			panicsNaming("OnceValue", func() { dst.OnceValue[int](nil) }),
			panicsNaming("OnceValues", func() { dst.OnceValues[int, int](nil) }),
		}
	}
	var got []string
	res := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		got = append(sim(w), both()...)
		w.Sleep(2 * time.Second) // a deferred panic would fail the run here
	})
	got = append(got, both()...)
	if res.Err != nil {
		t.Fatalf("the run failed (a nil func panicked later?): %v", res.Err)
	}
	for _, m := range got {
		if m != "" {
			t.Error(m)
		}
	}
	// As sync.Once: a done Once ignores its argument, nil included (the
	// check is off Do's inlined fast path).
	var done dst.Once
	done.Do(func() {})
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("Do(nil) on a done Once panicked: %v", r)
			}
		}()
		done.Do(nil)
	}()
}
