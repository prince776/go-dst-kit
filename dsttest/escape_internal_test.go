package dsttest

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// escapeRun runs one seed of setup with no faults, returning its error.
func escapeRun(setup func(h *Harness)) error {
	return runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, setup, nil).Err
}

func wantEscape(t *testing.T, name string, err error, words string) {
	t.Helper()
	var esc *sched.EscapeError
	if !errors.As(err, &esc) || !strings.Contains(esc.Error(), words) {
		t.Errorf("%s: %v; want an EscapeError saying %q", name, err, words)
	}
}

type ctxKey struct{}

// Verifies: [foreign-ctx-fails]
// Fails if: a goroutine started with a raw go statement calls Done or
// Err on a simulated context (or on a context.WithValue of one) and the
// run doesn't fail with an EscapeError naming the method; or the World's
// own ways (standard children with context.WithCancel and WithValue,
// dst.AfterDone, tasks of w.Go waiting on Done) or the test reading the
// context after the run fail it.
func TestForeignCtxFails(t *testing.T) {
	for _, c := range []struct {
		name, words string
		use         func(ctx context.Context)
	}{
		{"a cancel watcher on Done", "called Done", func(ctx context.Context) { <-ctx.Done() }},
		{"Err polled", "called Err", func(ctx context.Context) { _ = ctx.Err() }},
		{"Done through WithValue", "called Done", func(ctx context.Context) { <-context.WithValue(ctx, ctxKey{}, 1).Done() }},
	} {
		err := escapeRun(func(h *Harness) {
			h.Host("a", func(w *dst.World) {
				ctx, cancel := dst.WithCancel(w, context.Background())
				called := make(chan struct{})
				go func() {
					defer close(called) // runs at the Goexit too
					c.use(ctx)
				}()
				cancel()
				<-called // the test's own wait outside the World, so the call lands mid-run
				w.Sleep(10 * time.Millisecond)
			})
		})
		wantEscape(t, c.name, err, c.words)
	}
	var kept context.Context
	err := escapeRun(func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			ctx, cancel := dst.WithCancel(w, context.Background())
			kept = ctx
			std, stdCancel := context.WithCancel(context.WithValue(ctx, ctxKey{}, 1))
			defer stdCancel()
			fired := false
			dst.AfterDone(ctx, func() { fired = true })
			w.Go(func() { dst.Done(ctx).Recv() })
			w.Sleep(10 * time.Millisecond)
			cancel()
			w.Sleep(10 * time.Millisecond)
			if !fired || std.Err() == nil {
				panic("the standard child wasn't cancelled")
			}
		})
	})
	if err != nil {
		t.Errorf("the World's own ways: %v", err)
	}
	if kept == nil || kept.Err() == nil {
		t.Errorf("after the run, the test reads the context: %v", kept)
	}
	// A foreign goroutine reading that finished run's context while
	// another simulation runs (a sweep's parallel seeds): not an escape
	// of the running one, and it goes on.
	returned := false
	err = escapeRun(func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = kept.Err()
				returned = true
			}()
			<-done
		})
	})
	if err != nil || !returned {
		t.Errorf("a finished run's context read during another run: %v, the reader returned: %v", err, returned)
	}
}

// Verifies: [after-kill-fails]
// Fails if: a file, a connection or a listener of a process that died
// (killed, or its host powered off) is used, through Go memory the real
// process couldn't share, and the run doesn't fail with an EscapeError
// naming it (a UDP socket too); or a killed process's own deferred Close at the run's end,
// or a handle the program closed itself, fails it.
func TestAfterKillFails(t *testing.T) {
	type stash struct {
		f    dst.File
		c    net.Conn
		l    net.Listener
		u    net.PacketConn
		boot int
	}
	listen := func(w *dst.World, addr string) {
		ln, err := w.Net().Listen("tcp", addr)
		if err != nil {
			return
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c
		}
	}
	for _, c := range []struct {
		name, words string
		use         func(s *stash) error
		power       bool
	}{
		{"a file after a kill", "a handle of a/side, used after that process's death", func(s *stash) error { _, err := s.f.Write([]byte("x")); return err }, false},
		{"a file after a power loss", "used after that process's power loss", func(s *stash) error { return s.f.Sync() }, true},
		{"a connection after a kill", "a socket of a/side, used after", func(s *stash) error { _, err := s.c.Write([]byte("x")); return err }, false},
		{"a connection after a power loss", "a socket of a, used after", func(s *stash) error { _, err := s.c.Write([]byte("x")); return err }, true},
		{"a listener after a kill", "a socket of a/side, used after", func(s *stash) error { return s.l.Close() }, false},
		{"a UDP socket after a power loss", "a socket of a, used after", func(s *stash) error {
			_, err := s.u.WriteTo([]byte("x"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 3})
			return err
		}, true},
	} {
		err := escapeRun(func(h *Harness) {
			h.Host("b", func(w *dst.World) { listen(w, "b:1") })
			s := &stash{}
			open := func(w *dst.World) {
				s.f, _ = w.FS().OpenFile("data", os.O_CREATE|os.O_RDWR, 0o644)
				s.c, _ = w.Net().Dial("tcp", "b:1")
				s.l, _ = w.Net().Listen("tcp", ":2")
				s.u, _ = w.Net().ListenPacket("udp", ":3")
			}
			var a *Host
			a = h.Host("a", func(w *dst.World) {
				s.boot++
				if c.power && s.boot == 1 {
					open(w)
				}
				if c.power && s.boot == 2 {
					c.use(s)
				}
				w.Sleep(time.Hour)
			})
			side := h.Process(a, "side", func(w *dst.World) {
				if !c.power {
					open(w)
				}
				w.Sleep(time.Hour)
			})
			h.Go(func(w *dst.World) {
				w.Sleep(10 * time.Millisecond)
				if c.power {
					a.Crash()
					a.Restart()
				} else {
					side.Kill()
					h.Process(a, "user", func(w *dst.World) { c.use(s) })
				}
				w.Sleep(10 * time.Millisecond)
			})
		})
		wantEscape(t, c.name, err, c.words)
	}
	err := escapeRun(func(h *Harness) {
		h.Host("b", func(w *dst.World) { listen(w, "b:1") })
		a := h.Host("a", func(w *dst.World) { w.Sleep(time.Hour) })
		side := h.Process(a, "side", func(w *dst.World) {
			f, _ := w.FS().OpenFile("data", os.O_CREATE|os.O_RDWR, 0o644)
			defer f.Close()
			c, _ := w.Net().Dial("tcp", "b:1")
			defer c.Close()
			g, _ := w.FS().OpenFile("other", os.O_CREATE|os.O_RDWR, 0o644)
			g.Close()
			if _, err := g.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
				panic("a closed file wrote")
			}
			w.Sleep(time.Hour)
		})
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			side.Kill()
		})
	})
	if err != nil {
		t.Errorf("a killed process's deferred Close, and a closed handle: %v", err)
	}
}
