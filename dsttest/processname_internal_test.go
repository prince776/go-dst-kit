package dsttest

import (
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [process-name]
// Fails if: dst.ProcessName isn't the host's name for its main process,
// "HOST/NAME" for another, "test" for the test's goroutines, the same
// for a goroutine a process starts and after the host's restart; or, in
// the real World, isn't realworld.Options.Process ("" by default).
func TestProcessName(t *testing.T) {
	var got []string
	note := func(w *dst.World) { got = append(got, dst.ProcessName(w)) }
	err := escapeRun(func(h *Harness) {
		var boots int
		a := h.Host("db1", func(w *dst.World) {
			boots++
			if boots == 2 {
				note(w)
				return
			}
			note(w)
			done := dst.MakeChan[bool](w, 1)
			w.Go(func() { note(w); done.Send(true) })
			done.Recv()
			w.Sleep(time.Hour)
		})
		h.Process(a, "sidecar", func(w *dst.World) { w.Sleep(5 * time.Millisecond); note(w); w.Sleep(time.Hour) })
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			note(w)
			a.PowerOff()
			a.PowerOn()
			w.Sleep(10 * time.Millisecond)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(got, " "); s != "db1 db1 db1/sidecar test db1 db1/sidecar" {
		t.Errorf("simulated: %s", s)
	}
	if n := dst.ProcessName(realworld.Default()); n != "" {
		t.Errorf("the default real World: %q", n)
	}
	if n := dst.ProcessName(realworld.New(realworld.Options{Process: "api-7"})); n != "api-7" {
		t.Errorf("a named real World: %q", n)
	}
}
