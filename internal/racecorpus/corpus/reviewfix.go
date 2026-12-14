package corpus

// Kind 1, continued: the edges and accesses the independent review of
// race detection found missing or wrong (REVIEW-A, 2026-12-12), each a
// program whose two accesses Go's runtime orders (safe) or leaves
// unordered (racy), with the real World under plain -race as its
// reference.

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
	"github.com/prince776/go-dst-kit/internal/racereport"
)

// primOrProgram: a side named by the program's line, or (the real World's
// reference) by the dst primitive the runtime's access is inside.
func primOrProgram(a, b racereport.Frame) bool {
	side := func(f racereport.Frame) bool {
		return isProgram(f) || strings.HasPrefix(f.Func, racereport.KitRules().Kit+"/dst.")
	}
	return side(a) && side(b)
}

func reviewFixCases() []corpusCase {
	edge := func(name string, racy bool, prog func(w *dst.World)) corpusCase {
		return corpusCase{name: "1/" + name, kind: "1e", racy: racy, real: true, prog: prog}
	}
	prim := func(name string, racy bool, prog func(w *dst.World)) corpusCase {
		c := edge(name, racy, prog)
		c.planted = primOrProgram
		return c
	}
	deadline := func(name string, touch func(ctx context.Context)) corpusCase {
		return edge(name, true, func(w *dst.World) {
			b := &box{}
			ctx, cancel := dst.WithTimeout(w, context.Background(), 2*time.Millisecond)
			defer cancel()
			wait2(w, func() { b.x = 1; touch(ctx) }, func() { w.Sleep(5 * time.Millisecond); _ = b.x })
		})
	}
	// The ioSync edge at a file's tail (B-F1): a ReadAt shorter than its
	// buffer returns io.EOF, and its preads succeeded, so it acquires
	// ioSync as syscall.Pread does; on the built-in disk and a user's.
	tail := func(name string, racy bool) []corpusCase {
		prog := func(w *dst.World) {
			b := &box{}
			f := corpusFile(w, "")
			wait2(w, func() {
				if !racy {
					b.x = 1
				}
				f.WriteAt([]byte("hi"), 0)
				if racy {
					b.x = 1
				}
			}, func() {
				buf := make([]byte, 16)
				for {
					if n, _ := f.ReadAt(buf, 0); n > 0 {
						break
					}
					w.Sleep(100 * time.Microsecond)
				}
				_ = b.x
			})
			f.Close()
		}
		c := edge(name, racy, prog)
		u := c
		u.name, u.mo = c.name+"+user", onDisk(userDisk)
		return []corpusCase{c, u}
	}
	// An integration adapter stands where net/http stands (B-F4): a
	// handler that hands its ResponseWriter to a goroutine and returns
	// races with the server finishing the response, as Go's -race reports
	// with net/http; its twin waits for the goroutine first.
	httpLate := func(name string, racy bool) corpusCase {
		c := edge(name, racy, func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "localhost:0")
			if err != nil {
				panic(err)
			}
			srv := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				wrote := dst.MakeChan[int](w, 1)
				w.Go(func() {
					io.WriteString(rw, "late")
					wrote.Send(1)
				})
				if !racy {
					wrote.Recv()
				}
			})}
			w.Go(func() { dsthttp.Serve(w, srv, ln) })
			resp, err := dsthttp.Client(w, &http.Client{}).Get("http://" + ln.Addr().String() + "/")
			if err == nil {
				io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			w.Sleep(5 * time.Millisecond)
			dsthttp.Close(w, srv)
		})
		// The program's write against the server's own code (net/http's,
		// or the adapter's, whose frames are passed over: no frame of the
		// program's on that side).
		c.planted = func(a, b racereport.Frame) bool {
			return isProgram(a) && !isProgram(b) || isProgram(b) && !isProgram(a)
		}
		return c
	}
	var out []corpusCase
	out = append(out, httpLate("racy/http-handler-late-write", true), httpLate("safe/http-handler-write-before-return", false))
	out = append(out, tail("safe/iosync-readat-tail-short", false)...)
	out = append(out, tail("racy/iosync-readat-tail-write-after", true)...)
	return append(out, []corpusCase{
		// Rule L (A-B1): a context's deadline cancel takes the context's
		// mutex; a task that used the context before must not hand its
		// history to the others through the loop.
		deadline("racy/deadline-ctx-done-then-read", func(ctx context.Context) { _ = ctx.Done() }),
		deadline("racy/deadline-ctx-cause-then-read", func(ctx context.Context) { _ = context.Cause(ctx) }),
		deadline("racy/deadline-afterdone-then-read", func(ctx context.Context) { dst.AfterDone(ctx, func() {}) }),
		deadline("racy/deadline-std-child-then-read", func(ctx context.Context) {
			_, cancel := context.WithCancel(ctx)
			_ = cancel
		}),
		// AfterDone (A-S1): f happens after its registration, as
		// context.AfterFunc's (registered under the context's mutex,
		// which the cancel takes before go f()).
		edge("safe/afterdone-registrar-write", false, func(w *dst.World) {
			b := &box{}
			ctx, cancel := dst.WithCancel(w, context.Background())
			done := dst.MakeChan[int](w, 1)
			w.Go(func() { w.Sleep(time.Millisecond); cancel() })
			b.x = 1
			dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
			done.Recv()
		}),
		// The same with the context's Done channel made before the write:
		// the std context's lazy Done no longer takes its mutex then, so
		// only the registration's own edge orders f after the write.
		edge("safe/afterdone-registrar-write-done-first", false, func(w *dst.World) {
			b := &box{}
			ctx, cancel := dst.WithCancel(w, context.Background())
			_ = ctx.Done()
			done := dst.MakeChan[int](w, 1)
			w.Go(func() { w.Sleep(time.Millisecond); cancel() })
			b.x = 1
			dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
			done.Recv()
		}),
		edge("safe/afterdone-registrar-write-deadline", false, func(w *dst.World) {
			b := &box{}
			b.x = 1
			ctx, cancel := dst.WithTimeout(w, context.Background(), 2*time.Millisecond)
			defer cancel()
			done := dst.MakeChan[int](w, 1)
			dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
			done.Recv()
		}),
		edge("racy/afterdone-registrar-write-after", true, func(w *dst.World) {
			b := &box{}
			ctx, cancel := dst.WithCancel(w, context.Background())
			done := dst.MakeChan[int](w, 1)
			w.Go(func() { w.Sleep(time.Millisecond); cancel() })
			dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
			b.x = 1
			done.Recv()
		}),
		// AfterDone (A R2-S1): f is ordered after the registrations made
		// before the cancel (all of them: the context's mutex), and after
		// nothing done after it, a later registration on the context
		// included.
		edge("racy/afterdone-registration-after-cancel", true, func(w *dst.World) {
			b := &box{}
			ctx, cancel := dst.WithCancel(w, context.Background())
			done := dst.MakeChan[int](w, 2)
			dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
			w.Go(func() { cancel(); b.x = 1; dst.AfterDone(ctx, func() {}); done.Send(1) })
			done.Recv()
			done.Recv()
		}),
		edge("safe/afterdone-other-registrar-before-cancel", false, func(w *dst.World) {
			b := &box{}
			ctx, cancel := dst.WithCancel(w, context.Background())
			done := dst.MakeChan[int](w, 2)
			dst.AfterDone(ctx, func() { _ = b.x; done.Send(1) })
			w.Go(func() { b.x = 1; dst.AfterDone(ctx, func() { done.Send(1) }) })
			w.Go(func() { w.Sleep(time.Millisecond); cancel() })
			done.Recv()
			done.Recv()
		}),
		// WaitGroup (A-S2): an Add from 0 unordered with a Wait that
		// blocks is a race on the sema word (sync/waitgroup.go).
		// The reference runs on real time: the Add must come before the
		// Wait blocks, and the Done after, on a loaded CI runner too
		// (100µs and 1ms missed both tries there).
		prim("racy/wg-add-from-zero-vs-wait", true, func(w *dst.World) {
			var wg dst.WaitGroup
			w.Go(func() { wg.Add(1); w.Sleep(50 * time.Millisecond); wg.Done() })
			w.Sleep(10 * time.Millisecond)
			wg.Wait()
		}),
		prim("safe/wg-add-then-wait", false, func(w *dst.World) {
			var wg dst.WaitGroup
			wg.Add(1)
			w.Go(func() { w.Sleep(time.Millisecond); wg.Done() })
			wg.Wait()
		}),
		// Channels (A-S3): a close unordered with a send is a race on the
		// channel's word (chansend's read, closechan's write).
		prim("racy/chan-close-vs-send", true, func(w *dst.World) {
			ch := dst.MakeChan[int](w, 4)
			wait2(w, func() { ch.Send(1) }, func() { w.Sleep(time.Millisecond); ch.Close() })
		}),
		prim("racy/chan-close-vs-select-send", true, func(w *dst.World) {
			ch := dst.MakeChan[int](w, 4)
			never := dst.MakeChan[int](w, 0)
			wait2(w, func() { dst.Select2(w, dst.OnSend(ch, 1, nil), dst.OnRecv(never, nil)) }, func() { w.Sleep(time.Millisecond); ch.Close() })
		}),
		prim("safe/chan-send-then-close", false, func(w *dst.World) {
			ch := dst.MakeChan[int](w, 4)
			sent := dst.MakeChan[int](w, 1)
			wait2(w, func() { ch.Send(1); sent.Send(1) }, func() { sent.Recv(); ch.Close() })
		}),
		// Zero-size elements (A-S4): one sync object for every slot of a
		// buffered channel (runtime/chan.go racenotify), so each send and
		// receive is ordered after every earlier one.
		edge("safe/structchan-buffered-two-sends", false, func(w *dst.World) {
			b := &box{}
			sem := dst.MakeChan[struct{}](w, 2)
			wait2(w, func() { b.x = 1; sem.Send(struct{}{}) }, func() { w.Sleep(time.Millisecond); sem.Send(struct{}{}); _ = b.x })
		}),
		edge("racy/structchan-write-after-send", true, func(w *dst.World) {
			b := &box{}
			sem := dst.MakeChan[struct{}](w, 2)
			wait2(w, func() { sem.Send(struct{}{}); b.x = 1 }, func() { w.Sleep(time.Millisecond); sem.Send(struct{}{}); _ = b.x })
		}),
		// Unbuffered (A-N1): the receive happens before the send
		// completes, whichever side parks first.
		edge("safe/chan-unbuffered-recv-before-send-receiver-parks", false, func(w *dst.World) {
			b := &box{}
			ch := dst.MakeChan[int](w, 0)
			wait2(w, func() { b.x = 1; ch.Recv() }, func() { w.Sleep(time.Millisecond); ch.Send(1); _ = b.x })
		}),
		edge("safe/chan-unbuffered-recv-before-send-sender-parks", false, func(w *dst.World) {
			b := &box{}
			ch := dst.MakeChan[int](w, 0)
			wait2(w, func() { w.Sleep(time.Millisecond); b.x = 1; ch.Recv() }, func() { ch.Send(1); _ = b.x })
		}),
	}...)
}
