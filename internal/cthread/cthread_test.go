//go:build unix

package cthread

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// Fails if: Usleep returns before its time while the process is sent
// signals (a C sleep ends at a signal, and the Go runtime signals its own
// threads to preempt them, so a test that needs a goroutine in C for a
// stretch didn't get one: TestInCIsEscape failed that way on macOS); or,
// against vacuity, no signal was sent during a sleep.
func TestUsleepLastsItsTime(t *testing.T) {
	if !Available {
		t.Skip("cgo is off")
	}
	const d = 50 * time.Millisecond
	for i := range 20 {
		stop, sent := make(chan struct{}), make(chan int)
		go func() {
			n := 0
			for {
				select {
				case <-stop:
					sent <- n
					return
				default:
					syscall.Kill(os.Getpid(), syscall.SIGURG) // what the runtime preempts with
					n++
					time.Sleep(time.Millisecond)
				}
			}
		}()
		time.Sleep(2 * time.Millisecond)
		start := time.Now()
		Usleep(int(d / time.Microsecond))
		took := time.Since(start)
		close(stop)
		if n := <-sent; n < 2 {
			t.Fatalf("sleep %d: %d signals sent during it, want 2 or more", i, n)
		}
		if took < d {
			t.Fatalf("sleep %d: Usleep(%v) returned after %v: a signal cut it short", i, d, took)
		}
	}
}
