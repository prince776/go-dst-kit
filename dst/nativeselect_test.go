package dst_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [native-select-fails]
// Fails if: a simulated select with a case on a native channel (a value
// waiting in it or not, in any position, beside a ready case or a
// Default) runs a case or waits instead of failing with an EscapeError
// that names this file; or (negative) one with a nil native channel, or
// only simulated ones, fails; or the real World's select stops receiving
// from a native channel.
func TestNativeChannelInSelect(t *testing.T) {
	none := func(int, bool) {}
	forms := map[string]func(w *dst.World, nat, sim dst.Chan[int]){
		"Select": func(w *dst.World, nat, sim dst.Chan[int]) {
			dst.Select(w, dst.OnRecv(sim, none), dst.OnRecv(nat, none))
		},
		"Select default": func(w *dst.World, nat, sim dst.Chan[int]) { dst.Select(w, dst.OnRecv(nat, none), dst.Default(nil)) },
		"Select2 first": func(w *dst.World, nat, sim dst.Chan[int]) {
			dst.Select2(w, dst.OnRecv(nat, none), dst.OnRecv(sim, none))
		},
		"Select2 second": func(w *dst.World, nat, sim dst.Chan[int]) {
			dst.Select2(w, dst.OnRecv(sim, none), dst.OnRecv(nat, none))
		},
		"Select3 first": func(w *dst.World, nat, sim dst.Chan[int]) {
			dst.Select3(w, dst.OnRecv(nat, none), dst.OnRecv(sim, none), dst.OnRecv(sim, none))
		},
		"Select3 second": func(w *dst.World, nat, sim dst.Chan[int]) {
			dst.Select3(w, dst.OnRecv(sim, none), dst.OnRecv(nat, none), dst.OnRecv(sim, none))
		},
		"Select3 third": func(w *dst.World, nat, sim dst.Chan[int]) {
			dst.Select3(w, dst.OnRecv(sim, none), dst.OnRecv(sim, none), dst.OnRecv(nat, none))
		},
	}
	run := func(sel func(w *dst.World, nat, sim dst.Chan[int]), native func() <-chan int) (past bool, err error) {
		o := dsttest.Options{FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
		r := dsttest.RunSeed(1, o, func(h *dsttest.Harness) {
			h.Go(func(w *dst.World) {
				sim := dst.MakeChan[int](w, 1)
				sim.Send(1) // ready: the select never has to wait
				sel(w, dst.RecvOnly(native()), sim)
				past = true
			})
		}, nil)
		return past, r.Err
	}
	for name, sel := range forms {
		for state, native := range map[string]func() <-chan int{
			"empty": func() <-chan int { return make(chan int) },
			"ready": func() <-chan int { c := make(chan int, 1); c <- 7; return c },
		} {
			past, err := run(sel, native)
			var esc *dsttest.EscapeError
			if past || !errors.As(err, &esc) || !strings.Contains(err.Error(), "native Go channel") || !strings.Contains(err.Error(), "nativeselect_test.go") {
				t.Errorf("%s, %s native channel: went on=%v, err=%v", name, state, past, err)
			}
		}
		if past, err := run(sel, func() <-chan int { return nil }); !past || err != nil {
			t.Errorf("%s, nil native channel: went on=%v, err=%v", name, past, err)
		}
	}
	c, got := make(chan int, 1), 0
	c <- 7
	dst.Select2(realworld.Default(), dst.OnRecv(dst.RecvOnly(c), func(v int, _ bool) { got = v }), dst.OnRecv(dst.Chan[int]{}, none))
	if got != 7 {
		t.Errorf("the real World's select received %d from a native channel, want 7", got)
	}
}
