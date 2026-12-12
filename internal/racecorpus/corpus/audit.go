package corpus

// Kind 1, continued: the edges of the dst primitives the first table
// doesn't reach (stage 8b's audit of every dst primitive Go annotates
// under -race). Each is a program whose two accesses only the primitive
// orders (safe) or leaves unordered (racy), with the real World under
// plain -race as its reference.

import (
	"context"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

var auditCases = []raceCase{
	// ---- dst.Pool ([race-pool-edge]): a Put happens before the Get that
	// returns the object, as sync.Pool's race annotations make it
	// (sync/pool.go) ----
	{"safe/pool-put-then-get", false, func(w *dst.World) { poolProg(w, false) }},
	{"racy/pool-write-after-put", true, func(w *dst.World) { poolProg(w, true) }},
	// A timer's Reset happens before its channel's value is received
	// (runtime/time.go: resetTimer releases the timer, its run acquires
	// it, then sendTime's channel send).
	{"safe/timer-reset-then-recv", false, func(w *dst.World) {
		b := &box{}
		t := w.NewTimer(time.Hour)
		t.Stop()
		wait2(w, func() { b.x = 1; t.Reset(time.Millisecond) }, func() { t.C.Recv(); _ = b.x })
	}},
	{"racy/timer-write-after-reset", true, func(w *dst.World) {
		b := &box{}
		t := w.NewTimer(time.Hour)
		t.Stop()
		wait2(w, func() { t.Reset(time.Millisecond); b.x = 1 }, func() { t.C.Recv(); _ = b.x })
	}},
	// A ticker's Reset, the same (newTimer/resetTimer for a Ticker).
	{"safe/ticker-reset-then-recv", false, func(w *dst.World) {
		b := &box{}
		tk := w.NewTicker(time.Hour)
		tk.Stop()
		wait2(w, func() { b.x = 1; tk.Reset(time.Millisecond) }, func() { tk.C.Recv(); tk.Stop(); _ = b.x })
	}},
	// TrySend and TryRecv are a channel's send and receive.
	{"safe/chan-trysend-tryrecv", false, func(w *dst.World) {
		b := &box{}
		ch := dst.MakeChan[int](w, 1)
		wait2(w, func() { b.x = 1; ch.TrySend(1) }, func() {
			for {
				if _, _, got := ch.TryRecv(); got {
					break
				}
				w.Yield()
			}
			_ = b.x
		})
	}},
	// A cancel happens before an AfterDone callback (context.AfterFunc
	// starts f's goroutine from the cancel).
	{"safe/afterdone-cancel", false, func(w *dst.World) {
		b := &box{}
		ctx, cancel := dst.WithCancel(w, context.Background())
		done := dst.MakeChan[int](w, 1)
		dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
		wait2(w, func() { b.x = 1; cancel() }, func() { done.Recv() })
	}},
	{"racy/afterdone-write-after-cancel", true, func(w *dst.World) {
		b := &box{}
		ctx, cancel := dst.WithCancel(w, context.Background())
		done := dst.MakeChan[int](w, 1)
		dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
		wait2(w, func() { cancel(); b.x = 1 }, func() { done.Recv() })
	}},
	// A Pipe's Write happens before the Read that returns its bytes
	// (io.Pipe: a channel hand-off).
	{"safe/pipe-write-read", false, func(w *dst.World) {
		b := &box{}
		pr, pw := dst.Pipe(w)
		wait2(w, func() { b.x = 1; pw.Write([]byte{1}) }, func() {
			buf := make([]byte, 1)
			pr.Read(buf)
			_ = b.x
		})
	}},
	// TryLock that succeeds acquires as Lock does.
	{"safe/mutex-trylock", false, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		wait2(w, func() { mu.Lock(); b.x = 1; mu.Unlock() }, func() {
			for !mu.TryLock() {
				w.Yield()
			}
			_ = b.x
			mu.Unlock()
		})
	}},
	// OnceValue's f happens before every call's return.
	{"safe/oncevalue", false, func(w *dst.World) {
		b := &box{}
		get := dst.OnceValue(func() int { b.x = 1; return 1 })
		read := func() { get(); _ = b.x }
		wait2(w, read, read)
	}},
	// Broadcast, as Signal.
	{"safe/cond-broadcast", false, func(w *dst.World) {
		b := &box{}
		var mu dst.Mutex
		c := dst.NewCond(&mu)
		ready := false
		wait2(w, func() {
			mu.Lock()
			b.x = 1
			ready = true
			mu.Unlock()
			c.Broadcast()
		}, func() {
			mu.Lock()
			for !ready {
				c.Wait()
			}
			mu.Unlock()
			_ = b.x
		})
	}},
}
