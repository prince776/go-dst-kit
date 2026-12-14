package corpus

// Kind 1 of the corpus: app vs app, one case per primitive and edge
// (race POC step 1's table, as internal/sched's [race-program-edges]
// carries it in dst's raceedges_race_test.go).

import (
	"context"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

type box struct{ x, y int }

type raceCase struct {
	name string
	racy bool
	prog func(w *dst.World)
}

// wait2 runs a and b as two goroutines and waits for both on a WaitGroup
// (edges to the caller only, never between a and b).
func wait2(w *dst.World, a, b func()) {
	var wg dst.WaitGroup
	wg.Go(w, a)
	wg.Go(w, b)
	wg.Wait()
}

var raceCases = []raceCase{
	// ---- racy: an unsynchronised write/write or write/read in user code ----
	{"racy/plain-ww", true, func(w *dst.World) {
		b := &box{}
		wait2(w, func() { b.x = 1 }, func() { b.x = 2 })
	}},
	{"racy/plain-wr", true, func(w *dst.World) {
		b := &box{}
		wait2(w, func() { b.x = 1 }, func() { _ = b.x })
	}},
	{"racy/spawn-after", true, func(w *dst.World) { // the parent writes after the go
		b := &box{}
		done := dst.MakeChan[int](w, 0)
		w.Go(func() { _ = b.x; done.Send(1) })
		b.x = 1
		done.Recv()
	}},
	{"racy/chan-write-after-send", true, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { ch.Send(1); b.x = 1 }, func() { ch.Recv(); _ = b.x })
	}},
	{"racy/chan-buffered-wrong-slot", true, func(w *dst.World) {
		// C receives A's value, not B's: B's write isn't ordered before C's read.
		b := &box{}
		ch := dst.MakeChan[int](w, 2)
		startB := dst.MakeChan[int](w, 0)
		var wg dst.WaitGroup
		wg.Go(w, func() { ch.Send(1); startB.Send(1) })
		wg.Go(w, func() { startB.Recv(); b.x = 1; ch.Send(2) })
		wg.Go(w, func() {
			if v, _ := ch.Recv(); v == 1 {
				_ = b.x
			}
		})
		wg.Wait()
	}},
	{"racy/chan-buffered-send-before-recv", true, func(w *dst.World) {
		// buffered: the receive does NOT happen before the send completes
		b := &box{}
		ch := dst.MakeChan[int](w, 1)
		wait2(w, func() { b.x = 1; ch.Recv() }, func() { ch.Send(1); _ = b.x })
	}},
	{"racy/waitgroup-done-before-write", true, func(w *dst.World) {
		b := &box{}
		var wg dst.WaitGroup
		wg.Add(1)
		w.Go(func() { wg.Done(); b.x = 1 })
		wg.Wait()
		_ = b.x
		w.Sleep(time.Second)
	}},
	{"racy/afterfunc-write-after-arm", true, func(w *dst.World) {
		b := &box{}
		w.AfterFunc(time.Millisecond, func() { b.x = 2 })
		b.x = 1
		w.Sleep(time.Second)
	}},
	{"racy/mutex-one-side", true, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		wait2(w, func() { mu.Lock(); b.x = 1; mu.Unlock() }, func() { b.x = 2 })
	}},
	{"racy/mutex-two-locks", true, func(w *dst.World) {
		b := &box{}
		var mu1, mu2 dst.Mutex
		wait2(w, func() { mu1.Lock(); b.x = 1; mu1.Unlock() }, func() { mu2.Lock(); b.x = 2; mu2.Unlock() })
	}},
	{"racy/rwmutex-write-under-rlock", true, func(w *dst.World) {
		b := &box{}
		var rw dst.RWMutex
		wait2(w, func() { rw.RLock(); b.x = 1; rw.RUnlock() }, func() { rw.RLock(); _ = b.x; rw.RUnlock() })
	}},
	{"racy/once-outside", true, func(w *dst.World) {
		b := &box{}
		var once dst.Once
		wait2(w, func() { b.x = 1 }, func() { once.Do(func() { _ = b.x }) })
	}},
	{"racy/context-write-after-cancel", true, func(w *dst.World) {
		b := &box{}
		ctx, cancel := dst.WithCancel(w, context.Background())
		wait2(w, func() { cancel(); b.x = 1 }, func() { dst.Done(ctx).Recv(); _ = b.x })
	}},
	{"racy/select-write-after-send", true, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() {
			dst.Select(w, dst.OnSend(ch, 1, nil))
			b.x = 1
		}, func() {
			dst.Select(w, dst.OnRecv(ch, func(int, bool) {}))
			_ = b.x
		})
	}},
	{"racy/cond-write-after-signal", true, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		c := dst.NewCond(&mu)
		ready := false
		wait2(w, func() {
			mu.Lock()
			ready = true
			mu.Unlock()
			c.Signal()
			b.x = 1
		}, func() {
			mu.Lock()
			for !ready {
				c.Wait()
			}
			mu.Unlock()
			_ = b.x
		})
	}},
	{"racy/atomic-write-after-store", true, func(w *dst.World) {
		b := &box{}
		var flag dst.Int32
		wait2(w, func() { flag.Store(1); b.x = 1 }, func() {
			for flag.Load() == 0 {
				w.Yield()
			}
			_ = b.x
		})
	}},

	// ---- safe: one per primitive, each edge exercised ----
	{"safe/spawn", false, func(w *dst.World) {
		b := &box{}
		b.x = 1
		done := dst.MakeChan[int](w, 0)
		w.Go(func() { _ = b.x; b.x = 2; done.Send(1) })
		done.Recv()
		_ = b.x
	}},
	{"safe/chan-unbuffered-send-recv", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { b.x = 1; ch.Send(1) }, func() { ch.Recv(); _ = b.x })
	}},
	{"safe/chan-unbuffered-recv-before-send-completes", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { b.x = 1; ch.Recv() }, func() { ch.Send(1); _ = b.x })
	}},
	{"safe/chan-buffered-send-recv", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[*box](w, 4)
		wait2(w, func() {
			for i := range 3 {
				b.x = i
				ch.Send(b)
				b = &box{}
			}
		}, func() {
			for range 3 {
				v, _ := ch.Recv()
				_ = v.x
			}
		})
	}},
	{"safe/chan-buffered-semaphore", false, func(w *dst.World) {
		// the kth receive happens before the (k+C)th send completes
		b := &box{}
		sem := dst.MakeChan[int](w, 1)
		var wg dst.WaitGroup
		for range 3 {
			wg.Go(w, func() {
				sem.Send(1)
				b.x++
				w.Sleep(time.Millisecond)
				sem.Recv()
			})
		}
		wg.Wait()
	}},
	{"safe/chan-buffered-blocked-sender", false, func(w *dst.World) {
		// a full buffer: the second send parks, a receive moves it in
		b := &box{}
		ch := dst.MakeChan[int](w, 1)
		wait2(w, func() {
			ch.Send(1)
			b.x = 1
			ch.Send(2)
		}, func() {
			w.Sleep(time.Millisecond)
			ch.Recv()
			ch.Recv()
			_ = b.x
		})
	}},
	{"safe/chan-close", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 0)
		wait2(w, func() { b.x = 1; ch.Close() }, func() {
			for range ch.All() {
			}
			_ = b.x
		})
	}},
	{"safe/select", false, func(w *dst.World) {
		b := &box{}
		ch1 := dst.MakeChan[int](w, 0)
		ch2 := dst.MakeChan[int](w, 0)
		wait2(w, func() {
			b.x = 1
			dst.Select(w, dst.OnSend(ch1, 1, nil), dst.OnSend(ch2, 2, nil))
			w.Sleep(time.Millisecond)
			b.y = 1
			ch1.Send(3)
		}, func() {
			dst.Select(w, dst.OnRecv(ch1, func(int, bool) {}), dst.OnRecv(ch2, func(int, bool) {}))
			_ = b.x
			dst.Select(w, dst.OnRecv(ch1, func(int, bool) {}), dst.OnRecv(ch2, func(int, bool) {}))
			_ = b.y
		})
	}},
	{"safe/mutex", false, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		var wg dst.WaitGroup
		for range 3 {
			wg.Go(w, func() {
				mu.Lock()
				b.x++
				w.Sleep(time.Millisecond) // held across a wait: the others park on it
				mu.Unlock()
			})
		}
		wg.Wait()
	}},
	{"safe/rwmutex", false, func(w *dst.World) {
		b := &box{}
		var rw dst.RWMutex
		var wg dst.WaitGroup
		wg.Go(w, func() { rw.Lock(); b.x = 1; w.Sleep(time.Millisecond); rw.Unlock() })
		for range 2 {
			wg.Go(w, func() { rw.RLock(); _ = b.x; rw.RUnlock() })
		}
		wg.Wait()
	}},
	{"safe/waitgroup", false, func(w *dst.World) {
		xs := make([]int, 3)
		var wg dst.WaitGroup
		for i := range xs {
			wg.Add(1)
			w.Go(func() { w.Sleep(time.Duration(i) * time.Millisecond); xs[i] = i; wg.Done() })
		}
		wg.Wait()
		_ = xs[0] + xs[1] + xs[2]
	}},
	{"safe/once", false, func(w *dst.World) {
		b := &box{}
		var once dst.Once
		read := func() { once.Do(func() { b.x = 1 }); _ = b.x }
		wait2(w, read, read)
	}},
	{"safe/context-done-and-err", false, func(w *dst.World) {
		b := &box{}
		ctx, cancel := dst.WithCancel(w, context.Background())
		var wg dst.WaitGroup
		wg.Go(w, func() { b.x = 1; b.y = 1; cancel() })
		wg.Go(w, func() { dst.Done(ctx).Recv(); _ = b.x })
		wg.Go(w, func() {
			for ctx.Err() == nil {
				w.Yield()
			}
			_ = b.y
		})
		wg.Wait()
	}},
	{"safe/afterfunc", false, func(w *dst.World) {
		b := &box{}
		b.x = 1
		w.AfterFunc(time.Millisecond, func() { _ = b.x })
		w.Sleep(time.Second)
	}},
	{"safe/cond", false, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		c := dst.NewCond(&mu)
		ready := false
		wait2(w, func() {
			mu.Lock()
			b.x = 1
			ready = true
			mu.Unlock()
			c.Signal()
		}, func() {
			mu.Lock()
			for !ready {
				c.Wait()
			}
			_ = b.x
			mu.Unlock()
		})
	}},
	{"safe/atomic", false, func(w *dst.World) {
		b := &box{}
		var flag dst.Int32
		wait2(w, func() { b.x = 1; flag.Store(1) }, func() {
			for flag.Load() == 0 {
				w.Yield()
			}
			_ = b.x
		})
	}},
	{"safe/sleep-only", false, func(w *dst.World) {
		// goroutines that share nothing, through many handoffs
		wait2(w, func() {
			b := &box{}
			for i := range 5 {
				b.x = i
				w.Sleep(time.Millisecond)
			}
		}, func() {
			b := &box{}
			for i := range 5 {
				b.y = i
				w.Yield()
			}
		})
	}},
}

// poolProg: A writes a few objects and puts each in a pool (racy: and
// writes it again after the Put); B gets one on its own goroutine and
// reads it. Nothing else orders them: only the pool's Put -> Get edge.
// A puts up to four objects (sync.Pool under -race drops one Put in four);
// B retries an empty Get (New is nil) a bounded number of times.
func poolProg(w *dst.World, racy bool) {
	var p dst.Pool
	wait2(w, func() {
		for range 4 {
			b := &box{x: 1}
			p.Put(b)
			if racy {
				b.y = 2 // use after Put
			}
			w.Sleep(time.Millisecond)
		}
	}, func() {
		for range 200 {
			if b, ok := p.Get().(*box); ok {
				_ = b.x
				_ = b.y
				return
			}
			w.Sleep(100 * time.Microsecond)
		}
	})
}
