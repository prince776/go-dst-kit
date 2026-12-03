package dsttest_test

import (
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// strander leaves goroutines parked for good at the run's end, the way
// real tests do: one blocked on a channel nobody sends on, a client
// blocked on that channel holding a connection with 60 KB unread, and a
// server that wrote a file; and it spawns many short goroutines, whose
// Tasks the run used to keep. stranded counts the runs whose client got
// that far, so the measure can't pass by never building what it measures.
func strander(h *dsttest.Harness) {
	h.Host("db", func(w *dst.World) {
		f, err := w.FS().OpenFile("data", os.O_CREATE|os.O_RDWR, 0o644)
		if err == nil {
			f.Write(make([]byte, 64<<10))
			f.Sync()
		}
		ln, err := w.Net().Listen("tcp", ":9")
		if err != nil {
			return
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write(make([]byte, 60<<10)) // sits in the client's buffer (the window is at least 64 KB): it never reads
		}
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
		never.Recv() // parked for good, holding c
		runtime.KeepAlive(c)
	})
}

var stranded atomic.Int64

// Verifies: [released-runs-hollow]
// Fails if: the heap a finished run leaves behind (its goroutines parked
// for good, holding its Tasks, a disk, a connection with 60 KB unread and
// a channel) grows by more than 48 KB a seed: what the task table (2000
// Tasks), the disk's images or the connection's buffers would cost if a
// run kept them; or (negative) fewer than 40 of 50 runs strand that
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
