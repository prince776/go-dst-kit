package dsttest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// downRun runs a host that writes "kept" durably and "lost" not, then a
// Final that powers it off and calls use with the host's World.
func downRun(t *testing.T, use func(w *dst.World) error, after func(h *Harness, m *Host)) error {
	t.Helper()
	return escapeRun(func(h *Harness) {
		boots := 0
		m := h.Host("db", func(w *dst.World) {
			boots++
			if boots == 1 {
				dst.WriteFile(w.FS(), "kept", []byte("k"), 0o644)
				dst.SyncDir(w.FS(), ".")
				f, _ := dst.Open(w.FS(), "kept")
				f.Sync()
				f.Close()
				dst.WriteFile(w.FS(), "lost", []byte("l"), 0o644)
			}
			w.Sleep(time.Hour)
		})
		h.Final("down", func(tw *dst.World) error {
			m.PowerOff()
			if err := use(m.World()); err != nil {
				return err
			}
			if after != nil {
				after(h, m)
			}
			return nil
		})
	})
}

// Verifies: [down-world-fs]
// Fails if: reading a powered-off host's disk through its World fails or
// doesn't see what the crash kept (the synced file, not the unsynced
// one), a write there isn't on the disk the next boot reads, Now or Rand
// fails the run, or any of it is reported as misuse.
func TestDownWorldFS(t *testing.T) {
	var bootSaw string
	err := downRun(t, func(w *dst.World) error {
		if b, err := dst.ReadFile(w.FS(), "kept"); err != nil || string(b) != "k" {
			return errors.New("the synced file isn't readable: " + string(b) + " " + fmtErr(err))
		}
		if _, err := dst.ReadFile(w.FS(), "lost"); err == nil {
			return errors.New("the unsynced file survived the power loss")
		}
		if err := dst.WriteFile(w.FS(), "corrupt", []byte("c"), 0o644); err != nil {
			return err
		}
		_ = w.Now()
		_ = w.Rand().IntN(10)
		return nil
	}, func(h *Harness, m *Host) {
		m.PowerOn()
		b, _ := dst.ReadFile(m.World().FS(), "corrupt")
		bootSaw = string(b)
	})
	if err != nil {
		t.Fatalf("the run failed: %v", err)
	}
	if bootSaw != "c" {
		t.Errorf("after PowerOn the disk holds %q, want the write made while it was down", bootSaw)
	}
}

// Verifies: [down-world-misuse]
// Fails if: any of these uses of a powered-off host's World doesn't fail
// the run with a MisuseError naming the host (today's silent behaviour:
// a goroutine that never runs, a sleep that returns, a timer that
// deadlocks the run, a Listen that succeeds on a host that is off).
func TestDownWorldMisuse(t *testing.T) {
	for name, use := range map[string]func(w *dst.World){
		"Go":         func(w *dst.World) { w.Go(func() {}) },
		"GoNamed":    func(w *dst.World) { w.GoNamed("x", func() {}) },
		"Sleep":      func(w *dst.World) { w.Sleep(time.Millisecond) },
		"NewTimer":   func(w *dst.World) { w.NewTimer(time.Millisecond) },
		"After":      func(w *dst.World) { w.After(time.Millisecond).Recv() },
		"AfterFunc":  func(w *dst.World) { w.AfterFunc(time.Millisecond, func() {}) },
		"NewTicker":  func(w *dst.World) { w.NewTicker(time.Millisecond) },
		"Tick":       func(w *dst.World) { w.Tick(time.Millisecond) },
		"Net.Listen": func(w *dst.World) { w.Net().Listen("tcp", ":7") },
		"Net.Dial":   func(w *dst.World) { w.Net().Dial("tcp", "test:1") },
	} {
		err := downRun(t, func(w *dst.World) error { use(w); return nil }, nil)
		var mis *MisuseError
		if !errors.As(err, &mis) || !strings.Contains(err.Error(), "the World of db, which is down") {
			t.Errorf("%s on a powered-off host's World: the run ended with %v, want misuse naming db", name, err)
		}
	}
}

func fmtErr(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}
