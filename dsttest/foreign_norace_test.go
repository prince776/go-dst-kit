//go:build !race

// A goroutine the World didn't start races with the run by nature, and
// the race detector says so: these tests run without it.

package dsttest_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/sim"
)

// table is a device of the test's own, written as its author would who
// never thought of a goroutine outside the World: Release drops its rows.
type table struct {
	env      sim.Env
	rows     map[int]int
	released *atomic.Bool
}

func (d *table) Put(k int) { d.env.World().Gosched(); d.rows[k] = k }
func (d *table) Release()  { d.rows = nil; d.released.Store(true) }

// Verifies: [late-callers-survive]
// Fails if: raw goroutines that keep using a connection, the disk or a
// device of the test's own across the end of the run crash the process
// (the test then dies with a panic); or the runner releases that device
// in a run such a goroutine had used; or, the negative cases, it doesn't
// release it in a run none had, or no goroutine used any run in time.
func TestForeignCallersAcrossTheEnd(t *testing.T) {
	const runs = 60
	used, clean := 0, 0
	for seed := uint64(1); seed <= runs; seed++ {
		foreign := seed%4 != 0
		var released atomic.Bool
		stop := make(chan struct{})
		o := dsttest.Options{FaultPhase: 20 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
		r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
			h.Host("a", func(w *dst.World) {
				ln, err := w.Net().Listen("tcp", ":1")
				for err == nil {
					_, err = ln.Accept()
				}
			}, dsttest.Device("table", func(env sim.Env) *table {
				return &table{env: env, rows: map[int]int{}, released: &released}
			}))
			h.Host("b", func(w *dst.World) { w.Sleep(time.Hour) })
			h.Go(func(w *dst.World) {
				w.Sleep(time.Millisecond)
				c, err := w.Net().Dial("tcp", "a:1")
				if err != nil {
					h.Failf("dial: %v", err)
					return
				}
				if !foreign {
					return
				}
				c.SetDeadline(w.Now().Add(time.Hour))
				first := make(chan struct{})
				loop := func(op func()) {
					go func() {
						for i := 0; ; i++ {
							select {
							case <-stop:
								return
							default:
								op()
							}
							if i == 0 {
								first <- struct{}{}
							}
						}
					}()
					<-first // a real wait: the goroutine is under way
				}
				loop(func() { c.Write([]byte("x")) })
				loop(func() { dst.WriteFile(w.FS(), "f", []byte("x"), 0o644) })
			})
			if foreign {
				h.OnRelease(func() { t.Errorf("seed %d: released while a raw goroutine used it", seed) })
			}
		}, nil)
		time.Sleep(time.Millisecond) // the loops go on past the end
		close(stop)
		switch {
		case foreign && r.Err != nil:
			used++
			if released.Load() {
				t.Errorf("seed %d: the test's own device was released under a raw goroutine", seed)
			}
		case !foreign && r.Err == nil && released.Load():
			clean++
		}
	}
	if used != runs*3/4 || clean != runs/4 {
		t.Fatalf("%d runs were used by raw goroutines and failed (want %d), %d clean runs released their device (want %d)", used, runs*3/4, clean, runs/4)
	}
}

// Verifies: [late-callers-survive]
// Fails if: a raw goroutine using a device of the test's own over the
// end of the run finds its rows gone.
func TestForeignCallerKeepsUserDevice(t *testing.T) {
	var released atomic.Bool
	var d *table
	done := make(chan struct{})
	r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}, func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) {
			d = dst.Device[*table](w, "table")
			started := make(chan struct{})
			go func() {
				d.Put(0)
				close(started)
				for i := range 20 {
					d.Put(i)
					time.Sleep(time.Millisecond)
				}
				close(done)
			}()
			<-started
			w.Sleep(time.Hour)
		}, dsttest.Device("table", func(env sim.Env) *table {
			return &table{env: env, rows: map[int]int{}, released: &released}
		}))
	}, nil)
	<-done // a panic in the goroutine ends the process
	if r.Err == nil || released.Load() || len(d.rows) != 20 {
		t.Fatalf("err=%v released=%v rows=%d; want a failed run, its device left whole", r.Err, released.Load(), len(d.rows))
	}
}
