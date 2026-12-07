package worldtest_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/devicetest"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/internal/worldtest"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [same-code-both-worlds], [real-is-plain-go], [select-picks-ready], [timers-follow-world-clock]
// Fails if: either World differs from Go's semantics in any checked way.
// (The order timers fire in, which a real machine's load can blur, is
// TestTimersFollowTheClockSim's.)
func TestContractReal(t *testing.T) {
	for _, c := range worldtest.Checks {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			if err := runReal(t, c.Fn); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// runReal runs a check on a real World rooted at a temporary directory:
// parallel checks then have working directories of their own (the rooted
// World's is the World's, not the process's), where the unrooted
// production filesystem's is the process's one os.Chdir moves — its own
// test (dsttest's TestGetwdAbs / TestChdirReal) covers it.
func runReal(t *testing.T, fn func(*dst.World)) (err error) {
	done := make(chan error)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("%v", r)
			}
		}()
		fn(realworld.New(realworld.Options{Dir: t.TempDir()}))
		done <- nil
	}()
	return <-done
}

func TestContractSim(t *testing.T) {
	for _, c := range worldtest.Checks {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			for seed := uint64(1); seed <= 50; seed++ {
				if r := simworld.Run(simworld.Options{Seed: seed}, c.Fn); r.Err != nil {
					t.Fatalf("seed %d: %v", seed, r.Err)
				}
			}
		})
	}
}

// The suite must be able to fail: a World that breaks a law fails a check.
// Here, a "World" whose channels lose FIFO order (simulated by a check run
// against deliberately wrong code) must be caught.
func TestSuiteCanFail(t *testing.T) {
	bad := func(w *dst.World) {
		// Wrong: receives in the wrong order would be accepted only if
		// bufferedFIFO didn't check order. Run the real check on a channel
		// we've reordered behind its back.
		c := dst.MakeChan[int](w, 3)
		c.Send(1)
		c.Send(0)
		c.Send(2)
		for i := range 3 {
			if v, _ := c.Recv(); v != i {
				panic(worldtest.Failure(fmt.Sprintf("recv %d, want %d", v, i)))
			}
		}
	}
	if r := simworld.Run(simworld.Options{Seed: 1}, bad); r.Err == nil {
		t.Fatal("an out-of-order receive was not reported in the simulated World")
	}
	if err := runReal(t, bad); err == nil {
		t.Fatal("an out-of-order receive was not reported in the real World")
	}
}

// Verifies: [behaves-like-os], [link-shares-data], [lock-exclusive]
// (the suite's fs/link and fs/lock cases are the last two's)
// Fails if: the simulated disk differs from the operating system's
// filesystem in any checked way (or the real World's FS isn't os). The
// suite can fail: devicetest's TestSuiteCatches.
func TestFSContract(t *testing.T) {
	devicetest.RealFS(t, func() dst.FS { return realworld.New(realworld.Options{Dir: t.TempDir()}).FS() })
	devicetest.FS(t, dsttest.DefaultDisk)
}

// Verifies: [behaves-like-net]
// Fails if: the simulated network differs from the OS network in any
// checked way. The suite can fail: devicetest's TestSuiteCatches.
func TestNetContract(t *testing.T) {
	devicetest.RealNet(t, nil)
	devicetest.Net(t, dsttest.DefaultNetwork)
}

// Verifies: [timers-follow-world-clock]
// Fails if: in a simulation a timer, an AfterFunc, a ticker's first tick,
// a Sleep or a context's deadline, started together with different
// durations, isn't seen at exactly its time by the World's clock, or they
// aren't seen in deadline order, in any of 30 seeds.
func TestTimersFollowTheClockSim(t *testing.T) {
	const tick = 5 * time.Millisecond
	want := "ctx@5ms timer@10ms afterfunc@15ms timer@20ms sleep@25ms timer@30ms ticker@35ms"
	for seed := uint64(1); seed <= 30; seed++ {
		var seen []string
		r := simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) {
			start := w.Now()
			see := func(what string) { seen = append(seen, fmt.Sprintf("%s@%v", what, w.Since(start))) }
			var wg dst.WaitGroup
			// Started in an order that isn't the deadlines'.
			tk := w.NewTicker(7 * tick)
			wg.Go(w, func() { tk.C.Recv(); tk.Stop(); see("ticker") })
			for _, n := range []int{6, 2, 4} {
				tm := w.NewTimer(time.Duration(n) * tick)
				wg.Go(w, func() { tm.C.Recv(); see("timer") })
			}
			wg.Go(w, func() { w.Sleep(5 * tick); see("sleep") })
			wg.Add(1)
			w.AfterFunc(3*tick, func() { see("afterfunc"); wg.Done() })
			ctx, cancel := dst.WithTimeout(w, context.Background(), tick)
			defer cancel()
			wg.Go(w, func() { dst.Done(ctx).Recv(); see("ctx") })
			wg.Wait()
		})
		if got := strings.Join(seen, " "); r.Err != nil || got != want {
			t.Fatalf("seed %d: %v\n got  %s\n want %s", seed, r.Err, got, want)
		}
	}
}
