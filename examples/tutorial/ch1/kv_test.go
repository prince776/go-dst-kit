package kv_test

import (
	"fmt"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/tutorial/ch1"
)

// #region test

// clients is how many goroutines write, writes how many writes each.
const clients, writes = 3, 5

func setup(bugs kv.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		returned := map[int]int{} // version -> how many Puts returned it
		h.Host("kv", func(w *dst.World) {
			s := kv.NewStore(w, bugs)
			var wg dst.WaitGroup
			for c := range clients {
				wg.Add(1)
				w.Go(func() {
					defer wg.Done()
					for i := range writes {
						returned[s.Put("x", fmt.Sprintf("client %d, write %d", c, i))]++
					}
				})
			}
			wg.Wait()
		})
		h.Final("every write got a version of its own", func(*dst.World) error {
			for v := 1; v <= clients*writes; v++ {
				if returned[v] != 1 {
					return fmt.Errorf("version %d was returned %d times", v, returned[v])
				}
			}
			return nil
		})
	}
}

func TestStore(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 100}, setup(kv.Bugs{}))
}

// #endregion test

// #region planted

// The test catches the unlocked Put: some seed interleaves two writes.
func TestUnlockedPutIsCaught(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 100}, setup(kv.Bugs{UnlockedPut: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught the unlocked Put", rep.Runs)
	}
}

// #endregion planted
