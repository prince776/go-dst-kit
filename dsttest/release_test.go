package dsttest_test

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/sim"
)

// strander leaves goroutines parked for good at the run's end, the way
// real tests do: one blocked on a channel nobody sends on, a client
// blocked on that channel holding a connection with 60 KB unread and the
// harness (whose Final check closes over 64 KB), and a server that wrote
// a file and holds a closed handle of another, unlinked, of 64 KB; and it spawns many short goroutines, whose
// Tasks the run used to keep. stranded counts the runs whose client got
// that far, so the measure can't pass by never building what it measures.
func strander(h *dsttest.Harness) {
	held := make([]byte, 64<<10) // a test's state its check closes over
	h.Final("holds", func(*dst.World) error { runtime.KeepAlive(held); return nil })
	h.Host("db", func(w *dst.World) {
		f, err := w.FS().OpenFile("data", os.O_CREATE|os.O_RDWR, 0o644)
		if err == nil {
			f.Write(make([]byte, 64<<10))
			f.Sync()
		}
		// Closed and unlinked, but still held: only the handle reaches
		// its bytes.
		g, err := w.FS().OpenFile("gone", os.O_CREATE|os.O_RDWR, 0o644)
		if err == nil {
			g.Write(make([]byte, 64<<10))
			g.Sync()
			g.Close()
			w.FS().Remove("gone")
			if d, err := w.FS().OpenFile(".", os.O_RDONLY, 0); err == nil {
				d.Sync() // the unlink is durable: no pending operation reaches the file
				d.Close()
			}
		}
		ln, err := w.Net().Listen("tcp", ":9")
		if err != nil {
			return
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				break
			}
			c.Write(make([]byte, 60<<10)) // sits in the client's buffer (the window is at least 64 KB): it never reads
		}
		runtime.KeepAlive(g)
	})
	h.Go(func(w *dst.World) {
		never := dst.MakeChan[int](w, 0)
		w.Go(func() { never.Recv() })
		w.Sleep(10 * time.Millisecond)
		c, err := w.Net().Dial("tcp", "db:9")
		if err != nil {
			return
		}
		for range 2000 {
			w.Go(func() {})
		}
		w.Sleep(10 * time.Millisecond) // the server's 60 KB arrive, unread; the short goroutines finish
		stranded.Add(1)
		never.Recv() // parked for good, holding c and h
		runtime.KeepAlive(c)
		runtime.KeepAlive(h)
	})
}

var stranded atomic.Int64

// Verifies: [released-runs-hollow]
// Fails if: the heap a finished run leaves behind (its goroutines parked
// for good, holding its Tasks, a disk, a connection with 60 KB unread, a
// channel, the harness with a check holding 64 KB, and a closed handle
// of an unlinked 64 KB file) grows by more than 48 KB a seed: what the task table (2000
// Tasks), the disk's images, the connection's buffers or the check's
// state would cost if a run kept them; or (negative) fewer than 40 of 50 runs strand that
// client.
func TestReleasedRunsHollow(t *testing.T) {
	if testing.Short() {
		t.Skip("measures the heap over 60 runs")
	}
	o := dsttest.Options{FaultPhase: 50 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapInuse
	}
	run := func(from, n uint64) {
		for s := from; s < from+n; s++ {
			dsttest.RunSeed(s, o, strander, nil)
		}
	}
	run(1, 10) // warm up: caches, pools, site tables
	h0 := heap()
	stranded.Store(0)
	run(100, 50)
	if k := stranded.Load(); k < 40 {
		t.Fatalf("only %d of 50 runs stranded a client holding unread data: the measure is vacuous", k)
	}
	per := (int64(heap()) - int64(h0)) / 50
	t.Logf("%d bytes retained per finished run", per)
	if per > 48<<10 {
		t.Fatalf("a finished run keeps %d KB of heap (want at most 48 KB): the run's own state outlives it", per>>10)
	}
}

// blob is a device of the test's own holding 128 KB, as a user's disk or
// store would; keepingBlob is the same without a Release.
type blob struct{ data []byte }

func (b *blob) Release() { b.data = nil }

type keepingBlob struct{ data []byte }

// fakeStore is a test's own fake, holding 128 KB in its tables.
type fakeStore struct{ rows map[int][]byte }

// userStrander leaves a goroutine parked for good holding a device of
// the test's own and a fake; release says whether the device has a
// Release and whether the fake is registered with OnRelease.
func userStrander(releasing, onRelease bool) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		fake := &fakeStore{rows: map[int][]byte{}}
		for i := range 4 {
			fake.rows[i] = make([]byte, 32<<10)
		}
		if onRelease {
			h.OnRelease(func() { fake.rows = nil })
		}
		dev := dsttest.Device("blob", func(sim.Env) any {
			if releasing {
				return &blob{data: make([]byte, 128<<10)}
			}
			return &keepingBlob{data: make([]byte, 128<<10)}
		})
		h.Host("app", func(w *dst.World) {
			b := dst.Device[any](w, "blob")
			never := dst.MakeChan[int](w, 0)
			stranded.Add(1)
			never.Recv() // parked for good, holding the device and the fake
			runtime.KeepAlive(b)
			runtime.KeepAlive(fake)
		}, dev)
	}
}

// Verifies: [devices-released], [on-release-called]
// Fails if: a device of the test's own that is a device.Releaser, or a
// fake whose emptying OnRelease registered, held by a goroutine the run
// left parked, still costs its 128 KB a run once the run is over (more
// than 48 KB a run retained); or, against vacuity, the same device
// without a Release, or the fake without OnRelease, doesn't (less than
// 96 KB a run: the measure can't see them), or fewer than 25 of 30 runs
// strand the goroutine holding them.
func TestUserStateReleased(t *testing.T) {
	if testing.Short() {
		t.Skip("measures the heap over 90 runs")
	}
	o := dsttest.Options{FaultPhase: 20 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapInuse
	}
	per := func(setup func(h *dsttest.Harness)) int64 {
		for s := uint64(1); s <= 5; s++ { // warm up
			dsttest.RunSeed(s, o, setup, nil)
		}
		h0 := heap()
		stranded.Store(0)
		for s := uint64(100); s < 130; s++ {
			dsttest.RunSeed(s, o, setup, nil)
		}
		if k := stranded.Load(); k < 25 {
			t.Fatalf("only %d of 30 runs stranded a goroutine holding the device and the fake: the measure is vacuous", k)
		}
		return (int64(heap()) - int64(h0)) / 30
	}
	both, noRelease, noOnRelease := per(userStrander(true, true)), per(userStrander(false, true)), per(userStrander(true, false))
	t.Logf("retained per run: both released %d B; device without Release %d B; fake without OnRelease %d B", both, noRelease, noOnRelease)
	if both > 48<<10 {
		t.Errorf("a released device and fake still cost %d KB a run (want at most 48 KB): Release or OnRelease wasn't called", both>>10)
	}
	if noRelease < 96<<10 || noOnRelease < 96<<10 {
		t.Errorf("without Release (%d KB a run) or without OnRelease (%d KB a run) the run's own state doesn't show: the measure proves nothing", noRelease>>10, noOnRelease>>10)
	}
}

// Verifies: [late-callers-survive]
// Fails if: a raw goroutine that uses, after its run ended, a connection,
// a listener, a UDP socket, a file, the disk or the World's clock and
// goroutines panics, blocks, or (sockets and handles) is told anything
// but that it is closed; or, the negative case, the same objects already
// said so while the run was on, so the test proves nothing.
func TestLateCallersSurvive(t *testing.T) {
	type use struct {
		name string
		do   func() error
		want error // nil: any answer
	}
	var uses []use
	b := make([]byte, 4)
	o := dsttest.Options{FaultPhase: 100 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	r := dsttest.RunSeed(1, o, func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", ":1")
			if err != nil {
				return
			}
			uses = append(uses, use{"Accept", func() error { _, err := ln.Accept(); return err }, net.ErrClosed})
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Write(b)
			}
		})
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			for _, op := range []struct {
				name string
				do   func(c net.Conn) error
			}{
				{"conn Read", func(c net.Conn) error { _, err := c.Read(b); return err }},
				{"conn Write", func(c net.Conn) error { _, err := c.Write(b); return err }},
				{"conn Close", func(c net.Conn) error { return c.Close() }},
			} {
				c, err := w.Net().Dial("tcp", "a:1")
				if err != nil {
					h.Failf("dial: %v", err)
					return
				}
				if _, err := c.Write(b); err != nil {
					h.Failf("the connection was closed during the run: %v", err)
				}
				uses = append(uses, use{op.name, func() error { return op.do(c) }, net.ErrClosed})
			}
			pc, err := w.Net().ListenPacket("udp", ":9")
			if err != nil {
				h.Failf("udp: %v", err)
				return
			}
			f, err := w.FS().OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
			if err == nil {
				_, err = f.Write(b)
			}
			if err != nil {
				h.Failf("the file was closed during the run: %v", err)
				return
			}
			uses = append(uses,
				use{"udp ReadFrom", func() error { _, _, err := pc.ReadFrom(b); return err }, net.ErrClosed},
				use{"file Write", func() error { _, err := f.Write(b); return err }, fs.ErrClosed},
				use{"file Sync", f.Sync, fs.ErrClosed},
				use{"file Close", f.Close, fs.ErrClosed},
				use{"Rename", func() error { return w.FS().Rename("f", "g") }, fs.ErrNotExist},
				use{"OpenFile create", func() error { _, err := w.FS().OpenFile("n", os.O_CREATE|os.O_RDWR, 0o644); return err }, nil},
				use{"Now", func() error { w.Now(); return nil }, nil},
				use{"Sleep", func() error { w.Sleep(time.Second); return nil }, nil},
				use{"Go", func() error { w.Go(func() {}); return nil }, nil},
			)
		})
	}, nil)
	if r.Err != nil || len(uses) != 13 {
		t.Fatalf("the run: %v, with %d objects to use after it", r.Err, len(uses))
	}
	for _, u := range uses {
		done := make(chan error, 1)
		go func() {
			defer func() {
				if p := recover(); p != nil {
					done <- fmt.Errorf("panic: %v", p)
				}
			}()
			err := u.do()
			if u.want == nil {
				err = nil
			} else if errors.Is(err, u.want) {
				err = nil
			} else {
				err = fmt.Errorf("got %v, want %v", err, u.want)
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%s after the run: %v", u.name, err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s after the run blocks", u.name)
		}
	}
}

// Verifies: [released-runs-hollow]
// Fails if: a goroutine left parked for good that holds its World, a file
// and a connection keeps what the run's callbacks close over (a variable
// of setup that a host's start function captured) alive after the run.
func TestParkedGoroutineKeepsNoState(t *testing.T) {
	o := dsttest.Options{FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	const runs = 20
	var freed, parked atomic.Int64
	for seed := uint64(1); seed <= runs; seed++ {
		dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
			state := &struct{ b [64 << 10]byte }{}
			runtime.SetFinalizer(state, func(any) { freed.Add(1) })
			h.Host("b", func(w *dst.World) {
				if ln, err := w.Net().Listen("tcp", ":1"); err == nil {
					ln.Accept()
				}
			})
			h.Host("a", func(w *dst.World) {
				state.b[0]++
				func(w *dst.World) {
					w.Sleep(time.Millisecond)
					f, ferr := w.FS().OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
					c, cerr := w.Net().Dial("tcp", "b:1")
					if ferr == nil && cerr == nil {
						parked.Add(1)
					}
					w.Sleep(1000 * time.Hour)
					runtime.KeepAlive(w)
					runtime.KeepAlive(f)
					runtime.KeepAlive(c)
				}(w)
			})
		}, nil)
	}
	if parked.Load() != runs {
		t.Fatalf("%d of %d runs parked a goroutine holding a file and a connection", parked.Load(), runs)
	}
	for end := time.Now().Add(10 * time.Second); freed.Load() < runs-1 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		runtime.GC()
	}
	if n := freed.Load(); n < runs-1 { // the last one may sit in a register
		t.Fatalf("the state of %d of %d finished runs was freed", n, runs)
	}
}
