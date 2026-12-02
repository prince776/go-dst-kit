package dsttest_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// Verifies: [foreign-reads-fail] (a host's and a process's state)
// Fails if: Host.Dead, Host.Paused, Process.Dead or Process.Paused read
// from a goroutine the World didn't start passes, or doesn't fail the run
// as a misuse naming it, or doesn't go on past the read; or, the negative
// case, the same reads from the host's own goroutine fail it.
func TestForeignHostReads(t *testing.T) {
	reads := map[string]func(m *dsttest.Host){
		"Host.Dead":      func(m *dsttest.Host) { m.Dead() },
		"Host.Paused":    func(m *dsttest.Host) { m.Paused() },
		"Process.Dead":   func(m *dsttest.Host) { m.Processes()[0].Dead() },
		"Process.Paused": func(m *dsttest.Host) { m.Processes()[0].Paused() },
	}
	o := dsttest.Options{FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1, StallWarn: -1}
	run := func(read func(*dsttest.Host), foreign bool) (dsttest.Result, bool) {
		var past atomic.Bool
		r := dsttest.RunSeed(1, o, func(h *dsttest.Harness) {
			var m *dsttest.Host
			m = h.Host("a", func(w *dst.World) {
				if foreign {
					done := make(chan struct{})
					go func() { read(m); past.Store(true); close(done) }()
					<-done // a real wait, holding the baton
				} else {
					read(m)
					past.Store(true)
				}
				for {
					w.Sleep(time.Millisecond)
				}
			}, dsttest.NeverCrash())
		}, nil)
		return r, past.Load()
	}
	for name, read := range reads {
		r, past := run(read, true)
		if r.Err == nil || !strings.Contains(r.Err.Error(), "didn't start") || !past {
			t.Errorf("%s from a foreign goroutine: got %v, went past it %v; want a misuse and the goroutine to go on", name, r.Err, past)
		}
		if r, _ := run(read, false); r.Err != nil {
			t.Errorf("%s from the host's own goroutine failed the run: %v", name, r.Err)
		}
	}
}
