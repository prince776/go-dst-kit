package dst_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

// simulate runs body as the one process of host "app", in one seed of a
// simulation whose clocks read true time: the examples' sandbox. Code
// written against a *dst.World runs the same in production on the real
// World.
func simulate(opts dsttest.Options, body func(w *dst.World)) {
	opts.Clock = dsttest.ClockOptions{Synchronized: true}
	r := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { h.Host("app", body) }, nil)
	if r.Err != nil {
		fmt.Println("run failed:", r.Err)
	}
}

// Code takes a *dst.World and uses it for everything that waits. In a
// simulation, sleeping costs nothing: the clock jumps to the next timer.
func Example() {
	// ExactTime: the output prints exact times. Without it the goroutines'
	// own work takes a little time in half the seeds.
	simulate(dsttest.Options{ExactTime: true}, func(w *dst.World) {
		start := w.Now()
		var wg dst.WaitGroup
		for _, d := range []time.Duration{3 * time.Second, time.Second, 2 * time.Second} {
			wg.Add(1)
			w.Go(func() {
				defer wg.Done()
				w.Sleep(d)
				fmt.Println("woke after", w.Since(start))
			})
		}
		wg.Wait()
		fmt.Println("all done after", w.Since(start))
	})
	// Output:
	// woke after 1s
	// woke after 2s
	// woke after 3s
	// all done after 3s
}

// w.Go is the go statement. In a simulation one goroutine runs at a time,
// and the seed picks which.
func ExampleWorld_Go() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		done := dst.MakeChan[string](w, 0)
		w.Go(func() { done.Send("hello from a goroutine") })
		msg, _ := done.Recv()
		fmt.Println(msg)
	})
	// Output:
	// hello from a goroutine
}

// A Chan is a channel the World schedules: Send, Recv and Close are the
// channel operations, and All is a range over it.
func ExampleMakeChan() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		c := dst.MakeChan[int](w, 3)
		w.Go(func() {
			for i := range 3 {
				c.Send(i * i)
			}
			c.Close()
		})
		for v := range c.All() {
			fmt.Println(v)
		}
	})
	// Output:
	// 0
	// 1
	// 4
}

// Select is the select statement: here, a receive or a timeout.
func ExampleSelect() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		replies := dst.MakeChan[string](w, 0) // nobody ever answers
		dst.Select(w,
			dst.OnRecv(replies, func(r string, ok bool) { fmt.Println("reply:", r) }),
			dst.OnRecv(w.After(time.Second), func(time.Time, bool) { fmt.Println("timed out") }),
		)
	})
	// Output:
	// timed out
}

// Mutex is sync.Mutex; its zero value works. The simulation schedules who
// gets it.
func ExampleMutex() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		var mu dst.Mutex
		var wg dst.WaitGroup
		n := 0
		for range 10 {
			wg.Add(1)
			w.Go(func() {
				defer wg.Done()
				mu.Lock()
				defer mu.Unlock()
				v := n
				w.Sleep(time.Millisecond) // another goroutine runs here, and waits for the lock
				n = v + 1
			})
		}
		wg.Wait()
		fmt.Println(n)
	})
	// Output:
	// 10
}

// WithTimeout is context.WithTimeout on the World's clock.
func ExampleWithTimeout() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		ctx, cancel := dst.WithTimeout(w, context.Background(), 100*time.Millisecond)
		defer cancel()
		start := w.Now()
		dst.Select(w, dst.OnRecv(dst.Done(ctx), nil))
		fmt.Println(ctx.Err(), "after", w.Since(start))
	})
	// Output:
	// context deadline exceeded after 100ms
}

// w.FS() is the os package: in a simulation, the host's simulated disk.
func ExampleWorld_FS() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		if err := dst.WriteFile(w.FS(), "greeting", []byte("hello, disk"), 0o644); err != nil {
			fmt.Println(err)
			return
		}
		data, err := dst.ReadFile(w.FS(), "greeting")
		fmt.Println(string(data), err)
	})
	// Output:
	// hello, disk <nil>
}

// w.Net() is the net package: in a simulation, the simulated network.
// A host's address is its name.
func ExampleWorld_Net() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "app:7000")
		if err != nil {
			fmt.Println(err)
			return
		}
		w.Go(func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "hello over tcp")
			c.Close()
		})
		c, err := w.Net().Dial("tcp", "app:7000")
		if err != nil {
			fmt.Println(err)
			return
		}
		msg, _ := io.ReadAll(c)
		fmt.Println(string(msg))
	})
	// Output:
	// hello over tcp
}

var errUnavailable = errors.New("bank: unavailable")

// The pattern for a service the simulation doesn't run, as
// examples/systems/payments shows it: the fake (Bank) is plain Go with
// dst.Step in its methods, marking where the service can stop partway;
// a test-side wrapper (faultyBank) puts one dst.Call around each
// method; and the production code is handed the wrapper in place of
// the real client, calling it through a context that carries the World.

// Banker is the real client's interface: what production code calls.
type Banker interface {
	Transfer(ctx context.Context, order string) error
}

// Bank is the fake: it pays each order once, and its Steps mark where a
// transfer can stop partway.
type Bank struct{ paid map[string]bool }

func (b *Bank) Transfer(ctx context.Context, order string) error {
	w := dst.FromContext(ctx)
	if err := dst.Step(w, "received"); err != nil {
		return err // stopped before paying
	}
	b.paid[order] = true
	return dst.Step(w, "paid") // stopped after paying, before replying
}

// faultyBank adds the faults: one dst.Call around each of the fake's
// methods. The test hands it to the production code, which never sees
// the difference.
type faultyBank struct{ inner *Bank }

func (f faultyBank) Transfer(ctx context.Context, order string) error {
	_, err := dst.Call(dst.FromContext(ctx), ctx, "bank.transfer",
		dst.Errors{Before: func() error { return errUnavailable }},
		func(ctx context.Context) (struct{}, error) { return struct{}{}, f.inner.Transfer(ctx, order) })
	return err
}

// pay is the production code: it takes the client and a context that
// carries the World.
func pay(ctx context.Context, bank Banker, order string) error {
	return bank.Transfer(ctx, order)
}

// Call wraps a call to the service as a fault point: here the test
// makes every call fail before acting, and the caller sees
// Errors.Before (the fake's paid map stays empty).
func ExampleCall() {
	opts := dsttest.Options{
		Faults: fault.Enable(fault.Points),
		Points: map[string]dsttest.Point{"bank.": {Fail: 1}},
	}
	simulate(opts, func(w *dst.World) {
		bank := &Bank{paid: map[string]bool{}}
		err := pay(dst.WithWorld(context.Background(), w), faultyBank{bank}, "order-1")
		fmt.Println(err, "paid:", bank.paid["order-1"])
	})
	// Output:
	// bank: unavailable paid: false
}

// Inject is a fault point for a fake that handles faults itself: it says
// whether this call fails, and when.
func ExampleInject() {
	opts := dsttest.Options{
		Faults: fault.Enable(fault.Points),
		Points: map[string]dsttest.Point{"objstore.put": {FailAfter: 1}},
	}
	simulate(opts, func(w *dst.World) {
		stored := map[string]string{}
		put := func(key, val string) error {
			d := dst.Inject(w, "objstore.put")
			if d == dst.Fail {
				return errors.New("unavailable")
			}
			stored[key] = val
			if d == dst.FailAfter {
				return errors.New("timeout") // the put happened; the reply was lost
			}
			return nil
		}
		err := put("k", "v")
		fmt.Println(err, "stored:", stored["k"])
	})
	// Output:
	// timeout stored: v
}

// Step marks where a call's operation can stop partway: a call the seed
// stops at the "paid" Step returns Errors.Before, though the fake paid
// (its paid map says so). The caller is told the call failed while the
// order went through — the half-done work a check must catch.
func ExampleStep() {
	opts := dsttest.Options{
		Faults: fault.Enable(fault.Points),
		Points: map[string]dsttest.Point{"bank.transfer": {Stop: 1}},
	}
	simulate(opts, func(w *dst.World) {
		for i := range 100 {
			bank := &Bank{paid: map[string]bool{}}
			order := fmt.Sprint("order-", i)
			err := pay(dst.WithWorld(context.Background(), w), faultyBank{bank}, order)
			if err != nil && bank.paid[order] {
				fmt.Println("half a transfer, and the caller was told:", err)
				return
			}
		}
	})
	// Output:
	// half a transfer, and the caller was told: bank: unavailable
}

// Or is a World that may be unset (a Config field): the World the code
// runs on when it is nil. In a simulation that is the calling process's,
// on host "app".
func ExampleOr() {
	type Config struct{ World *dst.World }
	simulate(dsttest.Options{}, func(w *dst.World) {
		cfg := Config{} // World left unset
		name, _ := dst.Or(cfg.World).Hostname()
		fmt.Println(name)
	})
	// Output:
	// app
}

// Outside a simulation, the World is the standard library itself: a
// real sleep, the real os package.
func ExampleOr_production() {
	w := dst.Or(nil)
	start := w.Now()
	w.Sleep(10 * time.Millisecond)
	fmt.Println(w.Since(start) >= 10*time.Millisecond)
	_, err := w.FS().Stat(os.DevNull)
	fmt.Println(err)
	// Output:
	// true
	// <nil>
}

// Code handed a context.Context everywhere (a command-line tool, say)
// takes its World from the context instead of a new parameter on every
// function: the entry point makes the context with dst.WithWorld, and a
// function takes the World once, at its top. A context the kit makes
// with a World carries it, so code handed one needs no WithWorld.
func ExampleFromContext() {
	simulate(dsttest.Options{}, func(w *dst.World) {
		start := w.Now()
		run := func(ctx context.Context, name string) {
			w := dst.FromContext(ctx)
			w.Sleep(100 * time.Millisecond)
			fmt.Println("hello,", name, "at", w.Since(start))
		}
		ctx := dst.WithWorld(context.Background(), w)
		run(ctx, "world")
		// A context the kit makes with a World carries it:
		child, cancel := dst.WithTimeout(w, ctx, time.Second)
		defer cancel()
		run(child, "again")
	})
	// Output:
	// hello, world at 100ms
	// hello, again at 200ms
}
