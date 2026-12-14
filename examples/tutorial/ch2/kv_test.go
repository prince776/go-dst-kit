package kv_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/tutorial/ch2"
	"github.com/prince776/go-dst-kit/fault"
)

const clients = 3

// #region test

func setup(bugs kv.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var store *kv.Store
		h.Host("kv", func(w *dst.World) {
			store = kv.NewStore(w)
			ln, err := w.Net().Listen("tcp", "kv:7000")
			if err != nil {
				h.Fail(err)
				return
			}
			kv.Serve(w, ln, store)
		})
		acked := 0
		watchTwice(h, func() *kv.Store { return store }) // for dst explain: a value to follow (watch_test.go)
		returned := map[int]int{}                        // version -> how many Puts returned it
		for c := range clients {
			h.Go(func(w *dst.World) {
				cl := kv.NewClient(w, "kv:7000", fmt.Sprint("c", c), bugs)
				for i := 0; h.Phase() == dsttest.Faulty; i++ {
					returned[cl.Put("x", fmt.Sprintf("c%d-w%d", c, i))]++
					acked++
					w.Sleep(10 * time.Millisecond)
				}
			})
		}
		h.Final("every write applied once", func(*dst.World) error {
			if _, v := store.Get("x"); v != acked {
				return fmt.Errorf("%d writes acknowledged, the store applied %d", acked, v)
			}
			for v := 1; v <= acked; v++ {
				if returned[v] != 1 {
					return fmt.Errorf("version %d was returned %d times", v, returned[v])
				}
			}
			return nil
		})
	}
}

var opts = dsttest.Options{Seeds: 100, Faults: fault.Enable("link.cut", "link.reset")}

func TestStore(t *testing.T) {
	dsttest.Run(t, opts, setup(kv.Bugs{}))
}

// #endregion test

func TestNewIDPerAttemptIsCaught(t *testing.T) {
	o := opts
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, setup(kv.Bugs{NewIDPerAttempt: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught a retry with a new request id", rep.Runs)
	}
	for _, f := range rep.Failed {
		var fe *dsttest.FinalError
		if !errors.As(f.Err, &fe) || fe.Name != "every write applied once" {
			t.Errorf("seed %d failed, but not by its check: %v", f.Seed, f.Err)
		}
	}
}

// TestPlanted runs the test with the bug KV_PLANT names planted, to watch
// it fail: KV_PLANT=NewIDPerAttempt go test -run TestPlanted -v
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
	dsttest.Run(t, opts, setup(bugs))
}
