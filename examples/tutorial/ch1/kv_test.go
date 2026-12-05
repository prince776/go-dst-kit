package kv_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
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
		returned := map[int]int{}         // version -> how many Puts returned it
		h.Host("kv", func(w *dst.World) { // the host's main function: it runs the KV store and its clients
			s := kv.NewStore(w, bugs)
			var wg dst.WaitGroup // not sync.WaitGroup: waiting must go through the World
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
	for _, f := range rep.Failed {
		var fe *dsttest.FinalError
		if !errors.As(f.Err, &fe) || fe.Name != "every write got a version of its own" {
			t.Errorf("seed %d failed, but not by its check: %v", f.Seed, f.Err)
		}
	}
}

// #endregion planted

// TestPlanted runs the test with the bug KV_PLANT names planted, to watch
// it fail: KV_PLANT=UnlockedPut go test -run TestPlanted -v
func TestPlanted(t *testing.T) {
	name := os.Getenv("KV_PLANT")
	if name == "" {
		t.Skip("KV_PLANT names a bug to plant (a field of kv.Bugs)")
	}
	var bugs kv.Bugs
	f := reflect.ValueOf(&bugs).Elem().FieldByName(name)
	if !f.IsValid() || f.Kind() != reflect.Bool {
		t.Fatalf("kv.Bugs has no bug %q", name)
	}
	f.SetBool(true)
	dsttest.Run(t, dsttest.Options{Seeds: 100}, setup(bugs))
}
