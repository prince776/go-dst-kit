package dsttest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
)

// Verifies: [killed-defers-dont-write]
// Fails if: a killed process's deferred write+sync, or a powered-off
// host's main process's, is on disk after the restart or in a Final
// check.
func TestKilledDefersDontWrite(t *testing.T) {
	deferWrite := func(w *dst.World, name string) {
		dst.WriteFile(w.FS(), name, []byte("x"), 0o644)
		dst.SyncDir(w.FS(), ".")
	}
	var found []string
	err := escapeRun(func(h *Harness) {
		var a *Host
		boots := 0
		a = h.Host("db1", func(w *dst.World) {
			boots++
			if boots == 1 {
				defer deferWrite(w, "main-marker")
			}
			w.Sleep(time.Hour)
		})
		side := h.Process(a, "side", func(w *dst.World) {
			if boots == 1 {
				defer deferWrite(w, "side-marker")
			}
			w.Sleep(time.Hour)
		})
		check := func(w *dst.World, when string) {
			for _, m := range []string{"side-marker", "main-marker"} {
				if _, err := a.World().FS().Stat(m); !errors.Is(err, fs.ErrNotExist) {
					found = append(found, m+" "+when)
				}
			}
		}
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			side.Kill()
			w.Sleep(10 * time.Millisecond)
			check(w, "after the kill")
			a.PowerOff()
			a.PowerOn()
			w.Sleep(10 * time.Millisecond)
			check(w, "after the power loss")
		})
		h.Final("no deferred write", func(w *dst.World) error {
			check(w, "at the Final")
			return nil
		})
	})
	if err != nil || len(found) > 0 {
		t.Fatalf("run: %v; deferred writes found: %v", err, found)
	}
}

// Verifies: [kill-mid-io]
// Fails if: a process killed while its Write is blocked on a stalled disk
// completes it (the goroutine runs on, or the bytes reach the disk).
func TestKillMidIO(t *testing.T) {
	var wrote bool
	var data string
	var readErr error
	starts := 0
	err := escapeRun(func(h *Harness) {
		a := h.Host("db1", func(w *dst.World) { w.Sleep(time.Hour) })
		side := h.Process(a, "side", func(w *dst.World) {
			// The recovery phase restarts the sidecar ([recovery-phase]):
			// only the killed incarnation's Write is in question.
			if starts++; starts > 1 {
				return
			}
			f, err := w.FS().OpenFile("data", os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				return
			}
			dst.SyncDir(w.FS(), ".")
			w.Sleep(10 * time.Millisecond)
			f.Write([]byte("AAAA")) // the disk is stalled: blocks
			wrote = true
		})
		h.Go(func(w *dst.World) {
			w.Sleep(5 * time.Millisecond)
			st, ok := dst.As[device.Staller](a.m.Disks[0])
			if !ok {
				readErr = errors.New("the disk can't stall")
				return
			}
			st.Stall(100 * time.Millisecond)
			w.Sleep(20 * time.Millisecond) // the Write is blocked
			side.Kill()
			w.Sleep(200 * time.Millisecond) // the stall is over
			b, err := dst.ReadFile(a.World().FS(), "data")
			data, readErr = string(b), err
		})
	})
	if err != nil || readErr != nil || wrote || data != "" {
		t.Fatalf("run: %v; read: %v; the killed Write completed: %v; the file holds %q", err, readErr, wrote, data)
	}
}

// Verifies: [old-incarnation-never-runs]
// Fails if: after a kill (a second process) or a power loss (the host's
// main process) and a restart, a goroutine of the old incarnation runs
// again when what it was parked on fires (a channel receive, a Cond, a
// timer, a context), or a value sent on its channel doesn't reach the
// new incarnation's receiver.
func TestOldIncarnationNeverRuns(t *testing.T) {
	for _, power := range []bool{false, true} {
		var oldRan []string
		newGot := 0
		err := escapeRun(func(h *Harness) {
			var ch dst.Chan[int]
			var mu dst.Mutex
			var cond *dst.Cond
			var ctx context.Context
			var cancel context.CancelFunc
			boots := 0
			subject := func(w *dst.World) {
				boots++
				if boots == 1 {
					ch = dst.MakeChan[int](w, 0)
					cond = dst.NewCond(&mu)
					ctx, cancel = dst.WithCancel(w, context.Background())
					w.Go(func() { ch.Recv(); oldRan = append(oldRan, "chan") })
					w.Go(func() { mu.Lock(); cond.Wait(); oldRan = append(oldRan, "cond"); mu.Unlock() })
					w.Go(func() { w.Sleep(50 * time.Millisecond); oldRan = append(oldRan, "timer") })
					w.Go(func() { dst.Done(ctx).Recv(); oldRan = append(oldRan, "ctx") })
				} else {
					w.Go(func() { v, _ := ch.Recv(); newGot = v })
				}
				w.Sleep(time.Hour)
			}
			var a *Host
			var side *Process
			if power {
				a = h.Host("db1", subject)
			} else {
				a = h.Host("db1", func(w *dst.World) { w.Sleep(time.Hour) })
				side = h.Process(a, "side", subject)
			}
			h.Go(func(w *dst.World) {
				w.Sleep(10 * time.Millisecond)
				if power {
					a.PowerOff()
					a.PowerOn()
				} else {
					side.Kill()
					side.Restart()
				}
				w.Sleep(10 * time.Millisecond)
				ch.Send(7)
				mu.Lock()
				cond.Broadcast()
				mu.Unlock()
				cancel()
				w.Sleep(100 * time.Millisecond)
			})
		})
		if err != nil || len(oldRan) > 0 || newGot != 7 {
			slices.Sort(oldRan)
			t.Errorf("power loss %v: run %v; the old incarnation ran: %s; the new one received %d (want 7)", power, err, strings.Join(oldRan, " "), newGot)
		}
	}
}
