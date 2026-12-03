package dsttest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// echo serves addr: each connection gets back each line it sends.
func echo(w *dst.World, addr string) {
	ln, err := w.Net().Listen("tcp", addr)
	if err != nil {
		return
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		w.Go(func() {
			r := bufio.NewReader(c)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					c.Close()
					return
				}
				io.WriteString(c, line)
			}
		})
	}
}

// roundTrip sends a line on c and reads it back, within a second.
func roundTrip(w *dst.World, c net.Conn, r *bufio.Reader) error {
	c.SetDeadline(w.Now().Add(time.Second))
	if _, err := io.WriteString(c, "x\n"); err != nil {
		return err
	}
	line, err := r.ReadString('\n')
	if err == nil && line != "x\n" {
		err = fmt.Errorf("read %q", line)
	}
	return err
}

// Verifies: [host-and-process]
// Fails if: killing a host's second process (a sidecar) ends its main
// process; or keeps the sidecar's LockFile lock, or releases the main
// process's; or loses what the sidecar wrote unsynced (the page cache is
// the host's); or leaves the sidecar's sockets open (a peer of it doesn't
// read EOF) or breaks the main process's (a peer of it can't go on); or a
// restart of the sidecar doesn't run it again; or the processes can't
// talk over loopback while the host is cut off; or pausing the sidecar
// pauses the main process; or a power loss leaves either running, or
// the host's restart doesn't boot both.
func TestHostAndProcess(t *testing.T) {
	var fails []string
	reached := false
	check := func(ok bool, format string, args ...any) {
		if !ok {
			fails = append(fails, fmt.Sprintf(format, args...))
		}
	}
	res := runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		cut, loopback := false, error(errors.New("never tried"))
		sideBoots := 0
		db := h.Host("db", func(w *dst.World) {
			if _, err := dst.LockFile(w.FS(), "main.lock"); err != nil {
				h.Failf("main lock: %v", err)
			}
			echo(w, "db:1")
		})
		side := h.Process(db, "sidecar", func(w *dst.World) {
			sideBoots++
			if _, err := dst.LockFile(w.FS(), "side.lock"); err != nil {
				h.Failf("sidecar lock: %v", err)
			}
			dst.WriteFile(w.FS(), "side.txt", []byte("unsynced"), 0o644)
			w.Go(func() { // loopback to the main process once the host is cut off
				for !cut {
					w.Sleep(5 * time.Millisecond)
				}
				c, err := w.Net().Dial("tcp", "db:1")
				if err == nil {
					err = roundTrip(w, c, bufio.NewReader(c))
				}
				loopback = err
			})
			echo(w, "db:2")
		})
		main := db.Processes()[0]
		h.Go(func(w *dst.World) {
			w.Sleep(50 * time.Millisecond)
			c1, err1 := w.Net().Dial("tcp", "db:1")
			c2, err2 := w.Net().Dial("tcp", "db:2")
			if err1 != nil || err2 != nil {
				h.Failf("dial: %v, %v", err1, err2)
				return
			}
			r1, r2 := bufio.NewReader(c1), bufio.NewReader(c2)
			check(roundTrip(w, c2, r2) == nil, "the sidecar's echo before the kill")

			side.Kill()
			w.Sleep(10 * time.Millisecond)
			check(side.Dead() && !main.Dead(), "after killing the sidecar: sidecar dead %v, main dead %v", side.Dead(), main.Dead())
			c2.SetReadDeadline(w.Now().Add(time.Second))
			_, err := r2.ReadString('\n')
			check(err == io.EOF, "the sidecar's peer read %v, want EOF", err)
			check(roundTrip(w, c1, r1) == nil, "the main process's echo after the sidecar's kill")
			unlock, err := dst.LockFile(db.World().FS(), "side.lock")
			check(err == nil, "the killed sidecar's lock: %v, want it free", err)
			if err == nil {
				unlock()
			}
			_, err = dst.LockFile(db.World().FS(), "main.lock")
			check(errors.Is(err, dst.ErrLocked), "the main process's lock: %v, want still held", err)
			data, err := dst.ReadFile(db.World().FS(), "side.txt")
			check(err == nil && string(data) == "unsynced", "the sidecar's unsynced file after its kill: %q, %v", data, err)

			side.Restart()
			w.Sleep(10 * time.Millisecond)
			check(!side.Dead() && sideBoots == 2, "the sidecar's restart: dead %v, boots %d", side.Dead(), sideBoots)

			h.Partition([]string{"db"}, []string{"test"})
			cut = true
			w.Sleep(100 * time.Millisecond)
			check(loopback == nil, "loopback while the host is cut off: %v", loopback)
			h.Heal()

			side.Pause()
			check(side.Paused() && !main.Paused(), "pausing the sidecar: sidecar paused %v, main paused %v", side.Paused(), main.Paused())
			check(roundTrip(w, c1, r1) == nil, "the main process's echo while the sidecar is paused")
			side.Resume()

			db.PowerOff()
			check(main.Dead() && side.Dead(), "after a power loss: main dead %v, sidecar dead %v", main.Dead(), side.Dead())
			db.PowerOn()
			w.Sleep(10 * time.Millisecond)
			check(!main.Dead() && !side.Dead() && sideBoots == 3, "after the power returns: main dead %v, sidecar dead %v, sidecar boots %d", main.Dead(), side.Dead(), sideBoots)
			reached = true
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if len(fails) > 0 || !reached {
		t.Fatalf("reached the end: %v\n%s", reached, strings.Join(fails, "\n"))
	}
}

// Verifies: [host-and-process]
// Fails if: under MaxDown(1), a host whose sidecar alone is dead (or
// paused) counts as down, refusing a power loss of another host; or (the
// negative) one whose main process is dead doesn't.
func TestSidecarDoesntCountDown(t *testing.T) {
	var got []string
	reached := false
	res := runSeed(1, Options{Faults: fault.Mix{}.Limit(fault.MaxDown(1)), FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
		idle := func(w *dst.World) { w.Sleep(time.Hour) }
		a, b := h.Host("a", idle), h.Host("b", idle)
		side := h.Process(a, "side", idle)
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			side.Kill()
			if !(hostT{b}).PowerOff() {
				got = append(got, "a killed sidecar on a refused powering off b")
			}
			(hostT{b}).PowerOn()
			side.Restart()
			side.Pause()
			if !(hostT{b}).PowerOff() {
				got = append(got, "a paused sidecar on a refused powering off b")
			}
			(hostT{b}).PowerOn()
			side.Resume()
			a.Kill()
			if (hostT{b}).PowerOff() {
				got = append(got, "a's main process dead, b's power loss was allowed under MaxDown(1)")
			}
			reached = true
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if len(got) > 0 || !reached {
		t.Fatalf("reached the end: %v\n%s", reached, strings.Join(got, "\n"))
	}
}
